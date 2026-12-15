package model

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// TestFormatUserLogsStripsQuotaSaturation verifies the admin-only quota
// saturation marker (nested under other.admin_info) is removed for non-admin
// log views, since formatUserLogs strips the whole admin_info object.
func TestFormatUserLogsStripsQuotaSaturation(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"model_price": 0.004,
		"admin_info": map[string]any{
			"quota_saturation": map[string]any{
				"op":      "QuotaFromDecimal",
				"kind":    "overflow",
				"clamped": common.MaxQuota,
			},
		},
	})
	logs := []*Log{{Other: other}}

	formatUserLogs(logs, 0)

	parsed, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	_, hasAdminInfo := parsed["admin_info"]
	require.False(t, hasAdminInfo, "admin_info (and nested quota_saturation) must be stripped for non-admin views")
	// Non-admin billing fields remain visible.
	require.Contains(t, parsed, "model_price")
}

func TestFormatUserLogsStripsUpstreamBilling(t *testing.T) {
	logs := []*Log{{
		UpstreamQuota:           200000,
		UpstreamQuotaPerUnit:    500000,
		UpstreamCostCNY:         0.4,
		UpstreamBillingStatus:   UpstreamBillingStatusSynced,
		UpstreamBillingSyncTime: 123,
	}}

	formatUserLogs(logs, 0)

	assert.Zero(t, logs[0].UpstreamQuota)
	assert.Zero(t, logs[0].UpstreamQuotaPerUnit)
	assert.Zero(t, logs[0].UpstreamCostCNY)
	assert.Empty(t, logs[0].UpstreamBillingStatus)
	assert.Zero(t, logs[0].UpstreamBillingSyncTime)
}

type legacyUpstreamBillingLog struct {
	Id                int
	CreatedAt         int64
	Type              int
	ChannelId         int
	UpstreamRequestId string
	Quota             int
	Other             string
}

func (legacyUpstreamBillingLog) TableName() string {
	return "upstream_billing_matrix_logs"
}

