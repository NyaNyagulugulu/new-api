package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"

	"github.com/bytedance/gopkg/util/gopool"
)

const (
	newAPIUpstreamBillingTick             = 15 * time.Second
	newAPIUpstreamBillingDefaultInterval  = 2 * time.Minute
	newAPIUpstreamBillingDefaultLookback  = 24 * time.Hour
	newAPIUpstreamBillingExpireInterval   = 5 * time.Minute
	newAPIUpstreamBillingRequestTimeout   = 20 * time.Second
	newAPIUpstreamBillingMaxResponseBytes = 16 << 20
)

type upstreamLogEntry struct {
	RequestID string `json:"request_id"`
	Type      int    `json:"type"`
	Quota     int64  `json:"quota"`
}

type upstreamLogResponse struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type upstreamStatusResponse struct {
	Success bool `json:"success"`
	Data    struct {
		QuotaPerUnit float64 `json:"quota_per_unit"`
	} `json:"data"`
}

type upstreamBillingHTTPError struct {
	StatusCode int
	RetryAfter time.Duration
}

func (e *upstreamBillingHTTPError) Error() string {
	return fmt.Sprintf("upstream billing endpoint returned HTTP %d", e.StatusCode)
}

var newAPIUpstreamBillingState = struct {
	sync.Mutex
	nextHostAttempt map[string]time.Time
	lastChannel     map[string]int
	keyCursor       map[int]int
	quotaPerUnit    map[string]cachedQuotaPerUnit
	lastExpireCheck time.Time
}{
	nextHostAttempt: make(map[string]time.Time),
	lastChannel:     make(map[string]int),
	keyCursor:       make(map[int]int),
	quotaPerUnit:    make(map[string]cachedQuotaPerUnit),
}

type cachedQuotaPerUnit struct {
	value     float64
	expiresAt time.Time
}

func newAPIUpstreamBillingEnvDuration(name string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(common.GetEnvOrDefaultString(name, ""))
	if raw == "" {
		return fallback
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds <= 0 {
		return fallback
	}
	return time.Duration(seconds) * time.Second
}

// StartNewAPIUpstreamBillingSync polls each New API upstream token's recent
// consume logs and records the exact quota against the local request id.
func StartNewAPIUpstreamBillingSync() {
	if !common.IsMasterNode ||
		!common.GetEnvOrDefaultBool("NEWAPI_UPSTREAM_BILLING_SYNC_ENABLED", true) {
		return
	}
	interval := newAPIUpstreamBillingEnvDuration(
		"NEWAPI_UPSTREAM_BILLING_SYNC_INTERVAL_SECONDS",
		newAPIUpstreamBillingDefaultInterval,
	)
	lookback := newAPIUpstreamBillingEnvDuration(
		"NEWAPI_UPSTREAM_BILLING_LOOKBACK_SECONDS",
		newAPIUpstreamBillingDefaultLookback,
	)
	gopool.Go(func() {
		backfillNewAPIUpstreamBilling(context.Background(), lookback)
		ticker := time.NewTicker(newAPIUpstreamBillingTick)
		defer ticker.Stop()
		for {
			runNewAPIUpstreamBillingSyncPass(context.Background(), interval, lookback)
			<-ticker.C
		}
	})
}

func backfillNewAPIUpstreamBilling(ctx context.Context, lookback time.Duration) {
	channels, err := model.GetAllChannels(0, -1, false, true)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("query New API channels for upstream billing backfill failed: %v", err))
		return
	}
	since := time.Now().Add(-lookback).Unix()
	for _, channel := range channels {
		if channel.Type != constant.ChannelTypeNewAPI {
			continue
		}
		if _, err := model.MarkNewAPIUpstreamBillingPending(channel.Id, since); err != nil {
			logger.LogWarn(ctx, common.LogText(
				"backfill New API upstream billing failed: channel_id=%d error=%v",
				channel.Id, err,
			))
		}
	}
}

