package service

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

func SelectPoolAccount(channel *model.Channel, modelName string) (*model.Channel, error) {
	mapped := modelName
	if channel.ModelMapping != nil && *channel.ModelMapping != "" {
		var mapping map[string]string
		if json.Unmarshal([]byte(*channel.ModelMapping), &mapping) == nil {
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
	accountProxy := key.GetSetting().Proxy
	setting := channel.GetSetting()
	setting.Proxy = accountProxy
	if setting.Proxy == "" {
		setting.Proxy = channel.GetSetting().Proxy
	}
	if setting.Proxy == "" {
		_ = model.DB.Model(&model.Option{}).Where("key = ?", "codex_pool_proxy").Select("value").Scan(&setting.Proxy).Error
	}
	key.SetSetting(setting)
	if strings.TrimSpace(key.GetBaseURL()) == "" {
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