func TestUpstreamBillingPersistenceAndProfitSummary(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.Open(dsn)
			}

			for _, upgrade := range []bool{false, true} {
				t.Run(map[bool]string{false: "fresh", true: "upgrade"}[upgrade], func(t *testing.T) {
					db, err := gorm.Open(driver, &gorm.Config{
						NamingStrategy: schema.NamingStrategy{TablePrefix: "upstream_billing_matrix_"},
					})
					require.NoError(t, err)
					sqlDB, err := db.DB()
					require.NoError(t, err)
					sqlDB.SetMaxOpenConns(1)
					versionSQL := "SELECT version()"
					if dialect == "sqlite" {
						versionSQL = "SELECT sqlite_version()"
					}
					var version string
					require.NoError(t, db.Raw(versionSQL).Scan(&version).Error)
					t.Logf("database version: %s", version)

					previousLogDB := LOG_DB
					previousDB := DB
					previousQuotaPerUnit := common.QuotaPerUnit
					previousExchangeRate := operation_setting.USDExchangeRate
					LOG_DB = db
					DB = db
					common.QuotaPerUnit = 500000
					operation_setting.USDExchangeRate = 7.3
					t.Cleanup(func() {
						assert.NoError(t, db.Migrator().DropTable(&Log{}))
						assert.NoError(t, db.Migrator().DropTable(&Channel{}))
						assert.NoError(t, sqlDB.Close())
						LOG_DB = previousLogDB
						DB = previousDB
						common.QuotaPerUnit = previousQuotaPerUnit
						operation_setting.USDExchangeRate = previousExchangeRate
					})

					if upgrade {
						require.NoError(t, db.AutoMigrate(&legacyUpstreamBillingLog{}))
					}
					require.NoError(t, db.AutoMigrate(&Log{}))
					require.NoError(t, db.AutoMigrate(&Log{}))
					require.NoError(t, db.AutoMigrate(&Channel{}))
					profitRate := 40.0
					otherSettings, err := common.Marshal(dto.ChannelOtherSettings{ProfitRate: &profitRate})
					require.NoError(t, err)
					require.NoError(t, db.Create(&[]Channel{
						{Id: 5, Name: "upstream", Key: "key-5", Type: 60},
						{Id: 6, Name: "local", Key: "key-6", Type: 4, OtherSettings: string(otherSettings)},
					}).Error)

					logs := []Log{
						{Type: LogTypeTopup, Quota: 500000, CreatedAt: 100},
						{
							Type:      LogTypeTopup,
							CreatedAt: 100,
							Other: common.MapToJsonStr(map[string]any{
								"content_parts": []any{map[string]any{
									"key":    "Online top-up succeeded, amount added: {{quota}}",
									"params": map[string]any{"quota": "¥7.300000"},
								}},
							}),
						},
						{
							Type:      LogTypeTopup,
							CreatedAt: 100,
							Content:   "使用在线充值成功，充值金额: $2.000000 额度，支付金额：2.000000",
						},
						{
							Type:      LogTypeTopup,
							CreatedAt: 100,
							Content:   "Increased user quota by 5000000",
						},
						{
							Type:                  LogTypeConsume,
							ChannelId:             5,
							UpstreamRequestId:     "upstream-request",
							UpstreamBillingStatus: UpstreamBillingStatusPending,
							CreatedAt:             100,
						},
						{
							Type:                  LogTypeConsume,
							ChannelId:             5,
							UpstreamRequestId:     "already-synced",
							UpstreamBillingStatus: UpstreamBillingStatusSynced,
							UpstreamCostCNY:       0.25,
							CreatedAt:             100,
						},
						{
							Type:                  LogTypeConsume,
							ChannelId:             5,
							UpstreamRequestId:     "expired-request",
							UpstreamBillingStatus: UpstreamBillingStatusPending,
							CreatedAt:             50,
						},
						{
							Type:      LogTypeConsume,
							ChannelId: 6,
							Quota:     500000,
							CreatedAt: 100,
						},
						{
							Type:                  LogTypeConsume,
							ChannelId:             999,
							UpstreamBillingStatus: UpstreamBillingStatusSynced,
							UpstreamCostCNY:       5,
							CreatedAt:             100,
						},
					}
					require.NoError(t, db.Create(&logs).Error)

					updated, err := ApplyUpstreamBilling(5, []UpstreamBillingEntry{
						{
							RequestID:       "upstream-request",
							Quota:           200000,
							QuotaPerUnit:    500000,
							CostCNY:         0.4,
							BillingSyncTime: 123,
						},
						{
							RequestID:       "already-synced",
							Quota:           300000,
							QuotaPerUnit:    500000,
							CostCNY:         0.6,
							BillingSyncTime: 123,
						},
					})
					require.NoError(t, err)
					assert.Equal(t, int64(1), updated)

					var first Log
					require.NoError(t, db.Where("upstream_request_id = ?", "upstream-request").First(&first).Error)
					assert.Equal(t, UpstreamBillingStatusSynced, first.UpstreamBillingStatus)
					assert.InDelta(t, 0.4, first.UpstreamCostCNY, 1e-12)

					var second Log
					require.NoError(t, db.Where("upstream_request_id = ?", "already-synced").First(&second).Error)
					assert.InDelta(t, 0.25, second.UpstreamCostCNY, 1e-12)

					configuredLog := logs[7]
					require.NoError(t, ApplyConfiguredProfit([]*Log{&configuredLog}))
					assert.Equal(t, UpstreamBillingStatusEstimated, configuredLog.UpstreamBillingStatus)
					assert.InDelta(t, 0.6, configuredLog.UpstreamCostCNY, 1e-12)

					expired, err := ExpirePendingUpstreamBilling(100)
					require.NoError(t, err)
					assert.Equal(t, int64(1), expired)

					summary, err := GetProfitSummary(0, 0)
					require.NoError(t, err)
					// Top-ups are cash receipts, not revenue for the usage period.
					assert.Equal(t, int64(500000), summary.IncomeQuota)
					assert.InDelta(t, 1, summary.IncomeCNY, 1e-12)
					assert.InDelta(t, 1.25, summary.ExpenseCNY, 1e-12)
					assert.InDelta(t, -0.25, summary.NetCNY, 1e-12)
					assert.Equal(t, int64(1), summary.IncomeCount)
					assert.Equal(t, int64(5), summary.TotalConsumeCount)
					assert.Equal(t, int64(4), summary.PricedConsumeCount)
					assert.Zero(t, summary.PendingConsumeCount)
					assert.Equal(t, int64(1), summary.UnpricedConsumeCount)

					trends, err := GetProfitTrends(100, 100, "day")
					require.NoError(t, err)
					require.Len(t, trends.Items, 1)
					assert.InDelta(t, 1, trends.Items[0].IncomeCNY, 1e-12)
					assert.InDelta(t, 1.25, trends.Items[0].ExpenseCNY, 1e-12)
					assert.InDelta(t, -0.25, trends.Items[0].NetCNY, 1e-12)
				})
			}
		})
	}
}

