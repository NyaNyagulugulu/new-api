package controller

import (
	"bytes"
	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/codex"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelHasSensitiveChanges(t *testing.T) {
	baseURL := "https://api.example.com"
	headerOverride := `{"Authorization":"Bearer {api_key}"}`
	origin := &model.Channel{
		Type:           1,
		Key:            "old-key",
		BaseURL:        &baseURL,
		HeaderOverride: &headerOverride,
		Models:         "gpt-4o",
		Group:          "default",
	}

	t.Run("non-sensitive routing fields", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		updated.Models = "gpt-4o,gpt-4o-mini"
		updated.Group = "vip"

		assert.False(t, channelHasSensitiveChanges(&updated, origin, map[string]any{
			"models": updated.Models,
			"group":  updated.Group,
		}))
	})

	t.Run("key change", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		updated.Key = "new-key"

		assert.True(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"key": updated.Key}))
	})

	t.Run("base url change", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		newBaseURL := "https://leak.example.com"
		updated.BaseURL = &newBaseURL

		assert.True(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"base_url": newBaseURL}))
	})

	t.Run("header override change", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		newHeaderOverride := `{"X-Key":"{api_key}"}`
		updated.HeaderOverride = &newHeaderOverride

		assert.True(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"header_override": newHeaderOverride}))
	})

	t.Run("omitted sensitive fields do not use zero values", func(t *testing.T) {
		updated := PatchChannel{}
		updated.Id = origin.Id
		updated.Priority = origin.Priority

		assert.False(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"priority": 10}))
	})

	t.Run("unknown field fails closed", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}

		assert.True(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"future_secret_field": "x"}))
	})

	t.Run("status is operational", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		updated.Status = common.ChannelStatusManuallyDisabled

		assert.False(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"status": updated.Status}))
	})

	t.Run("read-only fields are ignored by sensitivity check", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		updated.Balance = 99
		updated.UsedQuota = 100
		updated.ResponseTime = 200

		assert.False(t, channelHasSensitiveChanges(&updated, origin, map[string]any{
			"balance":       updated.Balance,
			"used_quota":    updated.UsedQuota,
			"response_time": updated.ResponseTime,
		}))
	})
}

func TestClearChannelReadOnlyFields(t *testing.T) {
	channel := PatchChannel{Channel: model.Channel{
		CreatedTime:        11,
		TestTime:           22,
		ResponseTime:       33,
		Balance:            44.5,
		BalanceUpdatedTime: 55,
		UsedQuota:          66,
		Models:             "gpt-4o",
		Group:              "default",
	}}

	clearChannelReadOnlyFields(&channel, map[string]any{
		"created_time":         channel.CreatedTime,
		"test_time":            channel.TestTime,
		"response_time":        channel.ResponseTime,
		"balance":              channel.Balance,
		"balance_updated_time": channel.BalanceUpdatedTime,
		"used_quota":           channel.UsedQuota,
		"models":               channel.Models,
		"group":                channel.Group,
	})

	assert.Zero(t, channel.CreatedTime)
	assert.Zero(t, channel.TestTime)
	assert.Zero(t, channel.ResponseTime)
	assert.Zero(t, channel.Balance)
	assert.Zero(t, channel.BalanceUpdatedTime)
	assert.Zero(t, channel.UsedQuota)
	assert.Equal(t, "gpt-4o", channel.Models)
	assert.Equal(t, "default", channel.Group)
}

