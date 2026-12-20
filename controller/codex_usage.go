package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/codex"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func GetCodexChannelUsage(c *gin.Context) {
	fetchCodexChannelWhamData(
		c,
		service.FetchCodexWhamUsage,
		common.LogText("failed to fetch codex usage"),
		"Failed to fetch usage. Please try again later",
	)
}

func GetCodexChannelRateLimitResetCredits(c *gin.Context) {
	fetchCodexChannelWhamData(
		c,
		service.FetchCodexWhamRateLimitResetCredits,
		common.LogText("failed to fetch codex reset credits"),
		"Failed to fetch reset credit details. Please try again later",
	)
}

func ResetCodexChannelUsage(c *gin.Context) {
	fetchCodexChannelWhamData(
		c,
		service.ConsumeCodexWhamRateLimitResetCredit,
		common.LogText("failed to reset codex usage"),
		"Failed to reset usage. Please try again later",
	)
}

func GetCodexAccountUsage(c *gin.Context) {
	fetchCodexAccountWhamData(
		c,
		service.FetchCodexWhamUsage,
		common.LogText("failed to fetch codex usage"),
		"Failed to fetch usage. Please try again later",
	)
}

func GetCodexAccountRateLimitResetCredits(c *gin.Context) {
	fetchCodexAccountWhamData(
		c,
		service.FetchCodexWhamRateLimitResetCredits,
		common.LogText("failed to fetch codex reset credits"),
		"Failed to fetch reset credit details. Please try again later",
	)
}

func ResetCodexAccountUsage(c *gin.Context) {
	fetchCodexAccountWhamData(
		c,
		service.ConsumeCodexWhamRateLimitResetCredit,
		common.LogText("failed to reset codex usage"),
		"Failed to reset usage. Please try again later",
	)
}

type codexWhamFetchFunc func(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	accessToken string,
	accountID string,
) (statusCode int, body []byte, err error)

func writeCodexWhamResponse(c *gin.Context, statusCode int, body []byte) {
	ok := statusCode >= 200 && statusCode < 300
	if !ok {
		body = []byte(common.PublicErrorFieldsJSON(string(body)))
	}
	var payload any
	if common.Unmarshal(body, &payload) != nil {
		payload = string(body)
	}

	resp := gin.H{
		"success":         ok,
		"message":         "",
		"upstream_status": statusCode,
		"data":            payload,
	}
	if !ok {
		resp["message"] = fmt.Sprintf("upstream status: %d", statusCode)
	}
	c.JSON(http.StatusOK, resp)
}

func fetchCodexChannelWhamData(
	c *gin.Context,
	fetch codexWhamFetchFunc,
	logPrefix string,
	userMessage string,
) {
	channelId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, fmt.Errorf("invalid channel id: %w", err))
		return
	}

	ch, err := model.GetChannelById(channelId, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if ch == nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "channel not found"})
		return
	}
	if ch.Type != constant.ChannelTypeCodex {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "channel type is not Codex"})
		return
	}
	if ch.ChannelInfo.IsMultiKey {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "multi-key channel is not supported"})
		return
	}

	oauthKey, err := codex.ParseOAuthKey(strings.TrimSpace(ch.Key))
	if err != nil {
		common.SysError(common.LogText("failed to parse oauth key: %s", err.Error()))
		common.ApiErrorT(c, "Failed to parse credentials. Please check the channel configuration")
		return
	}
	accessToken := strings.TrimSpace(oauthKey.AccessToken)
	accountID := strings.TrimSpace(oauthKey.AccountID)
	if accessToken == "" {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "codex channel: access_token is required"})
		return
	}
	if accountID == "" {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "codex channel: account_id is required"})
		return
	}

	setting := ch.GetSetting()
	proxy := service.CodexProxyForChannel(ch)
	client, err := service.GetHttpClientWithProxySettings(proxy, setting)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	statusCode, body, err := fetch(ctx, client, ch.GetBaseURL(), accessToken, accountID)
	if err != nil {
		common.SysError(logPrefix + ": " + err.Error())
		common.ApiErrorT(c, userMessage)
		return
	}

	if (statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden) && strings.TrimSpace(oauthKey.RefreshToken) != "" {
		refreshCtx, refreshCancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer refreshCancel()

		res, refreshErr := service.RefreshCodexOAuthTokenWithProxy(refreshCtx, oauthKey.RefreshToken, proxy)
		if refreshErr == nil {
			oauthKey.AccessToken = res.AccessToken
			oauthKey.RefreshToken = res.RefreshToken
			oauthKey.LastRefresh = time.Now().Format(time.RFC3339)
			oauthKey.Expired = res.ExpiresAt.Format(time.RFC3339)
			if strings.TrimSpace(oauthKey.Type) == "" {
				oauthKey.Type = "codex"
			}

			encoded, encErr := common.Marshal(oauthKey)
			if encErr == nil {
				if model.DB.Model(&model.Channel{}).Where("id = ?", ch.Id).Update("key", string(encoded)).Error == nil {
					model.BumpSyncTopic(model.SyncTopicChannels)
				}
				model.InitChannelCache()
			}

			ctx2, cancel2 := context.WithTimeout(c.Request.Context(), 15*time.Second)
			defer cancel2()
			statusCode, body, err = fetch(ctx2, client, ch.GetBaseURL(), oauthKey.AccessToken, accountID)
			if err != nil {
				common.SysError(common.LogText("%s after refresh: %s", logPrefix, err.Error()))
				common.ApiErrorT(c, userMessage)
				return
			}
		}
	}

	writeCodexWhamResponse(c, statusCode, body)
}

