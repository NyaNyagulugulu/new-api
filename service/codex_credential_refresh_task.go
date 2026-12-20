package service

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"

	"github.com/bytedance/gopkg/util/gopool"
)

const (
	codexCredentialRefreshTickInterval = 10 * time.Minute
	codexCredentialRefreshThreshold    = 24 * time.Hour
	codexCredentialRefreshBatchSize    = 200
	codexCredentialRefreshTimeout      = 15 * time.Second
)

var (
	codexCredentialRefreshOnce    sync.Once
	codexCredentialRefreshRunning atomic.Bool
)

func shouldAutoRefreshCodexChannelStatus(status int) bool {
	return status == common.ChannelStatusEnabled || status == common.ChannelStatusAutoDisabled
}

func StartCodexCredentialAutoRefreshTask() {
	codexCredentialRefreshOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}

		gopool.Go(func() {
			logger.LogInfo(context.Background(), common.LogText("codex credential auto-refresh task started: tick=%s threshold=%s", codexCredentialRefreshTickInterval, codexCredentialRefreshThreshold))

			ticker := time.NewTicker(codexCredentialRefreshTickInterval)
			defer ticker.Stop()

			runCodexCredentialAutoRefreshOnce()
			for range ticker.C {
				runCodexCredentialAutoRefreshOnce()
			}
		})
	})
}

func runCodexCredentialAutoRefreshOnce() {
	if !codexCredentialRefreshRunning.CompareAndSwap(false, true) {
		return
	}
	defer codexCredentialRefreshRunning.Store(false)

	ctx := context.Background()
	now := time.Now()

	var refreshed int
	var scanned int

	offset := 0
	for {
		var accounts []*model.CodexAccount
		err := model.DB.
			Select("id", "name", "key", "status", "auth_status").
			Where("status = ? OR status = ?", common.ChannelStatusEnabled, common.ChannelStatusAutoDisabled).
			Order("id asc").
			Limit(codexCredentialRefreshBatchSize).
			Offset(offset).
			Find(&accounts).Error
		if err != nil {
			logger.LogError(ctx, common.LogText("codex credential auto-refresh: query accounts failed: %v", err))
			return
		}
		if len(accounts) == 0 {
			break
		}
		offset += codexCredentialRefreshBatchSize

		for _, account := range accounts {
			if account == nil {
				continue
			}
			scanned++

			switch account.AuthStatus {
			case model.CodexAuthStatusReloginPending:
				handleCodexAccountUnauthorized(account.Id)
				continue
			case model.CodexAuthStatusReauthRequired,
				model.CodexAuthStatusLoginFailed,
				model.CodexAuthStatusEmailVerificationNeeded,
				model.CodexAuthStatusTOTPVerificationNeeded,
				model.CodexAuthStatusBanned:
				continue
			}

			rawKey := strings.TrimSpace(account.Key)
			if rawKey == "" {
				continue
			}

			oauthKey, err := parseCodexOAuthKey(rawKey)
			if err != nil {
				continue
			}

			refreshToken := strings.TrimSpace(oauthKey.RefreshToken)
			if refreshToken == "" {
				continue
			}

			expiredAtRaw := strings.TrimSpace(oauthKey.Expired)
			expiredAt, err := time.Parse(time.RFC3339, expiredAtRaw)
			if err == nil && !expiredAt.IsZero() && expiredAt.Sub(now) > codexCredentialRefreshThreshold {
				continue
			}

			refreshCtx, cancel := context.WithTimeout(ctx, codexCredentialRefreshTimeout)
			newKey, _, err := RefreshCodexAccountCredential(refreshCtx, account.Id)
			cancel()
			if err != nil {
				logger.LogWarn(ctx, common.LogText("codex credential auto-refresh: account_id=%d name=%s refresh failed: %v", account.Id, account.Name, err))
				continue
			}

			refreshed++
			logger.LogInfo(ctx, common.LogText("codex credential auto-refresh: account_id=%d name=%s refreshed, expires_at=%s", account.Id, account.Name, newKey.Expired))
		}
	}

	if common.DebugEnabled {
		logger.LogDebug(ctx, "codex credential auto-refresh: scanned=%d refreshed=%d", scanned, refreshed)
	}
}