func runNewAPIUpstreamBillingSyncPass(ctx context.Context, interval time.Duration, lookback time.Duration) {
	now := time.Now()
	lookbackCutoff := now.Add(-lookback).Unix()
	newAPIUpstreamBillingState.Lock()
	expireDue := now.Sub(newAPIUpstreamBillingState.lastExpireCheck) >= newAPIUpstreamBillingExpireInterval
	if expireDue {
		newAPIUpstreamBillingState.lastExpireCheck = now
	}
	newAPIUpstreamBillingState.Unlock()
	if expireDue {
		if _, err := model.ExpirePendingUpstreamBilling(lookbackCutoff); err != nil {
			logger.LogWarn(ctx, common.LogText("expire pending New API upstream billing failed: %v", err))
		}
	}
	pending, err := model.PendingUpstreamBillingChannels(lookbackCutoff, 50)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("query pending New API upstream billing failed: %v", err))
		return
	}
	if len(pending) == 0 {
		return
	}

	channelsByHost := make(map[string][]int)
	for _, row := range pending {
		channel, err := model.CacheGetChannel(row.ChannelID)
		if err != nil || channel.Type != constant.ChannelTypeNewAPI {
			continue
		}
		host, err := newAPIUpstreamBillingHost(channel.GetBaseURL())
		if err != nil {
			continue
		}
		channelsByHost[host] = append(channelsByHost[host], channel.Id)
	}

	for host, channelIDs := range channelsByHost {
		if !newAPIUpstreamBillingHostReady(host, now) {
			continue
		}
		sort.Ints(channelIDs)
		channelID := nextNewAPIUpstreamBillingChannel(host, channelIDs)
		if channelID <= 0 {
			continue
		}
		channel, err := model.CacheGetChannel(channelID)
		if err != nil {
			continue
		}
		next, err := syncNewAPIUpstreamBillingChannel(ctx, channel)
		if err != nil {
			logger.LogWarn(ctx, common.LogText(
				"sync New API upstream billing failed: channel_id=%d error=%v",
				channel.Id, err,
			))
		}
		if next <= 0 {
			next = interval
		}
		newAPIUpstreamBillingSetNextAttempt(host, time.Now().Add(next))
	}
}

func nextNewAPIUpstreamBillingChannel(host string, channelIDs []int) int {
	if len(channelIDs) == 0 {
		return 0
	}
	newAPIUpstreamBillingState.Lock()
	defer newAPIUpstreamBillingState.Unlock()
	lastID := newAPIUpstreamBillingState.lastChannel[host]
	for _, channelID := range channelIDs {
		if channelID > lastID {
			newAPIUpstreamBillingState.lastChannel[host] = channelID
			return channelID
		}
	}
	channelID := channelIDs[0]
	newAPIUpstreamBillingState.lastChannel[host] = channelID
	return channelID
}

func newAPIUpstreamBillingHost(baseURL string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Host == "" {
		return "", errors.New("invalid upstream base URL")
	}
	return strings.ToLower(parsed.Scheme + "://" + parsed.Host), nil
}

func newAPIUpstreamBillingHostReady(host string, now time.Time) bool {
	newAPIUpstreamBillingState.Lock()
	defer newAPIUpstreamBillingState.Unlock()
	return !now.Before(newAPIUpstreamBillingState.nextHostAttempt[host])
}

func newAPIUpstreamBillingSetNextAttempt(host string, next time.Time) {
	newAPIUpstreamBillingState.Lock()
	defer newAPIUpstreamBillingState.Unlock()
	newAPIUpstreamBillingState.nextHostAttempt[host] = next
}

func syncNewAPIUpstreamBillingChannel(ctx context.Context, channel *model.Channel) (time.Duration, error) {
	keys := []string{strings.TrimSpace(channel.Key)}
	if channel.ChannelInfo.IsMultiKey {
		keys = channel.GetKeys()
	}
	if len(keys) == 0 {
		return 0, errors.New("New API channel has no keys")
	}
	keyIndex := nextNewAPIUpstreamBillingKeyIndex(channel.Id, len(keys))
	key := strings.TrimSpace(keys[keyIndex])
	if key == "" {
		return 0, errors.New("New API channel key is empty")
	}
	quotaPerUnit, err := newAPIUpstreamQuotaPerUnit(ctx, channel)
	if err != nil {
		return 0, err
	}
	entries, retryAfter, err := fetchNewAPIUpstreamBillingLogs(ctx, channel, key, quotaPerUnit)
	if err != nil {
		if retryAfter > 0 {
			return retryAfter, err
		}
		var httpErr *upstreamBillingHTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusTooManyRequests {
			return 5 * time.Minute, err
		}
		return 0, err
	}
	if len(entries) == 0 {
		return 0, nil
	}
	if _, err := model.ApplyUpstreamBilling(channel.Id, entries); err != nil {
		return 0, err
	}
	return 0, nil
}

func nextNewAPIUpstreamBillingKeyIndex(channelID int, keyCount int) int {
	newAPIUpstreamBillingState.Lock()
	defer newAPIUpstreamBillingState.Unlock()
	index := newAPIUpstreamBillingState.keyCursor[channelID]
	if index < 0 || index >= keyCount {
		index = 0
	}
	newAPIUpstreamBillingState.keyCursor[channelID] = (index + 1) % keyCount
	return index
}