func fetchCodexAccountWhamData(
	c *gin.Context,
	fetch codexWhamFetchFunc,
	logPrefix string,
	userMessage string,
) {
	accountId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, fmt.Errorf("invalid account id: %w", err))
		return
	}

	account, err := model.GetCodexAccountById(accountId)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": "codex account not found"})
			return
		}
		common.ApiError(c, err)
		return
	}

	oauthKey, err := codex.ParseOAuthKey(strings.TrimSpace(account.Key))
	if err != nil {
		common.SysError(common.LogText("failed to parse oauth key: %s", err.Error()))
		common.ApiErrorT(c, "Failed to parse credentials. Please check the account configuration")
		return
	}
	accessToken := strings.TrimSpace(oauthKey.AccessToken)
	accountID := strings.TrimSpace(oauthKey.AccountID)
	if accessToken == "" {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "codex account: access_token is required"})
		return
	}
	if accountID == "" {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "codex account: account_id is required"})
		return
	}

	proxy := service.CodexProxyForAccount(account)
	client, err := service.GetHttpClientWithProxySettings(proxy, dto.ChannelSettings{Proxy: proxy})
	if err != nil {
		common.ApiError(c, err)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	statusCode, body, err := fetch(ctx, client, account.GetBaseURL(), accessToken, accountID)
	if err != nil {
		common.SysError(logPrefix + ": " + err.Error())
		common.ApiErrorT(c, userMessage)
		return
	}

	if (statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden) && strings.TrimSpace(oauthKey.RefreshToken) != "" {
		refreshed, _, refreshErr := service.RefreshCodexAccountCredential(c.Request.Context(), account.Id)
		if refreshErr == nil {
			accessToken = strings.TrimSpace(refreshed.AccessToken)
			if refreshedAccountID := strings.TrimSpace(refreshed.AccountID); refreshedAccountID != "" {
				accountID = refreshedAccountID
			}

			ctx2, cancel2 := context.WithTimeout(c.Request.Context(), 15*time.Second)
			defer cancel2()
			statusCode, body, err = fetch(ctx2, client, account.GetBaseURL(), accessToken, accountID)
			if err != nil {
				common.SysError(common.LogText("%s after refresh: %s", logPrefix, err.Error()))
				common.ApiErrorT(c, userMessage)
				return
			}
		}
	}

	writeCodexWhamResponse(c, statusCode, body)
}

// ListCodexAccounts returns display metadata only. JWT claims are labels, never
// proof of identity. Do not serialize the credential or the full account here.
func ListCodexAccounts(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	page := common.GetPageQuery(c)
	query := model.DB.Model(&model.CodexAccount{})
	var total int64
	if err := query.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	var rows []model.CodexAccount
	if err := query.Order("id DESC").Limit(page.GetPageSize()).Offset(page.GetStartIdx()).Find(&rows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		email, expired := strings.TrimSpace(row.Email), ""
		key, err := codex.ParseOAuthKey(row.Key)
		valid := err == nil && strings.TrimSpace(key.AccessToken) != "" && strings.TrimSpace(key.AccountID) != ""
		if err == nil {
			expired = key.Expired
			if email == "" {
				email = strings.TrimSpace(key.Email)
			}
			if email == "" {
				email, _ = service.ExtractEmailFromJWT(key.IDToken)
			}
			if email == "" {
				email, _ = service.ExtractEmailFromJWT(key.AccessToken)
			}
		}
		hasTOTP := strings.TrimSpace(row.TOTPSecretCiphertext) != ""
		items = append(items, gin.H{
			"id":                   row.Id,
			"name":                 row.Name,
			"test_model":           row.TestModel,
			"status":               row.Status,
			"priority":             row.GetPriority(),
			"weight":               row.GetWeight(),
			"base_url":             row.GetBaseURL(),
			"proxy":                row.Proxy,
			"pool_group":           row.PoolGroup,
			"group":                row.Group,
			"models":               row.Models,
			"email":                email,
			"expired":              expired,
			"valid":                valid,
			"auth_status":          row.AuthStatus,
			"auth_updated_time":    row.AuthUpdatedTime,
			"disabled_reason":      row.DisabledReason,
			"has_totp":             hasTOTP,
			"verification_type":    service.CodexVerificationKindForAccount(row),
			"verification_pending": service.HasPendingCodexVerification(row.Id),
		})
	}
	common.ApiSuccess(c, gin.H{"items": items, "total": total})
}