func TestMarkNewAPIUpstreamBillingPendingBackfillsRecentRequests(t *testing.T) {
	previousLogDB := LOG_DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Log{}))
	LOG_DB = db
	t.Cleanup(func() { LOG_DB = previousLogDB })

	logs := []Log{
		{Type: LogTypeConsume, ChannelId: 5, UpstreamRequestId: "recent", CreatedAt: 100},
		{Type: LogTypeConsume, ChannelId: 5, UpstreamRequestId: "old", CreatedAt: 50},
		{Type: LogTypeConsume, ChannelId: 6, UpstreamRequestId: "other-channel", CreatedAt: 100},
		{
			Type:                  LogTypeConsume,
			ChannelId:             5,
			UpstreamRequestId:     "already-synced",
			UpstreamBillingStatus: UpstreamBillingStatusSynced,
			CreatedAt:             100,
		},
	}
	require.NoError(t, db.Create(&logs).Error)

	updated, err := MarkNewAPIUpstreamBillingPending(5, 100)
	require.NoError(t, err)
	assert.Equal(t, int64(1), updated)

	var recent Log
	require.NoError(t, db.First(&recent, logs[0].Id).Error)
	assert.Equal(t, UpstreamBillingStatusPending, recent.UpstreamBillingStatus)

	var old Log
	require.NoError(t, db.First(&old, logs[1].Id).Error)
	assert.Empty(t, old.UpstreamBillingStatus)

	var otherChannel Log
	require.NoError(t, db.First(&otherChannel, logs[2].Id).Error)
	assert.Empty(t, otherChannel.UpstreamBillingStatus)

	var synced Log
	require.NoError(t, db.First(&synced, logs[3].Id).Error)
	assert.Equal(t, UpstreamBillingStatusSynced, synced.UpstreamBillingStatus)
}

func TestUserConsumeLogHidesStoredStreamConnectionErrors(t *testing.T) {
	logs := []*Log{{Type: LogTypeConsume, Other: `{"stream_status":{"status":"error","end_reason":"scanner_error","end_error":"read tcp backend.test:8080: i/o timeout","errors":["dial tcp backend.test:8080: i/o timeout","Overloaded"]}}`}}
	formatUserLogs(logs, 0)
	assert.JSONEq(t, `{"stream_status":{"status":"error","end_reason":"scanner_error","end_error":"Network connection failed or server not responding","errors":["Network connection failed or server not responding","Overloaded"]}}`, logs[0].Other)
}

func TestTaskPluginLogVisibilityIsRoleSeparated(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"model_price": 1.25,
		"admin_info": map[string]any{
			"task_plugin": map[string]any{
				"key":     "document-parser",
				"name":    "Document Parser",
				"version": "1.2.3",
			},
		},
		"root_info": map[string]any{
			"upstream_task_id": "upstream-private",
			"task_plugin": map[string]any{
				"generation": 42,
			},
		},
	})

	t.Run("user", func(t *testing.T) {
		logs := []*Log{{Other: other}}
		formatUserLogs(logs, 0)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.NotContains(t, parsed, "admin_info")
		assert.NotContains(t, parsed, "root_info")
		assert.Equal(t, 1.25, parsed["model_price"])
	})

	t.Run("admin", func(t *testing.T) {
		logs := []*Log{{Other: other}}
		FormatAdminLogs(logs)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Contains(t, parsed, "admin_info")
		assert.NotContains(t, parsed, "root_info")
	})

	t.Run("root", func(t *testing.T) {
		logs := []*Log{{Other: other}}
		FormatRootLogs(logs)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Contains(t, parsed, "admin_info")
		assert.Contains(t, parsed, "root_info")
	})
}

