package service

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

const CodexPoolProxyOption = "codex_pool_proxy"
const ginKeyPoolAccountTried = "pool_account_tried"

const (
	defaultPoolAccountCooldown = time.Minute
	maxPoolAccountCooldown     = 24 * time.Hour
)

var (
	poolAccountCooldownMu sync.RWMutex
	poolAccountCooldown   = map[int]time.Time{}
)

// MarkPoolAccountCooldown keeps a rate-limited credential out of selection
// until its reset hint expires. A missing hint uses a short default cooldown.
func MarkPoolAccountCooldown(accountID int, retryAfter time.Duration) {
	if accountID <= 0 {
		return
	}
	if retryAfter <= 0 {
		retryAfter = defaultPoolAccountCooldown
	}
	retryAfter = min(retryAfter, maxPoolAccountCooldown)
	until := time.Now().Add(retryAfter)

	poolAccountCooldownMu.Lock()
	if current, ok := poolAccountCooldown[accountID]; !ok || until.After(current) {
		poolAccountCooldown[accountID] = until
	}
	poolAccountCooldownMu.Unlock()
}

func ClearPoolAccountCooldown(accountID int) {
	if accountID <= 0 {
		return
	}
	poolAccountCooldownMu.Lock()
	delete(poolAccountCooldown, accountID)
	poolAccountCooldownMu.Unlock()
}

func poolAccountCoolingDown(accountID int, now time.Time) bool {
	poolAccountCooldownMu.RLock()
	until, ok := poolAccountCooldown[accountID]
	poolAccountCooldownMu.RUnlock()
	return ok && until.After(now)
}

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

func SelectPoolAccount(channel *model.Channel, modelName string, excludedAccountIDs []int) (*model.CodexAccount, dto.ChannelSettings, error) {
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
	now := time.Now()
	matched := accounts[:0]
	hasModelMatch := false
	for i := range accounts {
		patterns := accounts[i].GetModels()
		modelMatched := len(patterns) == 0
		if !modelMatched {
			for _, pattern := range patterns {
				if poolModelMatches(pattern, mapped) {
					modelMatched = true
					break
				}
			}
		}
		if !modelMatched {
			continue
		}
		hasModelMatch = true
		if !accounts[i].AuthUsable() {
			continue
		}
		if slices.Contains(excludedAccountIDs, accounts[i].Id) || poolAccountCoolingDown(accounts[i].Id, now) {
			continue
		}
		matched = append(matched, accounts[i])
	}
	if len(matched) == 0 {
		if hasModelMatch {
			return nil, dto.ChannelSettings{}, fmt.Errorf("all enabled Codex accounts supporting model %s have been tried", modelName)
		}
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

// SelectPoolAccountForRequest selects an account that has not failed in this
// request yet, then records it so the next retry can move to another account.
func SelectPoolAccountForRequest(c *gin.Context, channel *model.Channel, modelName string) (*model.CodexAccount, dto.ChannelSettings, error) {
	account, setting, err := SelectPoolAccount(channel, modelName, poolAccountTriedIDs(c))
	if err != nil {
		return nil, setting, err
	}
	markPoolAccountTried(c, account.Id)
	return account, setting, nil
}

func poolAccountTriedIDs(c *gin.Context) []int {
	if c == nil {
		return nil
	}
	value, ok := c.Get(ginKeyPoolAccountTried)
	if !ok {
		return nil
	}
	ids, _ := value.([]int)
	return ids
}

func markPoolAccountTried(c *gin.Context, accountID int) {
	if c == nil || accountID <= 0 {
		return
	}
	ids := poolAccountTriedIDs(c)
	if slices.Contains(ids, accountID) {
		return
	}
	c.Set(ginKeyPoolAccountTried, append(ids, accountID))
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