func resolveCodexAccount(c *gin.Context) (*model.CodexAccount, error) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		return nil, fmt.Errorf("invalid account ID")
	}
	account, err := model.GetCodexAccountById(id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("Codex account not found")
		}
		return nil, err
	}
	if account == nil {
		return nil, fmt.Errorf("Codex account not found")
	}
	return account, nil
}

func parseCodexPoolCredential(raw string) (*codex.OAuthKey, error) {
	key, err := codex.ParseOAuthKey(strings.TrimSpace(raw))
	if err != nil || strings.TrimSpace(key.AccessToken) == "" || strings.TrimSpace(key.AccountID) == "" {
		return nil, fmt.Errorf("auth.json must include access_token and account_id")
	}
	key.AccessToken = strings.TrimSpace(key.AccessToken)
	key.AccountID = strings.TrimSpace(key.AccountID)
	key.Email = strings.TrimSpace(key.Email)
	if key.Email == "" {
		key.Email, _ = service.ExtractEmailFromJWT(key.IDToken)
	}
	if key.Email == "" {
		key.Email, _ = service.ExtractEmailFromJWT(key.AccessToken)
	}
	return key, nil
}

func codexPoolAccountName(key *codex.OAuthKey, requested string) string {
	name := strings.TrimSpace(requested)
	if name != "" {
		return name
	}
	name = strings.TrimSpace(key.Email)
	if name == "" {
		name = strings.TrimSpace(key.AccountID)
	}
	return name
}

func insertCodexPoolAccount(key *codex.OAuthKey, name string) (*model.CodexAccount, error) {
	if key == nil {
		return nil, fmt.Errorf("credential is required")
	}
	if strings.TrimSpace(key.Email) == "" {
		if email, ok := service.ExtractEmailFromJWT(key.IDToken); ok {
			key.Email = email
		}
		if strings.TrimSpace(key.Email) == "" {
			if email, ok := service.ExtractEmailFromJWT(key.AccessToken); ok {
				key.Email = email
			}
		}
	}
	encoded, err := common.Marshal(key)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	existing, err := model.GetCodexAccountByEmail(key.Email)
	if err == nil {
		updates := map[string]any{
			"email":             strings.TrimSpace(key.Email),
			"key":               string(encoded),
			"auth_status":       model.CodexAuthStatusActive,
			"auth_updated_time": now,
		}
		if strings.TrimSpace(existing.Name) == "" && strings.TrimSpace(name) != "" {
			updates["name"] = strings.TrimSpace(name)
		}
		if err := model.UpdateCodexAccount(existing.Id, updates); err != nil {
			return nil, err
		}
		service.ClearPoolAccountCooldown(existing.Id)
		return model.GetCodexAccountById(existing.Id)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	// Models are discovered from the upstream account instead of being fixed
	// at creation time, so new Codex releases are routable immediately.
	account := model.CodexAccount{
		Name:            codexPoolAccountName(key, name),
		Email:           strings.TrimSpace(key.Email),
		Key:             string(encoded),
		AuthStatus:      model.CodexAuthStatusActive,
		AuthUpdatedTime: now,
		BaseURL:         constant.GetChannelBaseURL(constant.ChannelTypeCodex),
		Group:           "default",
		PoolGroup:       "default",
		Status:          common.ChannelStatusEnabled,
	}
	if err := account.Insert(); err != nil {
		return nil, err
	}
	return &account, nil
}

func syncCodexPoolAccountModels(account *model.CodexAccount) error {
	models, err := service.FetchCodexAccountModels(account)
	if err != nil {
		return err
	}
	if len(models) == 0 {
		return fmt.Errorf("Codex upstream returned no models")
	}
	account.Models = strings.Join(models, ",")
	return model.UpdateCodexAccount(account.Id, map[string]any{"models": account.Models})
}

func CreateCodexAccount(c *gin.Context) {
	var req struct {
		Name       string `json:"name"`
		Credential string `json:"credential"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	key, err := parseCodexPoolCredential(req.Credential)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	account, err := insertCodexPoolAccount(key, req.Name)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := syncCodexPoolAccountModels(account); err != nil {
		common.SysError(common.LogText("failed to fetch models for Codex account #%d: %v", account.Id, err))
	}
	common.ApiSuccess(c, gin.H{"id": account.Id, "models": account.Models})
}

func LoginCodexAccount(c *gin.Context) {
	var req struct {
		Email      string `json:"email"`
		Password   string `json:"password"`
		TOTPSecret string `json:"totp_secret"`
		TOTPCode   string `json:"totp_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	if strings.TrimSpace(req.Email) == "" || req.Password == "" {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Invalid email or password"), gin.H{"code": "codex_invalid_credentials"})
		return
	}
	proxy := ""
	if err := model.DB.Model(&model.Option{}).Where("key = ?", service.CodexPoolProxyOption).Select("value").Scan(&proxy).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 100*time.Second)
	defer cancel()
	key, err := service.LoginCodexAccount(ctx, service.CodexLoginInput{
		Email:      req.Email,
		Password:   req.Password,
		TOTPSecret: req.TOTPSecret,
		TOTPCode:   req.TOTPCode,
	}, proxy)
	if err != nil {
		writeCodexLoginError(c, err)
		return
	}
	account, err := service.SaveCodexAccountLogin(service.CodexLoginInput{
		Email:      req.Email,
		Password:   req.Password,
		TOTPSecret: req.TOTPSecret,
	}, key, "")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := syncCodexPoolAccountModels(account); err != nil {
		common.SysError(common.LogText("failed to fetch models for Codex account #%d: %v", account.Id, err))
	}
	common.ApiSuccess(c, gin.H{"id": account.Id, "email": account.Email, "name": account.Name, "models": account.Models})
}

