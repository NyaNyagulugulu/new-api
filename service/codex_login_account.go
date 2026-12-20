package service

import (
	"context"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

const (
	codexPasswordSecretDomain = "codex-account-password"
	codexTOTPSecretDomain     = "codex-account-totp"
	codexReloginTimeout       = 12 * time.Minute
)

var (
	codexReloginMu       sync.Mutex
	codexReloginAccounts = map[int]struct{}{}

	// This boundary owns the browser login. Tests replace it to verify the
	// credential-refresh path without launching Chromium.
	codexAccountReloginRunner = func(ctx context.Context, accountID int, session *codexVerifySession, force bool) {
		reloginCodexAccountWithSession(ctx, accountID, func(ctx context.Context, input CodexLoginInput, proxyURL string) (*CodexOAuthKey, error) {
			return loginCodexAccount(ctx, input, proxyURL, true)
		}, session, force)
	}
)

// SaveCodexAccountLogin upserts the account by email, encrypts the reusable
// login credentials, and marks the OAuth credential active. A one-time TOTP
// verification code is never persisted. Existing login secrets are preserved
// when a re-login omits an unchanged TOTP secret.
func SaveCodexAccountLogin(input CodexLoginInput, key *CodexOAuthKey, name string) (*model.CodexAccount, error) {
	if key == nil {
		return nil, fmt.Errorf("Codex credential is required")
	}
	email := strings.ToLower(strings.TrimSpace(input.Email))
	if email == "" {
		email = strings.ToLower(strings.TrimSpace(key.Email))
	}
	if email == "" {
		if extracted, ok := ExtractEmailFromJWT(key.IDToken); ok {
			email = strings.ToLower(strings.TrimSpace(extracted))
		}
	}
	if email == "" {
		if extracted, ok := ExtractEmailFromJWT(key.AccessToken); ok {
			email = strings.ToLower(strings.TrimSpace(extracted))
		}
	}
	if email == "" {
		return nil, fmt.Errorf("Codex account email is required")
	}
	if strings.TrimSpace(key.AccountID) == "" {
		if accountID, ok := ExtractCodexAccountIDFromJWT(key.AccessToken); ok {
			key.AccountID = accountID
		}
	}
	if strings.TrimSpace(key.AccountID) == "" {
		return nil, fmt.Errorf("Codex account ID is required")
	}
	if strings.TrimSpace(key.Email) == "" {
		key.Email = email
	}

	passwordCiphertext, err := common.EncryptServerSecret(codexPasswordSecretDomain, input.Password)
	if err != nil {
		return nil, fmt.Errorf("encrypt Codex login password: %w", err)
	}
	totpCiphertext := ""
	if strings.TrimSpace(input.TOTPSecret) != "" {
		totpKey, err := normalizeCodexTOTPSecret(input.TOTPSecret)
		if err != nil {
			return nil, err
		}
		normalized := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(totpKey)
		totpCiphertext, err = common.EncryptServerSecret(codexTOTPSecretDomain, normalized)
		if err != nil {
			return nil, fmt.Errorf("encrypt Codex TOTP secret: %w", err)
		}
	}
	encodedKey, err := common.Marshal(key)
	if err != nil {
		return nil, err
	}

	now := time.Now().Unix()
	existing, err := model.GetCodexAccountByEmail(email)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		if strings.TrimSpace(name) == "" {
			name = strings.TrimSpace(key.Email)
		}
		if strings.TrimSpace(name) == "" {
			name = strings.TrimSpace(key.AccountID)
		}
		account := &model.CodexAccount{
			Name:                 name,
			Email:                email,
			Key:                  string(encodedKey),
			PasswordCiphertext:   passwordCiphertext,
			TOTPSecretCiphertext: totpCiphertext,
			AuthStatus:           model.CodexAuthStatusActive,
			AuthUpdatedTime:      now,
			BaseURL:              constant.GetChannelBaseURL(constant.ChannelTypeCodex),
			Group:                "default",
			PoolGroup:            "default",
			Status:               common.ChannelStatusEnabled,
		}
		if err := account.Insert(); err != nil {
			return nil, err
		}
		ClearPoolAccountCooldown(account.Id)
		return account, nil
	case err != nil:
		return nil, err
	}

	updates := map[string]any{
		"email":               email,
		"key":                 string(encodedKey),
		"password_ciphertext": passwordCiphertext,
		"auth_status":         model.CodexAuthStatusActive,
		"auth_updated_time":   now,
	}
	if totpCiphertext != "" {
		updates["totp_secret_ciphertext"] = totpCiphertext
	}
	if strings.TrimSpace(existing.Name) == "" && strings.TrimSpace(name) != "" {
		updates["name"] = strings.TrimSpace(name)
	}
	if err := model.UpdateCodexAccount(existing.Id, updates); err != nil {
		return nil, err
	}
	ClearPoolAccountCooldown(existing.Id)
	return model.GetCodexAccountById(existing.Id)
}

