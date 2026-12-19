package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSelectPoolAccount(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.CodexAccount{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	priority := int64(10)
	require.NoError(t, db.Create(&model.CodexAccount{Name: "account", Key: "secret", Models: "gpt-5*", Status: 1, Priority: priority, PoolGroup: "default"}).Error)
	setting := "{\"pool_group\":\"default\"}"
	pool := &model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting}
	account, selectedSetting, err := SelectPoolAccount(pool, "gpt-5.4", nil)
	require.NoError(t, err)
	require.Equal(t, "secret", account.Key)
	require.Equal(t, dto.ChannelSettings{PoolGroup: "default", HTTPProtocol: dto.HTTPProtocolHTTP1, HTTP2ConnectionShards: 1}, selectedSetting)
	_, _, err = SelectPoolAccount(pool, "claude", nil)
	require.Error(t, err)
}

func TestSelectPoolAccountUsesChannelMapping(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.CodexAccount{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	priority := int64(1)
	require.NoError(t, db.Create(&model.CodexAccount{Name: "account", Key: "secret", Models: "gpt-5*", Status: 1, Priority: priority, PoolGroup: "default"}).Error)
	setting := `{"pool_group":"default"}`
	mapping := `{"client-model":"gpt-5.4"}`
	account, _, err := SelectPoolAccount(&model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting, ModelMapping: &mapping}, "client-model", nil)
	require.NoError(t, err)
	require.Equal(t, "secret", account.Key)
	_, _, err = SelectPoolAccount(&model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting}, "unknown", nil)
	require.ErrorContains(t, err, "enable a matching account")
}

func TestSelectPoolAccountUsesCodexDefaultBaseURL(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.CodexAccount{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	priority := int64(1)
	require.NoError(t, db.Create(&model.CodexAccount{Name: "account", Key: "secret", Models: "gpt-5*", Status: 1, Priority: priority, PoolGroup: "default"}).Error)
	setting := `{}`
	account, _, err := SelectPoolAccount(&model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting}, "gpt-5.4", nil)
	require.NoError(t, err)
	require.Equal(t, "https://chatgpt.com", account.GetBaseURL())
}

func TestSelectPoolAccountUsesGlobalProxy(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.CodexAccount{}, &model.Option{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	priority := int64(1)
	require.NoError(t, db.Create(&model.CodexAccount{Name: "account", Key: "secret", Models: "gpt-5*", Status: 1, Priority: priority, Proxy: "http://account.invalid:7890"}).Error)
	require.NoError(t, db.Create(&model.Option{Key: CodexPoolProxyOption, Value: "http://global.invalid:7890"}).Error)
	setting := `{"proxy":"http://pool.invalid:7890"}`
	_, selectedSetting, err := SelectPoolAccount(&model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting}, "gpt-5.4", nil)
	require.NoError(t, err)
	require.Equal(t, "http://global.invalid:7890", selectedSetting.Proxy)
}

func TestSelectPoolAccountSkipsTriedAccounts(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.CodexAccount{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })

	accounts := []model.CodexAccount{
		{Name: "first", Key: "secret-1", Models: "gpt-5*", Status: 1, Priority: 10},
		{Name: "second", Key: "secret-2", Models: "gpt-5*", Status: 1, Priority: 10},
		{Name: "fallback", Key: "secret-3", Models: "gpt-5*", Status: 1, Priority: 5},
	}
	require.NoError(t, db.Create(&accounts).Error)
	setting := `{"pool_group":"default"}`
	pool := &model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting}

	account, _, err := SelectPoolAccount(pool, "gpt-5.4", []int{accounts[0].Id})
	require.NoError(t, err)
	require.Equal(t, accounts[1].Id, account.Id)

	account, _, err = SelectPoolAccount(pool, "gpt-5.4", []int{accounts[0].Id, accounts[1].Id})
	require.NoError(t, err)
	require.Equal(t, accounts[2].Id, account.Id)

	_, _, err = SelectPoolAccount(pool, "gpt-5.4", []int{accounts[0].Id, accounts[1].Id, accounts[2].Id})
	require.ErrorContains(t, err, "have been tried")
}