func TestLegacyLogOtherVisibilityIsRoleSeparated(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"request_path":  "/v1/chat/completions",
		"channel_id":    202,
		"channel_name":  "legacy-secret-channel",
		"channel_type":  1,
		"reject_reason": "legacy-policy-rejection",
		"admin_info": map[string]any{
			"existing_admin_field": "preserved",
		},
		"root_info": map[string]any{
			"upstream_request_id": "upstream-private",
		},
		"audit_info": map[string]any{
			"method": "POST",
		},
	})

	t.Run("user", func(t *testing.T) {
		logs := []*Log{{
			Id:          99,
			ChannelId:   77,
			ChannelName: "resolved-secret-channel",
			Other:       other,
		}}

		formatUserLogs(logs, 10)

		assert.Equal(t, 11, logs[0].Id)
		assert.Equal(t, 77, logs[0].ChannelId)
		assert.Empty(t, logs[0].ChannelName)
		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Equal(t, "/v1/chat/completions", parsed["request_path"])
		for _, key := range []string{
			"channel_id",
			"channel_name",
			"channel_type",
			"reject_reason",
			"admin_info",
			"root_info",
			"audit_info",
		} {
			assert.NotContains(t, parsed, key)
		}
	})

	t.Run("admin", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		FormatAdminLogs(logs)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Equal(t, "legacy-secret-channel", parsed["channel_name"])
		assert.NotContains(t, parsed, "reject_reason")
		assert.NotContains(t, parsed, "root_info")
		assert.Contains(t, parsed, "audit_info")
		adminInfo, ok := parsed["admin_info"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "preserved", adminInfo["existing_admin_field"])
		assert.Equal(t, "legacy-policy-rejection", adminInfo["reject_reason"])
	})

	t.Run("root", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		FormatRootLogs(logs)

		parsed, err := common.StrToMap(logs[0].Other)
		require.NoError(t, err)
		assert.Equal(t, "legacy-secret-channel", parsed["channel_name"])
		assert.NotContains(t, parsed, "reject_reason")
		assert.Contains(t, parsed, "root_info")
		assert.Contains(t, parsed, "audit_info")
		adminInfo, ok := parsed["admin_info"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "preserved", adminInfo["existing_admin_field"])
		assert.Equal(t, "legacy-policy-rejection", adminInfo["reject_reason"])
	})
}

func TestLegacyRejectReasonDoesNotOverrideScopedValue(t *testing.T) {
	other := common.MapToJsonStr(map[string]any{
		"reject_reason": "legacy-value",
		"admin_info": map[string]any{
			"reject_reason": "scoped-value",
		},
	})
	logs := []*Log{{Other: other}}

	FormatRootLogs(logs)

	parsed, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, parsed, "reject_reason")
	adminInfo, ok := parsed["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "scoped-value", adminInfo["reject_reason"])
}

func TestLegacyRejectReasonHandlesNullAdminInfo(t *testing.T) {
	logs := []*Log{{Other: `{"reject_reason":"legacy-value","admin_info":null}`}}

	FormatAdminLogs(logs)

	parsed, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, parsed, "reject_reason")
	adminInfo, ok := parsed["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "legacy-value", adminInfo["reject_reason"])
}

func TestLogFormattingPreservesLargeIntegerLexemes(t *testing.T) {
	const other = `{"public_id":9007199254740993,"admin_info":{"admin_id":9007199254740995},"root_info":{"generation":18446744073709551615}}`

	t.Run("user", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		formatUserLogs(logs, 0)

		assert.Contains(t, logs[0].Other, `"public_id":9007199254740993`)
		assert.NotContains(t, logs[0].Other, "admin_id")
		assert.NotContains(t, logs[0].Other, "generation")
	})

	t.Run("admin", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		FormatAdminLogs(logs)

		assert.Contains(t, logs[0].Other, `"public_id":9007199254740993`)
		assert.Contains(t, logs[0].Other, `"admin_id":9007199254740995`)
		assert.NotContains(t, logs[0].Other, "generation")
	})

	t.Run("root", func(t *testing.T) {
		logs := []*Log{{Other: other}}

		FormatRootLogs(logs)

		assert.Equal(t, other, logs[0].Other)
	})

	t.Run("unprivileged", func(t *testing.T) {
		const unprivileged = `{"public_id":9007199254740993,"model_price":0.004}`

		userLogs := []*Log{{Other: unprivileged}}
		formatUserLogs(userLogs, 0)
		assert.Equal(t, unprivileged, userLogs[0].Other)

		adminLogs := []*Log{{Other: unprivileged}}
		FormatAdminLogs(adminLogs)
		assert.Equal(t, unprivileged, adminLogs[0].Other)
	})
}