func handleCodexAccountUnauthorized(accountID int) {
	if accountID <= 0 {
		return
	}
	MarkPoolAccountCooldown(accountID, defaultPoolAccountCooldown)

	account, err := model.GetCodexAccountById(accountID)
	if err != nil {
		common.SysError(common.LogText("codex account automatic re-login: load account_id=%d failed: %v", accountID, err))
		startCodexAccountRelogin(accountID)
		return
	}
	if account.Status != common.ChannelStatusEnabled && account.Status != common.ChannelStatusAutoDisabled {
		return
	}
	switch account.AuthStatus {
	case model.CodexAuthStatusReauthRequired,
		model.CodexAuthStatusLoginFailed,
		model.CodexAuthStatusEmailVerificationNeeded,
		model.CodexAuthStatusTOTPVerificationNeeded,
		model.CodexAuthStatusBanned:
		return
	}
	if err := model.UpdateCodexAccount(accountID, map[string]any{
		"auth_status":       model.CodexAuthStatusReloginPending,
		"auth_updated_time": time.Now().Unix(),
	}); err != nil {
		common.SysError(common.LogText("codex account automatic re-login: mark account_id=%d pending failed: %v", accountID, err))
	}
	startCodexAccountRelogin(accountID)
}

func startCodexAccountRelogin(accountID int) (*codexVerifySession, bool) {
	return startCodexAccountReloginWithSession(accountID, false)
}

func startCodexAccountReloginWithSession(accountID int, force bool) (*codexVerifySession, bool) {
	if accountID <= 0 {
		return nil, false
	}
	codexReloginMu.Lock()
	if _, running := codexReloginAccounts[accountID]; running {
		existing := getCodexVerifySession(accountID)
		codexReloginMu.Unlock()
		return existing, false
	}
	session := registerCodexVerifySession(accountID)
	codexReloginAccounts[accountID] = struct{}{}
	codexReloginMu.Unlock()

	gopool.Go(func() {
		defer func() {
			codexReloginMu.Lock()
			delete(codexReloginAccounts, accountID)
			codexReloginMu.Unlock()
			session.finish(CodexVerifyOutcome{Code: "codex_login_failed", Message: "Codex login failed. Please try again."})
		}()
		ctx, cancel := context.WithTimeout(context.Background(), codexReloginTimeout)
		defer cancel()
		codexAccountReloginRunner(ctx, accountID, session, force)
	})
	return session, true
}

func reloginCodexAccount(
	ctx context.Context,
	accountID int,
	login func(context.Context, CodexLoginInput, string) (*CodexOAuthKey, error),
) {
	reloginCodexAccountWithSession(ctx, accountID, login, nil, false)
}

