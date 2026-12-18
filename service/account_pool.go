package service

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

const CodexPoolProxyOption = "codex_pool_proxy"

func codexPoolProxyOption() string {
	if model.DB == nil {
		return ""
	}
	var proxy string
	if err := model.DB.Model(&model.Option{}).Where("key = ?", CodexPoolProxyOption).Select("value").Scan(&proxy).Error; err != nil {
		return ""
	}
	return strings.TrimSpace(proxy)
}

// CodexProxyForChannel resolves the proxy used by Codex account operations:
// the account's own proxy when configured, otherwise the pool-wide default.
func CodexProxyForChannel(channel *model.Channel) string {
	if channel == nil {
		return ""
	}
	if proxy := strings.TrimSpace(channel.GetSetting().Proxy); proxy != "" {
		return proxy
	}
	return codexPoolProxyOption()
}

func CodexProxyForAccount(account *model.CodexAccount) string {
	if account != nil {
		if proxy := strings.TrimSpace(account.Proxy); proxy != "" {
			return proxy
		}
	}
	return codexPoolProxyOption()
}

func SelectPoolAccount(channel *model.Channel, modelName string) (*model.CodexAccount, dto.ChannelSettings, error) {
	mapped := modelName
	if channel.ModelMapping != nil && *channel.ModelMapping != "" {
		var mapping map[string]string
		if common.Unmarshal([]byte(*channel.ModelMapping), &mapping) == nil {
			if target := strings.TrimSpace(mapping[modelName]); target != "" {
				mapped = target
			}
		}
	}
	var accounts []model.CodexAccount
	if err := model.DB.Where("status = ?", common.ChannelStatusEnabled).Find(&accounts).Error; err != nil {
		return nil, dto.ChannelSettings{}, err
	}
	matched := accounts[:0]
	for i := range accounts {
		for _, pattern := range accounts[i].GetModels() {
			if poolModelMatches(pattern, mapped) {
				matched = append(matched, accounts[i])
				break
			}
		}
	}
	if len(matched) == 0 {
		return nil, dto.ChannelSettings{}, fmt.Errorf("no enabled Codex account supports model %s (mapped to %s); enable a matching account in Account Pool", modelName, mapped)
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
	setting := channel.GetSetting()
	setting.HTTPProtocol = dto.HTTPProtocolHTTP1
	setting.HTTP2ConnectionShards = 1
	setting.Proxy = codexPoolProxyOption()
	return &selected, setting, nil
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
	var accounts []model.CodexAccount
	if err := model.DB.Where("status = ?", common.ChannelStatusEnabled).Order("priority DESC, id ASC").Find(&accounts).Error; err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, fmt.Errorf("no enabled Codex account is available for model discovery")
	}
	var lastErr error
	for i := range accounts {
		models, err := FetchCodexAccountModels(&accounts[i])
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
