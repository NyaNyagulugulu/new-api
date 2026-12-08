package model

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"gorm.io/gorm"
)

const (
	UpstreamBillingStatusPending     = "pending"
	UpstreamBillingStatusSynced      = "synced"
	UpstreamBillingStatusUnavailable = "unavailable"
	UpstreamBillingStatusEstimated   = "estimated"
)

type UpstreamBillingChannel struct {
	ChannelID       int   `gorm:"column:channel_id"`
	PendingCount    int64 `gorm:"column:pending_count"`
	OldestCreatedAt int64 `gorm:"column:oldest_created_at"`
}

type UpstreamBillingEntry struct {
	RequestID       string
	Quota           int64
	QuotaPerUnit    float64
	CostCNY         float64
	BillingSyncTime int64
}

type ProfitSummary struct {
	IncomeQuota          int64   `json:"income_quota"`
	IncomeCNY            float64 `json:"income_cny"`
	IncomeCount          int64   `json:"income_count"`
	ExpenseCNY           float64 `json:"expense_cny"`
	NetCNY               float64 `json:"net_cny"`
	TotalConsumeCount    int64   `json:"total_consume_count"`
	PricedConsumeCount   int64   `json:"priced_consume_count"`
	PendingConsumeCount  int64   `json:"pending_consume_count"`
	UnpricedConsumeCount int64   `json:"unpriced_consume_count"`
	LastSyncTime         int64   `json:"last_sync_time"`
}

type ProfitTrendPoint struct {
	Period     string  `json:"period"`
	IncomeCNY  float64 `json:"income_cny"`
	ExpenseCNY float64 `json:"expense_cny"`
	NetCNY     float64 `json:"net_cny"`
}

type ProfitTrends struct {
	Granularity string              `json:"granularity"`
	Items       []*ProfitTrendPoint `json:"items"`
}

// PendingUpstreamBillingChannels returns channels that still have New API
// consume logs waiting for their upstream request log.
func PendingUpstreamBillingChannels(since int64, limit int) ([]UpstreamBillingChannel, error) {
	if limit <= 0 {
		limit = 20
	}
	rows := make([]UpstreamBillingChannel, 0)
	query := LOG_DB.Model(&Log{}).
		Select("channel_id, COUNT(*) AS pending_count, MIN(created_at) AS oldest_created_at").
		Where("type = ? AND upstream_billing_status = ? AND upstream_request_id <> ''",
			LogTypeConsume, UpstreamBillingStatusPending)
	if since > 0 {
		query = query.Where("created_at >= ?", since)
	}
	err := query.Group("channel_id").
		Order("oldest_created_at ASC").
		Limit(limit).
		Scan(&rows).Error
	return rows, err
}

// ApplyUpstreamBilling records the exact upstream charge for matching consume
// logs. A request id is unique upstream, so the conditional update is
// idempotent and never overwrites a completed synchronization.
func ApplyUpstreamBilling(channelID int, entries []UpstreamBillingEntry) (int64, error) {
	if channelID <= 0 || len(entries) == 0 {
		return 0, nil
	}
	var updated int64
	apply := func(tx *gorm.DB) error {
		for _, entry := range entries {
			if strings.TrimSpace(entry.RequestID) == "" {
				continue
			}
			if err := validateUpstreamBillingEntry(entry); err != nil {
				return err
			}
			result := tx.Model(&Log{}).
				Where("channel_id = ? AND type = ? AND upstream_request_id = ? AND upstream_billing_status <> ?",
					channelID, LogTypeConsume, entry.RequestID, UpstreamBillingStatusSynced).
				Updates(map[string]any{
					"upstream_quota":             entry.Quota,
					"upstream_quota_per_unit":    entry.QuotaPerUnit,
					"upstream_cost_usd":          entry.CostCNY,
					"upstream_billing_status":    UpstreamBillingStatusSynced,
					"upstream_billing_sync_time": entry.BillingSyncTime,
				})
			if result.Error != nil {
				return result.Error
			}
			updated += result.RowsAffected
		}
		return nil
	}
	// ClickHouse does not support transactions. Each request-id update is
	// independently idempotent, so sequential updates are safe there.
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return updated, apply(LOG_DB)
	}
	err := LOG_DB.Transaction(apply)
	return updated, err
}

