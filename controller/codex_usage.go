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
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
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

type codexWhamFetchFunc func(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	accessToken string,
	accountID string,
) (statusCode int, body []byte, err error)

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

// ListCodexAccounts returns display metadata only. JWT claims are labels, never
// proof of identity. Do not serialize the credential or the full channel here.
func ListCodexAccounts(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	page := common.GetPageQuery(c)
	query := model.DB.Model(&model.Channel{}).Where("type = ?", constant.ChannelTypeCodex)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	var rows []model.Channel
	if err := query.Select("id", "type", "name", "test_model", "status", "priority", "group", "models", "key").Order("id DESC").Limit(page.GetPageSize()).Offset(page.GetStartIdx()).Find(&rows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		email, expired := "", ""
		key, err := codex.ParseOAuthKey(row.Key)
		valid := err == nil && strings.TrimSpace(key.AccessToken) != "" && strings.TrimSpace(key.AccountID) != ""
		if err == nil {
			email, expired = strings.TrimSpace(key.Email), key.Expired
			if email == "" {
				email, _ = service.ExtractEmailFromJWT(key.IDToken)
			}
			if email == "" {
				email, _ = service.ExtractEmailFromJWT(key.AccessToken)
			}
		}
		items = append(items, gin.H{"id": row.Id, "type": row.Type, "name": row.Name, "test_model": row.TestModel, "status": row.Status, "priority": row.GetPriority(), "weight": row.GetWeight(), "base_url": row.GetBaseURL(), "proxy": row.GetSetting().Proxy, "pool_group": row.GetSetting().PoolGroup, "group": row.Group, "models": row.Models, "email": email, "expired": expired, "valid": valid, "disabled_reason": func() string { info := row.GetOtherInfo(); reason, _ := info["status_reason"].(string); return reason }()})
	}
	common.ApiSuccess(c, gin.H{"items": items, "total": total})
}

func resolveCodexAccount(c *gin.Context) (*model.Channel, error) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		return nil, fmt.Errorf("invalid account ID")
	}
	ch, err := model.GetChannelById(id, true)
	if err != nil {
		return nil, err
	}
	if ch == nil || ch.Type != constant.ChannelTypeCodex {
		return nil, fmt.Errorf("Codex account not found")
	}
	return ch, nil
}

func parseCodexPoolCredential(raw string) (string, error) {
	key, err := codex.ParseOAuthKey(strings.TrimSpace(raw))
	if err != nil || strings.TrimSpace(key.AccessToken) == "" || strings.TrimSpace(key.AccountID) == "" {
		return "", fmt.Errorf("auth.json must include access_token and account_id")
	}
	key.AccessToken = strings.TrimSpace(key.AccessToken)
	key.AccountID = strings.TrimSpace(key.AccountID)
	if key.Email == "" {
		key.Email, _ = service.ExtractEmailFromJWT(key.IDToken)
	}
	if key.Email == "" {
		key.Email, _ = service.ExtractEmailFromJWT(key.AccessToken)
	}
	encoded, err := common.Marshal(key)
	return string(encoded), err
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

func insertCodexPoolAccount(key *codex.OAuthKey, name string) (*model.Channel, error) {
	encoded, err := common.Marshal(key)
	if err != nil {
		return nil, err
	}
	base := constant.GetChannelBaseURL(constant.ChannelTypeCodex)
	priority := int64(0)
	autoBan := 1
	poolSetting := `{"pool_group":"default"}`
	ch := model.Channel{
		Type:     constant.ChannelTypeCodex,
		Name:     codexPoolAccountName(key, name),
		Key:      string(encoded),
		BaseURL:  &base,
		Models:   "gpt-5*",
		Group:    "default",
		Status:   common.ChannelStatusEnabled,
		Priority: &priority,
		AutoBan:  &autoBan,
		Setting:  &poolSetting,
	}
	if err := ch.Insert(); err != nil {
		return nil, err
	}
	model.InitChannelCache()
	return &ch, nil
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
	encoded, err := parseCodexPoolCredential(req.Credential)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	key, _ := codex.ParseOAuthKey(encoded)
	ch, err := insertCodexPoolAccount(key, req.Name)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"id": ch.Id})
}