func TestUpdateChannelRejectsStatusField(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(
		http.MethodPut,
		"/api/channel/",
		bytes.NewBufferString(`{"id":1,"status":2}`),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")

	UpdateChannel(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.False(t, response.Success)
}

func TestChannelStatusValidation(t *testing.T) {
	assert.True(t, isManageableChannelStatus(common.ChannelStatusEnabled))
	assert.True(t, isManageableChannelStatus(common.ChannelStatusManuallyDisabled))
	assert.False(t, isManageableChannelStatus(common.ChannelStatusAutoDisabled))
	assert.False(t, isManageableChannelStatus(0))
}

// TestChannelFieldsAreClassified guards the fail-closed sensitivity check: every
// JSON field of PatchChannel (including the embedded model.Channel) must be listed
// in channelSensitiveFields, channelNonSensitiveFields, or
// channelOperationalFields. A newly added field that is left unclassified will
// fail this test, forcing a conscious permission decision instead of silently
// defaulting either way.
func TestChannelFieldsAreClassified(t *testing.T) {
	classified := func(name string) bool {
		if _, ok := channelSensitiveFields[name]; ok {
			return true
		}
		if _, ok := channelNonSensitiveFields[name]; ok {
			return true
		}
		if _, ok := channelOperationalFields[name]; ok {
			return true
		}
		_, ok := channelReadOnlyFields[name]
		return ok
	}

	var collect func(rt reflect.Type) []string
	collect = func(rt reflect.Type) []string {
		var names []string
		for i := 0; i < rt.NumField(); i++ {
			field := rt.Field(i)
			if field.Anonymous && field.Type.Kind() == reflect.Struct {
				names = append(names, collect(field.Type)...)
				continue
			}
			name := strings.Split(field.Tag.Get("json"), ",")[0]
			if name == "" || name == "-" {
				continue
			}
			names = append(names, name)
		}
		return names
	}

	for _, name := range collect(reflect.TypeFor[PatchChannel]()) {
		assert.Truef(t, classified(name),
			"channel field %q is not classified; add it to channelSensitiveFields, channelNonSensitiveFields, channelOperationalFields, or channelReadOnlyFields in channel_authz.go", name)
	}
}

func TestCodexAccountPool(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector = sqlite.Open(":memory:")
			if dialect != "sqlite" {
				dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
				if dsn == "" {
					t.Skip("test database not configured")
				}
				if dialect == "mysql" {
					driver = mysql.Open(dsn)
				} else {
					driver = postgres.Open(dsn)
				}
			}
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "pool_test_"}})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			old := model.DB
			model.DB = db
			t.Cleanup(func() {
				model.DB = old
				defer sqlDB.Close()
				require.NoError(t, db.Migrator().DropTable(&model.Channel{}, &model.CodexAccount{}, &model.SystemTask{}))
			})
			require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.SystemTask{}))
			require.NoError(t, db.Create(&model.Channel{Name: "existing", Type: 1, Key: "keep", Status: common.ChannelStatusEnabled}).Error)
			require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.CodexAccount{}, &model.SystemTask{}))
			require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.CodexAccount{}, &model.SystemTask{}))
			var existing model.Channel
			require.NoError(t, db.Where("name = ?", "existing").First(&existing).Error)
			assert.Equal(t, "keep", existing.Key)
			var version string
			query := "SELECT version()"
			if dialect == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Log(version)
			channels := []model.Channel{{Name: "regular", Type: 1, Key: "private", Status: 2}}
			require.NoError(t, db.Create(&channels).Error)
			accounts := []model.CodexAccount{
				{Name: "account", Email: "a@example.com", Key: `{"account_id":"acct","access_token":"secret","refresh_token":"private","id_token":"x.eyJlbWFpbCI6ImFAZXhhbXBsZS5jb20ifQ.x"}`, PasswordCiphertext: "encrypted-password-marker", TOTPSecretCiphertext: "encrypted-totp-marker", AuthStatus: model.CodexAuthStatusActive, Models: "gpt-5*", Status: common.ChannelStatusEnabled},
				{Name: "bad", Email: "bad@example.com", Key: "broken", AuthStatus: model.CodexAuthStatusEmailVerificationNeeded, Models: "gpt-5*", Status: common.ChannelStatusEnabled},
			}
			require.NoError(t, db.Create(&accounts).Error)
			for _, tc := range []struct {
				handler            gin.HandlerFunc
				expected, excluded string
			}{{ListCodexAccounts, "a@example.com", "regular"}, {GetAllChannels, "regular", "a@example.com"}} {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
				tc.handler(c)
				require.Equal(t, http.StatusOK, w.Code)
				body := w.Body.String()
				assert.Contains(t, body, tc.expected)
				assert.NotContains(t, body, tc.excluded)
				assert.NotContains(t, body, "secret")
				assert.NotContains(t, body, "private")
				assert.NotContains(t, body, "id_token")
				assert.NotContains(t, body, "encrypted-password-marker")
				assert.NotContains(t, body, "encrypted-totp-marker")
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			ListCodexAccounts(c)
			require.Equal(t, http.StatusOK, w.Code)
			assert.Contains(t, w.Body.String(), `"auth_status":"email_verification_required"`)
			count, err := model.DeleteDisabledChannel()
			require.NoError(t, err)
			assert.EqualValues(t, 1, count)
			var savedChannel model.Channel
			assert.ErrorIs(t, db.First(&savedChannel, channels[0].Id).Error, gorm.ErrRecordNotFound)
			var savedAccount model.CodexAccount
			require.NoError(t, db.First(&savedAccount, accounts[0].Id).Error)
			assert.Equal(t, accounts[0].Key, savedAccount.Key)
		})
	}
}

