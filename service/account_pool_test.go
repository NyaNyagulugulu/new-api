package service

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"testing"
)

func TestSelectPoolAccount(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	priority := int64(10)
	setting := "{\"pool_group\":\"default\"}"
	base := "https://chatgpt.com/backend-api/codex"
	require.NoError(t, db.Create(&model.Channel{Type: constant.ChannelTypeCodex, Key: "secret", BaseURL: &base, Status: 1, Priority: &priority, Models: "gpt-5*", Setting: &setting}).Error)
	pool := &model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting}
	account, err := SelectPoolAccount(pool, "gpt-5.4")
	require.NoError(t, err)
	require.Equal(t, "secret", account.Key)
	require.Equal(t, dto.ChannelSettings{PoolGroup: "default", HTTPProtocol: dto.HTTPProtocolHTTP1, HTTP2ConnectionShards: 1}, account.GetSetting())
	_, err = SelectPoolAccount(pool, "claude")
	require.Error(t, err)
}

func TestSelectPoolAccountUsesChannelMapping(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	setting := `{"pool_group":"default"}`
	base := "https://chatgpt.com/backend-api/codex"
	mapping := `{"client-model":"gpt-5.4"}`
	priority := int64(1)
	require.NoError(t, db.Create(&model.Channel{Type: constant.ChannelTypeCodex, Key: "secret", BaseURL: &base, Status: 1, Models: "gpt-5*", Setting: &setting, Priority: &priority}).Error)
	account, err := SelectPoolAccount(&model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting, ModelMapping: &mapping}, "client-model")
	require.NoError(t, err)
	require.Equal(t, "secret", account.Key)
	_, err = SelectPoolAccount(&model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting}, "unknown")
	require.ErrorContains(t, err, "enable a matching account")
}

func TestSelectPoolAccountUsesCodexDefaultBaseURL(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	setting := `{}`
	priority := int64(1)
	require.NoError(t, db.Create(&model.Channel{Type: constant.ChannelTypeCodex, Key: "secret", Status: 1, Models: "gpt-5*", Setting: &setting, Priority: &priority}).Error)
	account, err := SelectPoolAccount(&model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting}, "gpt-5.4")
	require.NoError(t, err)
	require.Equal(t, "https://chatgpt.com", account.GetBaseURL())
}

func TestSelectPoolAccountUsesGlobalProxy(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Option{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	setting := `{"proxy":"http://account.invalid:7890"}`
	priority := int64(1)
	require.NoError(t, db.Create(&model.Channel{Type: constant.ChannelTypeCodex, Key: "secret", Status: 1, Models: "gpt-5*", Setting: &setting, Priority: &priority}).Error)
	require.NoError(t, db.Create(&model.Option{Key: "codex_pool_proxy", Value: "http://global.invalid:7890"}).Error)
	account, err := SelectPoolAccount(&model.Channel{Type: constant.ChannelTypeAccountPool, Setting: &setting}, "gpt-5.4")
	require.NoError(t, err)
	require.Equal(t, "http://global.invalid:7890", account.GetSetting().Proxy)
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