func reloginCodexAccountWithSession(
	ctx context.Context,
	accountID int,
	login func(context.Context, CodexLoginInput, string) (*CodexOAuthKey, error),
	session *codexVerifySession,
	force bool,
) {
	outcome := CodexVerifyOutcome{Code: "codex_login_failed", Message: "Codex login failed. Please try again."}
	defer func() { session.finish(outcome) }()

	account, err := model.GetCodexAccountById(accountID)
	if err != nil {
		common.SysError(common.LogText("codex account automatic re-login: load account_id=%d failed: %v", accountID, err))
		return
	}
	if account.Status != common.ChannelStatusEnabled && account.Status != common.ChannelStatusAutoDisabled {
		return
	}
	if account.AuthStatus == model.CodexAuthStatusBanned {
		outcome = CodexVerifyOutcome{Code: "codex_account_banned", Message: "This account has been banned or deactivated."}
		return
	}
	originalAuthStatus := account.AuthStatus
	hasStoredTOTP := strings.TrimSpace(account.TOTPSecretCiphertext) != ""
	if !force {
		switch account.AuthStatus {
		case model.CodexAuthStatusReauthRequired,
			model.CodexAuthStatusLoginFailed,
			model.CodexAuthStatusEmailVerificationNeeded,
			model.CodexAuthStatusTOTPVerificationNeeded:
			return
		}
	}
	if err := model.UpdateCodexAccount(accountID, map[string]any{
		"auth_status":       model.CodexAuthStatusReloginPending,
		"auth_updated_time": time.Now().Unix(),
	}); err != nil {
		common.SysError(common.LogText("codex account automatic re-login: mark account_id=%d pending failed: %v", accountID, err))
		return
	}

	email := strings.ToLower(strings.TrimSpace(account.Email))
	if email == "" {
		if key, parseErr := parseCodexOAuthKey(account.Key); parseErr == nil {
			email = strings.ToLower(strings.TrimSpace(key.Email))
			if email == "" {
				if extracted, ok := ExtractEmailFromJWT(key.IDToken); ok {
					email = strings.ToLower(strings.TrimSpace(extracted))
				}
			}
			if email == "" {
				if extracted, ok := ExtractEmailFromJWT(key.AccessToken); ok {
					email = strings.ToLower(strings.TrimSpace(extracted))
				}
			}
		}
	}
	if email == "" || strings.TrimSpace(account.PasswordCiphertext) == "" {
		setCodexAccountReloginFailure(accountID, model.CodexAuthStatusReauthRequired, ErrCodexLoginInvalidCredentials)
		outcome = CodexVerifyOutcome{Code: "codex_invalid_credentials", Message: "Invalid email or password"}
		return
	}
	password, err := common.DecryptServerSecret(codexPasswordSecretDomain, account.PasswordCiphertext)
	if err != nil {
		setCodexAccountReloginFailure(accountID, model.CodexAuthStatusLoginFailed, err)
		return
	}
	totpSecret := ""
	if strings.TrimSpace(account.TOTPSecretCiphertext) != "" {
		totpSecret, err = common.DecryptServerSecret(codexTOTPSecretDomain, account.TOTPSecretCiphertext)
		if err != nil {
			setCodexAccountReloginFailure(accountID, model.CodexAuthStatusLoginFailed, err)
			return
		}
	}

	key, err := login(ctx, CodexLoginInput{
		Email:        email,
		Password:     password,
		TOTPSecret:   totpSecret,
		verification: session,
	}, CodexProxyForAccount(account))
	if err != nil {
		if errors.Is(err, ErrCodexLoginAccountBanned) {
			setCodexAccountBanned(accountID, err)
			outcome = CodexVerifyOutcome{Code: "codex_account_banned", Message: "This account has been banned or deactivated."}
			return
		}
		if session != nil && session.waitingKind() != "" &&
			(ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			MarkPoolAccountCooldown(accountID, maxPoolAccountCooldown)
			common.SysError(common.LogText("codex account automatic re-login: account_id=%d verification timed out", accountID))
			outcome = CodexVerifyOutcome{Code: "codex_verification_expired", Message: "Verification timed out. Please try again."}
			return
		}
		if isTransientCodexLoginError(err) {
			retryStatus := originalAuthStatus
			switch originalAuthStatus {
			case model.CodexAuthStatusEmailVerificationNeeded,
				model.CodexAuthStatusTOTPVerificationNeeded,
				model.CodexAuthStatusReauthRequired:
			default:
				if strings.TrimSpace(account.PasswordCiphertext) != "" && !hasStoredTOTP {
					retryStatus = model.CodexAuthStatusTOTPVerificationNeeded
				} else {
					retryStatus = model.CodexAuthStatusReloginPending
				}
			}
			MarkPoolAccountCooldown(accountID, defaultPoolAccountCooldown)
			if updateErr := model.UpdateCodexAccount(accountID, map[string]any{
				"auth_status":       retryStatus,
				"auth_updated_time": time.Now().Unix(),
			}); updateErr != nil {
				common.SysError(common.LogText("codex account automatic re-login: save retry status account_id=%d failed: %v", accountID, updateErr))
			}
			common.SysError(common.LogText("codex account automatic re-login failed: account_id=%d status=%s error=%v", accountID, retryStatus, err))
			outcome = CodexVerifyOutcome{Code: "codex_login_failed", Message: "Codex login failed. Please try again."}
			return
		}
		status := model.CodexAuthStatusLoginFailed
		outcome = CodexVerifyOutcome{Code: "codex_login_failed", Message: "Codex login failed. Please try again."}
		switch {
		case errors.Is(err, ErrCodexLoginVerificationRequired):
			status = model.CodexAuthStatusEmailVerificationNeeded
			outcome = codexVerifyNeedOutcome(CodexVerifyKindEmail)
		case errors.Is(err, ErrCodexLoginTOTPRequired):
			if session != nil {
				status = model.CodexAuthStatusTOTPVerificationNeeded
			} else {
				status = model.CodexAuthStatusReauthRequired
			}
			outcome = codexVerifyNeedOutcome(CodexVerifyKindTOTP)
		case errors.Is(err, ErrCodexLoginInvalidTOTPSecret):
			status = model.CodexAuthStatusReauthRequired
			outcome = CodexVerifyOutcome{Code: "codex_invalid_totp_secret", Message: "Enter a valid Base32 TOTP secret"}
		case errors.Is(err, ErrCodexLoginInvalidCredentials):
			outcome = CodexVerifyOutcome{Code: "codex_invalid_credentials", Message: "Invalid email or password"}
		case errors.Is(err, ErrCodexLoginEmailCodeRejected):
			outcome = CodexVerifyOutcome{Code: "codex_email_code_rejected", Message: "The email verification code was rejected. Try again."}
		case errors.Is(err, ErrCodexLoginTOTPRejected):
			outcome = CodexVerifyOutcome{Code: "codex_totp_rejected", Message: "The TOTP verification code was rejected. Try again."}
		}
		setCodexAccountReloginFailure(accountID, status, err)
		return
	}
	if key == nil {
		setCodexAccountReloginFailure(accountID, model.CodexAuthStatusLoginFailed, fmt.Errorf("empty OAuth credential"))
		return
	}

	key.Email = email
	if strings.TrimSpace(key.AccountID) == "" {
		if accountIDFromToken, ok := ExtractCodexAccountIDFromJWT(key.AccessToken); ok {
			key.AccountID = accountIDFromToken
		}
	}
	if strings.TrimSpace(key.AccountID) == "" {
		setCodexAccountReloginFailure(accountID, model.CodexAuthStatusLoginFailed, fmt.Errorf("missing account ID"))
		return
	}
	encoded, err := common.Marshal(key)
	if err != nil {
		setCodexAccountReloginFailure(accountID, model.CodexAuthStatusLoginFailed, err)
		return
	}
	if err := model.UpdateCodexAccount(accountID, map[string]any{
		"key":               string(encoded),
		"email":             email,
		"auth_status":       model.CodexAuthStatusActive,
		"auth_updated_time": time.Now().Unix(),
	}); err != nil {
		common.SysError(common.LogText("codex account automatic re-login: save account_id=%d failed: %v", accountID, err))
		return
	}
	ClearPoolAccountCooldown(accountID)
	common.SysLog(common.LogText("codex account automatic re-login succeeded: account_id=%d", accountID))
	outcome = CodexVerifyOutcome{Success: true}
}

