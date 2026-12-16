package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelSelectAutoGroupsTest(t *testing.T) *gorm.DB {
	t.Helper()

	originalDB := model.DB
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	originalRetryTimes := common.RetryTimes
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalGroupRatios := ratio_setting.GroupRatio2JSONString()
	originalMaxTokenAutoGroups := setting.GetMaxTokenAutoGroups()

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	model.DB = db
	common.MemoryCacheEnabled = true
	common.RetryTimes = 0

	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":2}`))
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("2"))

	t.Cleanup(func() {
		model.DB = originalDB
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		common.RetryTimes = originalRetryTimes
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatios))
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMaxTokenAutoGroups)))

		if originalMemoryCacheEnabled && originalDB != nil &&
			originalDB.Migrator().HasTable(&model.Channel{}) && originalDB.Migrator().HasTable(&model.Ability{}) {
			model.InitChannelCache()
		}
		sqlDB, err := db.DB()
		if err == nil {
			require.NoError(t, sqlDB.Close())
		}
	})

	return db
}

func createChannelSelectAutoGroupsChannel(t *testing.T, db *gorm.DB, id int, group, modelName string) {
	t.Helper()
	priority := int64(0)
	weight := uint(100)
	require.NoError(t, db.Create(&model.Channel{
		Id:       id,
		Type:     constant.ChannelTypeOpenAI,
		Key:      fmt.Sprintf("key-%d", id),
		Status:   common.ChannelStatusEnabled,
		Name:     fmt.Sprintf("channel-%d", id),
		Weight:   &weight,
		Models:   modelName,
		Group:    group,
		Priority: &priority,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     group,
		Model:     modelName,
		ChannelId: id,
		Enabled:   true,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

func TestCacheGetRandomSatisfiedChannelUsesTokenAutoGroupsWhenGlobalAutoIsEmpty(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "auto-groups-runtime-model"
	createChannelSelectAutoGroupsChannel(t, db, 2101, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2102, "default", modelName)
	model.InitChannelCache()

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	common.SetContextKey(ctx, constant.ContextKeyTokenCrossGroupRetry, true)

	retry := 0
	param := &RetryParam{
		Ctx:         ctx,
		TokenGroup:  "auto",
		ModelName:   modelName,
		RequestPath: "/v1/chat/completions",
		Retry:       &retry,
	}

	first, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, 2101, first.Id)
	assert.Equal(t, "vip", selectedGroup)
	assert.Equal(t, "vip", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
	assert.Empty(t, setting.GetAutoGroups(), "the selection must not depend on the global Auto list")

	param.IncreaseRetry()
	second, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, second)
	assert.Equal(t, 2102, second.Id)
	assert.Equal(t, "default", selectedGroup)
	assert.Equal(t, "default", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
}

func TestCodexAccountsAreRoutedOnlyThroughAccountPool(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "gpt-6.3-astra"
	codexPriority := int64(100)
	poolPriority := int64(1)
	codex := &model.Channel{
		Id:       2301,
		Type:     constant.ChannelTypeCodex,
		Key:      "codex-key",
		Status:   common.ChannelStatusEnabled,
		Name:     "codex-account",
		Models:   modelName,
		Group:    "default",
		Priority: &codexPriority,
	}
	pool := &model.Channel{
		Id:       2302,
		Type:     constant.ChannelTypeAccountPool,
		Status:   common.ChannelStatusEnabled,
		Name:     "codex-pool",
		Models:   modelName,
		Group:    "default",
		Priority: &poolPriority,
	}
	require.NoError(t, db.Create(codex).Error)
	require.NoError(t, db.Create(pool).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: modelName, ChannelId: codex.Id, Enabled: true, Priority: &codexPriority}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: modelName, ChannelId: pool.Id, Enabled: true, Priority: &poolPriority}).Error)
	model.InitChannelCache()

	selected, err := model.GetRandomSatisfiedChannel("default", modelName, 0, nil)
	require.NoError(t, err)
	require.NotNil(t, selected)
	assert.Equal(t, pool.Id, selected.Id)

	affinity := operation_setting.GetChannelAffinitySetting()
	previousAffinity := *affinity
	t.Cleanup(func() { *affinity = previousAffinity })
	snapshot, err := model.BuildRequestPolicy(map[string]string{
		"channel_affinity_setting.enabled":      "true",
		"channel_affinity_setting.session_mode": "strict",
		"channel_affinity_setting.rules":        `[{"name":"codex-pool-test","model_regex":[".*"],"key_sources":[{"type":"request_header","key":"X-Session"}],"session_mode":"inherit"}]`,
	})
	require.NoError(t, err)
	*affinity = snapshot.Affinity

	newContext := func() *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Request.Header.Set("X-Session", t.Name())
		return c
	}
	seed := newContext()
	_, found := GetPreferredChannelByAffinity(seed, modelName, "default")
	require.False(t, found)
	RecordChannelAffinity(seed, codex.Id)

	c := newContext()
	selected, _, selectErr := SelectChannelForRequest(c, modelName, &RetryParam{
		Ctx:        c,
		TokenGroup: "default",
		ModelName:  modelName,
		Retry:      common.GetPointer(0),
	})
	require.Nil(t, selectErr)
	require.NotNil(t, selected)
	assert.Equal(t, pool.Id, selected.Id)

	verify := newContext()
	_, found = GetPreferredChannelByAffinity(verify, modelName, "default")
	assert.False(t, found, "stale Codex affinity must be cleared")

	pinned := newContext()
	GetChannelConstraints(pinned).AddPin(dto.ChannelPin{
		ChannelId: codex.Id,
		Source:    dto.PinSourceToken,
		Rank:      dto.PinRankToken,
		RetryMode: dto.PinRetrySingleAttempt,
	})
	selected, _, selectErr = SelectChannelForRequest(pinned, modelName, &RetryParam{
		Ctx:        pinned,
		TokenGroup: "default",
		ModelName:  modelName,
		Retry:      common.GetPointer(0),
	})
	require.NotNil(t, selectErr)
	assert.Nil(t, selected)
	assert.Equal(t, http.StatusBadRequest, selectErr.StatusCode)
}

func TestSelectInternalSearchChannelDoesNotRequireModelAbility(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	priority := int64(10)
	weight := uint(100)
	require.NoError(t, db.Create(&model.Channel{
		Id:       2201,
		Type:     constant.ChannelTypeDeepSeek,
		Key:      "search-key",
		Status:   common.ChannelStatusEnabled,
		Name:     "deepseek-search-capable",
		Weight:   &weight,
		Models:   "deepseek-v4.1-flash",
		Group:    "default",
		Priority: &priority,
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id:       2202,
		Type:     constant.ChannelTypeOpenAI,
		Key:      "chat-key",
		Status:   common.ChannelStatusEnabled,
		Name:     "chat-only",
		Weight:   &weight,
		Models:   "gpt-4o",
		Group:    "default",
		Priority: &priority,
	}).Error)

	channel, selectedGroup, err := SelectInternalSearchChannel(
		[]string{"default"},
		[]int{constant.ChannelTypeDeepSeek},
	)
	require.NoError(t, err)
	require.NotNil(t, channel)
	assert.Equal(t, 2201, channel.Id)
	assert.Equal(t, "default", selectedGroup)
	assert.NotContains(t, channel.GetModels(), constant.DeepSeekSearchModel)
}