func TestInsertCodexPoolAccountUsesDedicatedTable(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.CodexAccount{}, &model.Ability{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })

	account, err := insertCodexPoolAccount(&codex.OAuthKey{
		AccessToken: "access",
		AccountID:   "workspace",
		Email:       "user@example.com",
	}, "")
	require.NoError(t, err)
	require.Positive(t, account.Id)
	require.Equal(t, "user@example.com", account.Name)
	require.Equal(t, "user@example.com", account.Email)
	require.Equal(t, "https://chatgpt.com", account.GetBaseURL())
	require.Empty(t, account.Models)

	var codexCount, channelCount, abilityCount int64
	require.NoError(t, db.Model(&model.CodexAccount{}).Count(&codexCount).Error)
	require.NoError(t, db.Model(&model.Channel{}).Count(&channelCount).Error)
	require.NoError(t, db.Model(&model.Ability{}).Count(&abilityCount).Error)
	require.Equal(t, int64(1), codexCount)
	require.Equal(t, int64(0), channelCount)
	require.Equal(t, int64(0), abilityCount)
}

func TestFetchPoolModelsRequiresEnabledAccount(t *testing.T) {
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.CodexAccount{}))
	old := model.DB
	model.DB = database
	t.Cleanup(func() { model.DB = old })
	body := bytes.NewBufferString(`{"type":66}`)
	req := httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req
	FetchModels(c)
	assert.Contains(t, w.Body.String(), "no enabled Codex account")
}

func TestCodexPoolProxy(t *testing.T) {
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(&model.Option{}, &model.SystemTask{}))
	old := model.DB
	model.DB = database
	model.InitOptionMap()
	t.Cleanup(func() { model.DB = old })
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		method, body string
		handler      gin.HandlerFunc
	}{{http.MethodPut, `{"proxy":"http://127.0.0.1:7890"}`, UpdateCodexPoolProxy}, {http.MethodGet, "", GetCodexPoolProxy}} {
		req := httptest.NewRequest(tc.method, "/", bytes.NewBufferString(tc.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = req
		tc.handler(c)
		require.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Body.String(), "http://127.0.0.1:7890")
	}
}

func TestAccountPoolChannelNeedsNoKey(t *testing.T) {
	channel := &model.Channel{Type: constant.ChannelTypeAccountPool, Name: "pool", Models: "gpt-5.4", Group: "default"}
	require.NoError(t, validateChannel(channel, true))
}

func TestAccountPoolTestUsesResponsesEndpoint(t *testing.T) {
	assert.Equal(t, string(constant.EndpointTypeOpenAIResponse), normalizeChannelTestEndpoint(&model.Channel{Type: constant.ChannelTypeAccountPool}, ""))
}
