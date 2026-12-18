package service

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

const CodexPoolProxyOption = "codex_pool_proxy"

// CodexProxyForChannel resolves the proxy used by Codex account operations:
// the account's own proxy when configured, otherwise the pool-wide default.
func CodexProxyForChannel(channel *model.Channel) string {
	if channel == nil {
		return ""
	}
	if proxy := strings.TrimSpace(channel.GetSetting().Proxy); proxy != "" {
		return proxy
	}
	if model.DB == nil {
		return ""
	}
	var proxy string
	if err := model.DB.Model(&model.Option{}).Where("key = ?", CodexPoolProxyOption).Select("value").Scan(&proxy).Error; err != nil {
		return ""
	}
	return strings.TrimSpace(proxy)
}

func SelectPoolAccount(channel *model.Channel, modelName string) (*model.Channel, error) {
	mapped := modelName
	if channel.ModelMapping != nil && *channel.ModelMapping != "" {
		var mapping map[string]string
		if common.Unmarshal([]byte(*channel.ModelMapping), &mapping) == nil {
			if target := strings.TrimSpace(mapping[modelName]); target != "" {
				mapped = target
			}
		}
	}
	var accounts []model.Channel
	if err := model.DB.Select("id,key,base_url,priority,weight,status,models,setting").Where("type = ? AND status = ?", constant.ChannelTypeCodex, 1).Find(&accounts).Error; err != nil {
		return nil, err
	}
	matched := accounts[:0]
	for _, account := range accounts {
		for _, pattern := range account.GetModels() {
			if poolModelMatches(pattern, mapped) {
				matched = append(matched, account)
				break
			}
		}
	}
	if len(matched) == 0 {
		return nil, fmt.Errorf("no enabled Codex account supports model %s (mapped to %s); enable a matching account in Account Pool", modelName, mapped)
	}
	highest := matched[0].GetPriority()
	for _, account := range matched[1:] {
		if account.GetPriority() > highest {
			highest = account.GetPriority()
		}
	}
	candidates := matched[:0]
	for _, account := range matched {
		if account.GetPriority() == highest {
			candidates = append(candidates, account)
		}
	}
	selected := candidates[rand.IntN(len(candidates))]
	key, err := model.GetChannelById(selected.Id, true)
	if err != nil {
		return nil, err
	}
	setting := channel.GetSetting()
	setting.HTTPProtocol = dto.HTTPProtocolHTTP1
	setting.HTTP2ConnectionShards = 1
	_ = model.DB.Model(&model.Option{}).Where("key = ?", CodexPoolProxyOption).Select("value").Scan(&setting.Proxy).Error
	key.SetSetting(setting)
	if key.BaseURL == nil || strings.TrimSpace(*key.BaseURL) == "" {
		baseURL := constant.GetChannelBaseURL(constant.ChannelTypeCodex)
		key.BaseURL = &baseURL
	}
	return key, nil
}

func poolModelMatches(pattern, name string) bool {
	if pattern == name {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(name, strings.TrimSuffix(pattern, "*"))
	}
	return false
}

func FetchCodexPoolModels(ctx context.Context) ([]string, error) {
	var accounts []model.Channel
	if err := model.DB.Select("id,type,name,key,base_url,status,setting").Where("type = ? AND status = ?", constant.ChannelTypeCodex, common.ChannelStatusEnabled).Order("priority DESC, id ASC").Find(&accounts).Error; err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, fmt.Errorf("no enabled Codex account is available for model discovery")
	}
	var lastErr error
	for _, account := range accounts {
		if account.BaseURL == nil || strings.TrimSpace(*account.BaseURL) == "" {
			base := constant.GetChannelBaseURL(constant.ChannelTypeCodex)
			account.BaseURL = &base
		}
		setting := account.GetSetting()
		if setting.Proxy == "" {
			setting.Proxy = CodexProxyForChannel(&account)
		}
		account.SetSetting(setting)
		models, err := FetchCodexChannelModels(&account)
		if err == nil && len(models) > 0 {
			return models, nil
		}
		if err != nil {
			lastErr = err
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("Codex upstream returned no models")
}