// ExpirePendingUpstreamBilling marks requests whose upstream log never became
// available within the reconciliation lookback as unavailable instead of
// leaving them in a perpetual syncing state.
func ExpirePendingUpstreamBilling(before int64) (int64, error) {
	if before <= 0 {
		return 0, nil
	}
	result := LOG_DB.Model(&Log{}).
		Where("type = ? AND upstream_billing_status = ? AND created_at < ?",
			LogTypeConsume, UpstreamBillingStatusPending, before).
		Update("upstream_billing_status", UpstreamBillingStatusUnavailable)
	return result.RowsAffected, result.Error
}

// MarkNewAPIUpstreamBillingPending backfills recent consume logs created before
// this accounting feature was enabled.
func MarkNewAPIUpstreamBillingPending(channelID int, since int64) (int64, error) {
	if channelID <= 0 {
		return 0, nil
	}
	query := LOG_DB.Model(&Log{}).
		Where("channel_id = ? AND type = ? AND upstream_request_id <> '' AND upstream_billing_status = ''",
			channelID, LogTypeConsume)
	if since > 0 {
		query = query.Where("created_at >= ?", since)
	}
	result := query.Update("upstream_billing_status", UpstreamBillingStatusPending)
	return result.RowsAffected, result.Error
}

type profitConsumeLog struct {
	CreatedAt               int64
	ChannelId               int
	Quota                   int
	Other                   string
	UpstreamCostCNY         float64 `gorm:"column:upstream_cost_cny"`
	UpstreamBillingStatus   string
	UpstreamBillingSyncTime int64
}

type profitChannelSettings struct {
	ChannelType int
	ProfitRate  float64
}

func loadProfitChannelSettings(logs []profitConsumeLog) (map[int]profitChannelSettings, error) {
	channelIDs := make([]int, 0)
	seen := make(map[int]struct{})
	for _, log := range logs {
		if log.ChannelId <= 0 {
			continue
		}
		if _, ok := seen[log.ChannelId]; ok {
			continue
		}
		seen[log.ChannelId] = struct{}{}
		channelIDs = append(channelIDs, log.ChannelId)
	}
	settings := make(map[int]profitChannelSettings, len(channelIDs))
	if len(channelIDs) == 0 {
		return settings, nil
	}
	channels, err := GetChannelsByIds(channelIDs)
	if err != nil {
		return nil, err
	}
	for _, channel := range channels {
		otherSettings := channel.GetOtherSettings()
		settings[channel.Id] = profitChannelSettings{
			ChannelType: channel.Type,
			ProfitRate:  otherSettings.GetProfitRate(),
		}
	}
	return settings, nil
}

func loadProfitConsumeLogs(startTimestamp int64, endTimestamp int64) ([]profitConsumeLog, map[int]profitChannelSettings, error) {
	logs := make([]profitConsumeLog, 0)
	if err := applyProfitTimeRange(LOG_DB.Model(&Log{}), startTimestamp, endTimestamp).
		Select("created_at, channel_id, quota, other, upstream_cost_usd AS upstream_cost_cny, upstream_billing_status, upstream_billing_sync_time").
		Where("type = ?", LogTypeConsume).
		Find(&logs).Error; err != nil {
		return nil, nil, err
	}
	settings, err := loadProfitChannelSettings(logs)
	if err != nil {
		return nil, nil, err
	}
	return logs, settings, nil
}

func consumeLocalChargeQuota(log *profitConsumeLog) int64 {
	if log == nil {
		return 0
	}
	quota := int64(log.Quota)
	var other struct {
		BillingSource        string `json:"billing_source"`
		SubscriptionConsumed *int64 `json:"subscription_consumed"`
	}
	if common.UnmarshalJsonStr(log.Other, &other) == nil &&
		other.BillingSource == "subscription" &&
		other.SubscriptionConsumed != nil {
		quota = *other.SubscriptionConsumed
	}
	if quota <= 0 {
		return 0
	}
	return quota
}