func writeCodexLoginError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrCodexLoginTOTPRequired):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("This account requires a TOTP secret or verification code to sign in."), gin.H{"code": "codex_totp_required"})
	case errors.Is(err, service.ErrCodexLoginInvalidCredentials):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Invalid email or password"), gin.H{"code": "codex_invalid_credentials"})
	case errors.Is(err, service.ErrCodexLoginInvalidTOTPSecret):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Enter a valid Base32 TOTP secret"), gin.H{"code": "codex_invalid_totp_secret"})
	case errors.Is(err, service.ErrCodexLoginInvalidTOTPCode):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Enter a 6-digit TOTP verification code"), gin.H{"code": "codex_invalid_totp_code"})
	case errors.Is(err, service.ErrCodexLoginTOTPRejected):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("The TOTP verification code was rejected. Check the secret or code and try again."), gin.H{"code": "codex_totp_rejected"})
	case errors.Is(err, service.ErrCodexLoginEmailCodeRejected):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("The email verification code was rejected. Try again."), gin.H{"code": "codex_email_code_rejected"})
	case errors.Is(err, service.ErrCodexLoginVerificationRequired):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("This account requires additional verification that cannot be completed automatically."), gin.H{"code": "codex_verification_required"})
	case errors.Is(err, service.ErrCodexLoginAccountBanned):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("This account has been banned or deactivated."), gin.H{"code": "codex_account_banned"})
	case errors.Is(err, service.ErrCodexLoginBusy):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Another Codex login is already in progress. Try again in a moment."), gin.H{"code": "codex_login_busy"})
	case errors.Is(err, service.ErrCodexLoginUnavailable):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Codex login is unavailable on this server. Install Chromium and Xvfb."), gin.H{"code": "codex_login_unavailable"})
	default:
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Codex login failed. Please try again."), gin.H{"code": "codex_login_failed"})
	}
}