func TestSelectPoolAccountTreatsEmptyModelsAsUnrestricted(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.CodexAccount{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })

	account := model.CodexAccount{Name: "discovered-later", Key: "secret", Models: "", Status: 1, Priority: 1}
	require.NoError(t, db.Create(&account).Error)
	setting := `{"pool_group":"default"}`
	pool := &model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting}

	selected, _, err := SelectPoolAccount(pool, "gpt-6.3-astra", nil)
	require.NoError(t, err)
	require.Equal(t, account.Id, selected.Id)
}

func TestSelectPoolAccountSkipsCoolingAccounts(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.CodexAccount{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })

	accounts := []model.CodexAccount{
		{Name: "limited", Key: "secret-1", Models: "gpt-6.3-astra", Status: 1, Priority: 10},
		{Name: "healthy", Key: "secret-2", Models: "gpt-6.3-astra", Status: 1, Priority: 5},
	}
	require.NoError(t, db.Create(&accounts).Error)
	t.Cleanup(func() {
		for i := range accounts {
			ClearPoolAccountCooldown(accounts[i].Id)
		}
	})
	MarkPoolAccountCooldown(accounts[0].Id, time.Hour)
	setting := `{"pool_group":"default"}`
	pool := &model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting}

	selected, _, err := SelectPoolAccount(pool, "gpt-6.3-astra", nil)
	require.NoError(t, err)
	require.Equal(t, accounts[1].Id, selected.Id)

	MarkPoolAccountCooldown(accounts[1].Id, time.Hour)
	_, _, err = SelectPoolAccount(pool, "gpt-6.3-astra", nil)
	require.ErrorContains(t, err, "have been tried")
}

func TestSelectPoolAccountSkipsAccountsRequiringAuthAction(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.CodexAccount{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })

	accounts := []model.CodexAccount{
		{Name: "banned", Key: "secret-1", Models: "gpt-6.3-astra", Status: 1, Priority: 10, AuthStatus: model.CodexAuthStatusBanned},
		{Name: "verify", Key: "secret-2", Models: "gpt-6.3-astra", Status: 1, Priority: 10, AuthStatus: model.CodexAuthStatusEmailVerificationNeeded},
		{Name: "healthy", Key: "secret-3", Models: "gpt-6.3-astra", Status: 1, Priority: 5, AuthStatus: model.CodexAuthStatusActive},
	}
	require.NoError(t, db.Create(&accounts).Error)
	setting := `{"pool_group":"default"}`
	pool := &model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting}

	selected, _, err := SelectPoolAccount(pool, "gpt-6.3-astra", nil)
	require.NoError(t, err)
	require.Equal(t, accounts[2].Id, selected.Id)

	MarkPoolAccountCooldown(accounts[2].Id, time.Hour)
	t.Cleanup(func() { ClearPoolAccountCooldown(accounts[2].Id) })
	_, _, err = SelectPoolAccount(pool, "gpt-6.3-astra", nil)
	require.ErrorContains(t, err, "have been tried")
}

func TestCodexProxyForChannelFallsBackToPoolProxy(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	require.NoError(t, db.Create(&model.Option{Key: CodexPoolProxyOption, Value: "http://global.invalid:7890"}).Error)

	accountProxy := `{"proxy":"http://account.invalid:7890"}`
	require.Equal(t, "http://account.invalid:7890", CodexProxyForChannel(&model.Channel{Setting: &accountProxy}))
	require.Equal(t, "http://global.invalid:7890", CodexProxyForChannel(&model.Channel{}))
	require.Empty(t, CodexProxyForChannel(nil))
}

func TestCodexProxyForAccountFallsBackToPoolProxy(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	require.NoError(t, db.Create(&model.Option{Key: CodexPoolProxyOption, Value: "http://global.invalid:7890"}).Error)

	require.Equal(t, "http://account.invalid:7890", CodexProxyForAccount(&model.CodexAccount{Proxy: "http://account.invalid:7890"}))
	require.Equal(t, "http://global.invalid:7890", CodexProxyForAccount(&model.CodexAccount{}))
	require.Equal(t, "http://global.invalid:7890", CodexProxyForAccount(nil))
}