func consumeLocalChargeCNY(log *profitConsumeLog) float64 {
	quota := consumeLocalChargeQuota(log)
	if common.QuotaPerUnit <= 0 {
		return 0
	}
	return float64(quota) / common.QuotaPerUnit
}

func consumeCostCNY(log *profitConsumeLog, settings *profitChannelSettings) (float64, bool, bool, int64) {
	isNewAPI := settings != nil && settings.ChannelType == constant.ChannelTypeNewAPI
	if isNewAPI {
		switch log.UpstreamBillingStatus {
		case UpstreamBillingStatusSynced:
			return log.UpstreamCostCNY, true, false, log.UpstreamBillingSyncTime
		case UpstreamBillingStatusPending:
			return 0, false, true, 0
		default:
			return 0, false, false, 0
		}
	}
	// A deleted channel has no stored type. Its old upstream status may belong
	// to a previous channel type, so use the default profit rate instead of
	// treating the stale row as an exact New API charge.
	profitRate := 100.0
	if settings != nil {
		profitRate = min(max(settings.ProfitRate, 0), 100)
	}
	return consumeLocalChargeCNY(log) * (1 - profitRate/100), true, false, 0
}

// ApplyConfiguredProfit attaches estimated upstream cost to non-New API
// consume logs for the administrator log views.
func ApplyConfiguredProfit(logs []*Log) error {
	profitLogs := make([]profitConsumeLog, 0, len(logs))
	for _, log := range logs {
		if log == nil || log.Type != LogTypeConsume {
			continue
		}
		profitLogs = append(profitLogs, profitConsumeLog{
			CreatedAt: log.CreatedAt,
			ChannelId: log.ChannelId,
			Quota:     log.Quota,
			Other:     log.Other,
		})
	}
	settings, err := loadProfitChannelSettings(profitLogs)
	if err != nil {
		return err
	}
	for _, log := range logs {
		if log == nil || log.Type != LogTypeConsume {
			continue
		}
		channelSettings, ok := settings[log.ChannelId]
		if !ok {
			channelSettings = profitChannelSettings{ProfitRate: 100}
		}
		if channelSettings.ChannelType == constant.ChannelTypeNewAPI {
			continue
		}
		cost, priced, _, _ := consumeCostCNY(&profitConsumeLog{
			ChannelId: log.ChannelId,
			Quota:     log.Quota,
			Other:     log.Other,
		}, &channelSettings)
		if !priced {
			continue
		}
		log.UpstreamQuota = 0
		log.UpstreamQuotaPerUnit = 0
		log.UpstreamCostCNY = cost
		log.UpstreamBillingStatus = UpstreamBillingStatusEstimated
		log.UpstreamBillingSyncTime = 0
	}
	return nil
}

func applyProfitTimeRange(query *gorm.DB, startTimestamp int64, endTimestamp int64) *gorm.DB {
	if startTimestamp > 0 {
		query = query.Where("created_at >= ?", startTimestamp)
	}
	if endTimestamp > 0 {
		query = query.Where("created_at <= ?", endTimestamp)
	}
	return query
}

// GetProfitSummary computes revenue from charged usage against synchronized
// New API charges and the configured profit rate of channels without exact
// billing.
func GetProfitSummary(startTimestamp int64, endTimestamp int64) (*ProfitSummary, error) {
	summary := &ProfitSummary{}

	consumeLogs, channelSettings, err := loadProfitConsumeLogs(startTimestamp, endTimestamp)
	if err != nil {
		return nil, err
	}
	for i := range consumeLogs {
		log := &consumeLogs[i]
		if localQuota := consumeLocalChargeQuota(log); localQuota > 0 {
			summary.IncomeQuota += localQuota
			summary.IncomeCount++
		}
		settings, ok := channelSettings[log.ChannelId]
		var settingsPointer *profitChannelSettings
		if ok {
			settingsPointer = &settings
		}
		cost, priced, pending, syncTime := consumeCostCNY(log, settingsPointer)
		summary.TotalConsumeCount++
		if priced {
			summary.PricedConsumeCount++
			summary.ExpenseCNY += cost
		}
		if pending {
			summary.PendingConsumeCount++
		}
		summary.LastSyncTime = max(summary.LastSyncTime, syncTime)
	}
	summary.UnpricedConsumeCount = max(summary.TotalConsumeCount-summary.PricedConsumeCount, 0)
	if common.QuotaPerUnit > 0 {
		summary.IncomeCNY = float64(summary.IncomeQuota) / float64(common.QuotaPerUnit)
	}
	summary.NetCNY = summary.IncomeCNY - summary.ExpenseCNY
	return summary, nil
}