func VerifyCodexAccount(c *gin.Context) {
	account, err := resolveCodexAccount(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var req struct {
		Code string `json:"code"`
		Kind string `json:"kind"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	outcome, err := service.VerifyCodexAccount(c.Request.Context(), account.Id, req.Kind, req.Code)
	if err != nil {
		if errors.Is(err, service.ErrCodexVerificationNotAvailable) {
			common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Verification is not available for this account."), gin.H{"code": "codex_verification_not_available"})
			return
		}
		common.ApiError(c, err)
		return
	}
	if outcome.Success {
		common.ApiSuccess(c, gin.H{"verified": true})
		return
	}
	fields := gin.H{"code": outcome.Code}
	if outcome.Need != "" {
		fields["need"] = outcome.Need
	}
	common.ApiErrorStatus(c, http.StatusOK, common.NewMessage(outcome.Message), fields)
}

func UpdateCodexAccount(c *gin.Context) {
	account, err := resolveCodexAccount(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var req struct {
		PoolGroup *string `json:"pool_group"`
		Status    *int    `json:"status"`
		Name      *string `json:"name"`
		Models    *string `json:"models"`
		Group     *string `json:"group"`
		Priority  *int64  `json:"priority"`
		Weight    *uint   `json:"weight"`
		BaseURL   *string `json:"base_url"`
		Proxy     *string `json:"proxy"`
		TestModel *string `json:"test_model"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	updates := map[string]any{}
	if req.Status != nil {
		if *req.Status != common.ChannelStatusEnabled && *req.Status != common.ChannelStatusManuallyDisabled {
			common.ApiError(c, fmt.Errorf("invalid account status"))
			return
		}
		updates["status"] = *req.Status
		if *req.Status == common.ChannelStatusEnabled {
			updates["disabled_reason"] = ""
			service.ClearPoolAccountCooldown(account.Id)
		}
	}
	if req.PoolGroup != nil && strings.TrimSpace(*req.PoolGroup) != "" {
		updates["pool_group"] = strings.TrimSpace(*req.PoolGroup)
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		updates["name"] = strings.TrimSpace(*req.Name)
	}
	if req.Models != nil {
		updates["models"] = *req.Models
	}
	if req.Group != nil && strings.TrimSpace(*req.Group) != "" {
		updates["group"] = strings.TrimSpace(*req.Group)
	}
	if req.Priority != nil {
		updates["priority"] = *req.Priority
	}
	if req.Weight != nil {
		updates["weight"] = *req.Weight
	}
	if req.BaseURL != nil {
		updates["base_url"] = strings.TrimSpace(*req.BaseURL)
	}
	if req.TestModel != nil {
		updates["test_model"] = strings.TrimSpace(*req.TestModel)
	}
	if req.Proxy != nil {
		updates["proxy"] = strings.TrimSpace(*req.Proxy)
	}
	if err := model.UpdateCodexAccount(account.Id, updates); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"id": account.Id})
}

func DeleteCodexAccount(c *gin.Context) {
	account, err := resolveCodexAccount(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.DeleteCodexAccountById(account.Id); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func RefreshCodexAccount(c *gin.Context) {
	account, err := resolveCodexAccount(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if service.CodexVerificationKindForAccount(account) != "" {
		outcome, err := service.StartCodexAccountVerification(c.Request.Context(), account.Id)
		if err != nil {
			if errors.Is(err, service.ErrCodexVerificationNotAvailable) {
				common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Verification is not available for this account."), gin.H{"code": "codex_verification_not_available"})
				return
			}
			common.ApiError(c, err)
			return
		}
		service.ClearPoolAccountCooldown(account.Id)
		if outcome.Success {
			common.ApiSuccess(c, gin.H{"pending": false})
			return
		}
		if outcome.Need != "" {
			common.ApiSuccess(c, gin.H{"pending": true, "verification_type": outcome.Need})
			return
		}
		fields := gin.H{"code": outcome.Code}
		if outcome.Need != "" {
			fields["need"] = outcome.Need
		}
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage(outcome.Message), fields)
		return
	}
	key, refreshedAccount, err := service.RefreshCodexAccountCredential(c.Request.Context(), account.Id)
	if err != nil {
		common.ApiErrorT(c, "Refresh failed")
		return
	}
	service.ClearPoolAccountCooldown(account.Id)
	if refreshedAccount != nil {
		account = refreshedAccount
	}
	if err := syncCodexPoolAccountModels(account); err != nil {
		common.SysError(common.LogText("failed to fetch models for Codex account #%d: %v", account.Id, err))
	}
	email := strings.TrimSpace(key.Email)
	if email == "" {
		email = strings.TrimSpace(account.Email)
	}
	common.ApiSuccess(c, gin.H{"email": email, "expired": key.Expired, "models": account.Models})
}

func GetCodexPoolProxy(c *gin.Context) {
	value := ""
	if err := model.DB.Model(&model.Option{}).Where("key = ?", service.CodexPoolProxyOption).Select("value").Scan(&value).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{"proxy": value})
}

func UpdateCodexPoolProxy(c *gin.Context) {
	var req struct {
		Proxy string `json:"proxy"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	if _, err := service.NormalizeProxyURL(strings.TrimSpace(req.Proxy)); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.UpdateOption(service.CodexPoolProxyOption, strings.TrimSpace(req.Proxy)); err != nil {
		common.ApiError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{"proxy": strings.TrimSpace(req.Proxy)})
}