func newAPIUpstreamQuotaPerUnit(ctx context.Context, channel *model.Channel) (float64, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(channel.GetBaseURL()), "/")
	now := time.Now()
	newAPIUpstreamBillingState.Lock()
	cached, ok := newAPIUpstreamBillingState.quotaPerUnit[baseURL]
	newAPIUpstreamBillingState.Unlock()
	if ok && now.Before(cached.expiresAt) {
		return cached.value, nil
	}

	body, err := getNewAPIUpstreamJSON(ctx, channel, baseURL+"/api/status", "")
	if err != nil {
		return 0, err
	}
	var response upstreamStatusResponse
	if err := common.Unmarshal(body, &response); err != nil {
		return 0, err
	}
	if response.Data.QuotaPerUnit <= 0 ||
		math.IsNaN(response.Data.QuotaPerUnit) ||
		math.IsInf(response.Data.QuotaPerUnit, 0) {
		return 0, errors.New("upstream /api/status has no valid quota_per_unit")
	}
	newAPIUpstreamBillingState.Lock()
	newAPIUpstreamBillingState.quotaPerUnit[baseURL] = cachedQuotaPerUnit{
		value:     response.Data.QuotaPerUnit,
		expiresAt: now.Add(10 * time.Minute),
	}
	newAPIUpstreamBillingState.Unlock()
	return response.Data.QuotaPerUnit, nil
}

func fetchNewAPIUpstreamBillingLogs(ctx context.Context, channel *model.Channel, key string, quotaPerUnit float64) ([]model.UpstreamBillingEntry, time.Duration, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(channel.GetBaseURL()), "/")
	body, err := getNewAPIUpstreamJSON(ctx, channel, baseURL+"/api/log/token?p=0&page_size=1000", key)
	if err != nil {
		var httpErr *upstreamBillingHTTPError
		if errors.As(err, &httpErr) {
			return nil, httpErr.RetryAfter, err
		}
		return nil, 0, err
	}
	var response upstreamLogResponse
	if err := common.Unmarshal(body, &response); err != nil {
		return nil, 0, fmt.Errorf("invalid upstream log response: %w", err)
	}
	if !response.Success {
		return nil, 0, fmt.Errorf("upstream log query failed: %s", response.Message)
	}
	upstreamLogs, err := decodeNewAPIUpstreamBillingLogs(response.Data)
	if err != nil {
		return nil, 0, err
	}
	now := time.Now().Unix()
	entries := make([]model.UpstreamBillingEntry, 0, len(upstreamLogs))
	for _, upstreamLog := range upstreamLogs {
		if upstreamLog.Type != model.LogTypeConsume ||
			strings.TrimSpace(upstreamLog.RequestID) == "" ||
			upstreamLog.Quota < 0 {
			continue
		}
		costUSD := float64(upstreamLog.Quota) / quotaPerUnit
		if math.IsNaN(costUSD) || math.IsInf(costUSD, 0) {
			continue
		}
		entries = append(entries, model.UpstreamBillingEntry{
			RequestID:       upstreamLog.RequestID,
			Quota:           upstreamLog.Quota,
			QuotaPerUnit:    quotaPerUnit,
			CostUSD:         costUSD,
			BillingSyncTime: now,
		})
	}
	return entries, 0, nil
}

func decodeNewAPIUpstreamBillingLogs(data json.RawMessage) ([]upstreamLogEntry, error) {
	var entries []upstreamLogEntry
	if err := common.Unmarshal(data, &entries); err == nil {
		return entries, nil
	}
	var page struct {
		Items []upstreamLogEntry `json:"items"`
	}
	if err := common.Unmarshal(data, &page); err == nil && page.Items != nil {
		return page.Items, nil
	}
	return nil, errors.New("invalid upstream log response data")
}

func getNewAPIUpstreamJSON(ctx context.Context, channel *model.Channel, requestURL string, key string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, newAPIUpstreamBillingRequestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, err
	}
	if key != "" {
		request.Header.Set("Authorization", "Bearer "+key)
	}
	request.Header.Set("Accept", "application/json")
	client, err := GetHttpClientWithProxySettings(channel.GetSetting().Proxy, channel.GetSetting())
	if err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		retryAfter := time.Duration(0)
		if seconds, parseErr := strconv.Atoi(strings.TrimSpace(response.Header.Get("Retry-After"))); parseErr == nil && seconds > 0 {
			retryAfter = time.Duration(seconds) * time.Second
		}
		return nil, &upstreamBillingHTTPError{StatusCode: response.StatusCode, RetryAfter: retryAfter}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, newAPIUpstreamBillingMaxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > newAPIUpstreamBillingMaxResponseBytes {
		return nil, errors.New("upstream billing response is too large")
	}
	return body, nil
}