func profitTrendPeriod(timestamp int64, granularity string) string {
	value := time.Unix(timestamp, 0).In(time.Local)
	if granularity == "month" {
		return value.Format("2006-01")
	}
	return value.Format("2006-01-02")
}

func profitTrendStart(timestamp int64, granularity string) time.Time {
	value := time.Unix(timestamp, 0).In(time.Local)
	if granularity == "month" {
		return time.Date(value.Year(), value.Month(), 1, 0, 0, 0, 0, time.Local)
	}
	return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, time.Local)
}

func nextProfitTrendPeriod(value time.Time, granularity string) time.Time {
	if granularity == "month" {
		return value.AddDate(0, 1, 0)
	}
	return value.AddDate(0, 0, 1)
}

// GetProfitTrends returns period buckets in local time so the dashboard can
// render daily and monthly income, expense, and net statistics.
func GetProfitTrends(startTimestamp int64, endTimestamp int64, granularity string) (*ProfitTrends, error) {
	if granularity != "month" {
		granularity = "day"
	}
	if startTimestamp <= 0 || endTimestamp < startTimestamp {
		return nil, fmt.Errorf("invalid profit trend time range")
	}

	points := make(map[string]*ProfitTrendPoint)
	first := profitTrendStart(startTimestamp, granularity)
	last := profitTrendStart(endTimestamp, granularity)
	ordered := make([]*ProfitTrendPoint, 0)
	for current := first; !current.After(last); current = nextProfitTrendPeriod(current, granularity) {
		period := current.Format("2006-01-02")
		if granularity == "month" {
			period = current.Format("2006-01")
		}
		point := &ProfitTrendPoint{Period: period}
		points[period] = point
		ordered = append(ordered, point)
	}

	consumeLogs, channelSettings, err := loadProfitConsumeLogs(startTimestamp, endTimestamp)
	if err != nil {
		return nil, err
	}
	for i := range consumeLogs {
		log := &consumeLogs[i]
		period := profitTrendPeriod(log.CreatedAt, granularity)
		if point := points[period]; point != nil {
			point.IncomeCNY += consumeLocalChargeCNY(log)
		}
		settings, ok := channelSettings[log.ChannelId]
		var settingsPointer *profitChannelSettings
		if ok {
			settingsPointer = &settings
		}
		cost, priced, _, _ := consumeCostCNY(log, settingsPointer)
		if !priced {
			continue
		}
		if point := points[period]; point != nil {
			point.ExpenseCNY += cost
		}
	}
	for _, point := range ordered {
		point.NetCNY = point.IncomeCNY - point.ExpenseCNY
	}
	return &ProfitTrends{Granularity: granularity, Items: ordered}, nil
}

func validateUpstreamBillingEntry(entry UpstreamBillingEntry) error {
	if entry.Quota < 0 {
		return fmt.Errorf("upstream quota must not be negative")
	}
	if entry.QuotaPerUnit <= 0 || math.IsNaN(entry.QuotaPerUnit) || math.IsInf(entry.QuotaPerUnit, 0) {
		return fmt.Errorf("upstream quota_per_unit must be positive")
	}
	if entry.CostCNY < 0 || math.IsNaN(entry.CostCNY) || math.IsInf(entry.CostCNY, 0) {
		return fmt.Errorf("upstream cost must be finite and non-negative")
	}
	return nil
}