func setCodexAccountBanned(accountID int, err error) {
	MarkPoolAccountCooldown(accountID, maxPoolAccountCooldown)
	if updateErr := model.UpdateCodexAccount(accountID, map[string]any{
		"auth_status":       model.CodexAuthStatusBanned,
		"status":            common.ChannelStatusAutoDisabled,
		"disabled_reason":   "Account banned",
		"auth_updated_time": time.Now().Unix(),
	}); updateErr != nil {
		common.SysError(common.LogText("codex account automatic re-login: disable banned account_id=%d failed: %v", accountID, updateErr))
	}
	common.SysError(common.LogText("codex account automatic re-login failed: account_id=%d status=%s error=%v", accountID, model.CodexAuthStatusBanned, err))
}

func setCodexAccountReloginFailure(accountID int, status string, err error) {
	MarkPoolAccountCooldown(accountID, maxPoolAccountCooldown)
	if updateErr := model.UpdateCodexAccount(accountID, map[string]any{
		"auth_status":       status,
		"auth_updated_time": time.Now().Unix(),
	}); updateErr != nil {
		common.SysError(common.LogText("codex account automatic re-login: save account_id=%d status=%s failed: %v", accountID, status, updateErr))
	}
	common.SysError(common.LogText("codex account automatic re-login failed: account_id=%d status=%s error=%v", accountID, status, err))
}