func LoginCodexAccount(c *gin.Context) {
	var req struct {
		Email      string `json:"email"`
		Password   string `json:"password"`
		TOTPSecret string `json:"totp_secret"`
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
	}, proxy)
	if err != nil {
		writeCodexLoginError(c, err)
		return
	}
	oauthKey := &codex.OAuthKey{
		IDToken:      key.IDToken,
		AccessToken:  key.AccessToken,
		RefreshToken: key.RefreshToken,
		AccountID:    key.AccountID,
		LastRefresh:  key.LastRefresh,
		Email:        key.Email,
		Type:         key.Type,
		Expired:      key.Expired,
	}
	ch, err := insertCodexPoolAccount(oauthKey, "")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"id": ch.Id, "email": oauthKey.Email, "name": ch.Name})
}

func writeCodexLoginError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrCodexLoginTOTPRequired):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("This account requires a TOTP secret to sign in."), gin.H{"code": "codex_totp_required"})
	case errors.Is(err, service.ErrCodexLoginInvalidCredentials):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Invalid email or password"), gin.H{"code": "codex_invalid_credentials"})
	case errors.Is(err, service.ErrCodexLoginInvalidTOTPSecret):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Enter a valid Base32 TOTP secret"), gin.H{"code": "codex_invalid_totp_secret"})
	case errors.Is(err, service.ErrCodexLoginTOTPRejected):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("The TOTP code was rejected. Check the TOTP secret and try again."), gin.H{"code": "codex_totp_rejected"})
	case errors.Is(err, service.ErrCodexLoginVerificationRequired):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("This account requires additional verification that cannot be completed automatically."), gin.H{"code": "codex_verification_required"})
	case errors.Is(err, service.ErrCodexLoginBusy):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Another Codex login is already in progress. Try again in a moment."), gin.H{"code": "codex_login_busy"})
	case errors.Is(err, service.ErrCodexLoginUnavailable):
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Codex login is unavailable on this server. Install Chromium and Xvfb."), gin.H{"code": "codex_login_unavailable"})
	default:
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Codex login failed. Please try again."), gin.H{"code": "codex_login_failed"})
	}
}
func UpdateCodexAccount(c *gin.Context) {
	ch, err := resolveCodexAccount(c)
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
	if req.Status != nil && (*req.Status == common.ChannelStatusEnabled || *req.Status == common.ChannelStatusManuallyDisabled) {
		ch.Status = *req.Status
		if err := ch.Update(); err != nil {
			common.ApiError(c, err)
			return
		}
	} else if req.Status != nil {
		common.ApiError(c, fmt.Errorf("invalid account status"))
		return
	}
	if req.PoolGroup != nil && strings.TrimSpace(*req.PoolGroup) != "" {
		setting := ch.GetSetting()
		setting.PoolGroup = strings.TrimSpace(*req.PoolGroup)
		ch.SetSetting(setting)
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		ch.Name = strings.TrimSpace(*req.Name)
	}
	if req.Models != nil {
		ch.Models = *req.Models
	}
	if req.Group != nil && strings.TrimSpace(*req.Group) != "" {
		ch.Group = strings.TrimSpace(*req.Group)
	}
	if req.Priority != nil {
		ch.Priority = req.Priority
	}
	if req.Weight != nil {
		ch.Weight = req.Weight
	}
	if req.BaseURL != nil {
		value := strings.TrimSpace(*req.BaseURL)
		ch.BaseURL = &value
	}
	if req.TestModel != nil {
		value := strings.TrimSpace(*req.TestModel)
		ch.TestModel = &value
	}
	if req.Proxy != nil {
		setting := ch.GetSetting()
		setting.Proxy = strings.TrimSpace(*req.Proxy)
		encoded, err := common.Marshal(setting)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		value := string(encoded)
		ch.Setting = &value
	}
	if err := ch.Update(); err != nil {
		common.ApiError(c, err)
		return
	}
	model.InitChannelCache()
	common.ApiSuccess(c, gin.H{"id": ch.Id})
}
func DeleteCodexAccount(c *gin.Context) {
	ch, err := resolveCodexAccount(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err = ch.Delete(); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}
func RefreshCodexAccount(c *gin.Context) {
	ch, err := resolveCodexAccount(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	key, _, err := service.RefreshCodexChannelCredential(c.Request.Context(), ch.Id, service.CodexCredentialRefreshOptions{ResetCaches: true})
	if err != nil {
		common.ApiErrorT(c, "Refresh failed")
		return
	}
	common.ApiSuccess(c, gin.H{"email": key.Email, "expired": key.Expired})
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
