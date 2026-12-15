package service

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

func SelectPoolAccount(channel *model.Channel, modelName string) (*model.Channel, error) {
	group := channel.GetSetting().PoolGroup
	if group == "" {
		return nil, errors.New("account pool group is required")
	}
	var accounts []model.Channel
	if err := model.DB.Select("id,key,base_url,priority,weight,status,models,setting").Where("type = ? AND status = ?", constant.ChannelTypeCodex, 1).Find(&accounts).Error; err != nil {
		return nil, err
	}
	matched := accounts[:0]
	for _, account := range accounts {
		if account.GetSetting().PoolGroup != group {
			continue
		}
		for _, pattern := range account.GetModels() {
			if poolModelMatches(pattern, modelName) {
				matched = append(matched, account)
				break
			}
		}
	}
	if len(matched) == 0 {
		return nil, fmt.Errorf("no available Codex account for model %s", modelName)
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
	key.SetSetting(setting)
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
