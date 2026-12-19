package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListModelsSupportsOpenAIAndGeminiAuthentication(t *testing.T) {
	setupRelayRouterTestDB(t)

	user := model.User{
		Username: "models-user",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    100,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		UserId:         user.Id,
		Key:            "modelstestkey",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}).Error)

	engine := gin.New()
	SetRelayRouter(engine)

	tests := []struct {
		name           string
		path           string
		headerName     string
		expectedObject string
		expectedField  string
	}{
		{
			name:           "OpenAI bearer token",
			path:           "/v1/models",
			headerName:     "Authorization",
			expectedObject: "list",
			expectedField:  "data",
		},
		{
			name:          "Gemini API key header",
			path:          "/v1/models",
			headerName:    "x-goog-api-key",
			expectedField: "models",
		},
		{
			name:          "Gemini API key query",
			path:          "/v1/models?key=modelstestkey",
			expectedField: "models",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			if test.headerName != "" {
				value := "modelstestkey"
				if test.headerName == "Authorization" {
					value = "Bearer " + value
				}
				request.Header.Set(test.headerName, value)
			}

			engine.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusOK, recorder.Code)
			var payload map[string]any
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			assert.Contains(t, payload, test.expectedField)
			assert.NotContains(t, payload, "error")
			if test.expectedObject != "" {
				assert.Equal(t, test.expectedObject, payload["object"])
			}
		})
	}
}

func TestCodexModelCatalogListsAccessibleModels(t *testing.T) {
	setupRelayRouterTestDB(t)

	originalSelfUseMode := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = originalSelfUseMode
	})

	user := model.User{
		Username: "codex-models-user",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    100,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		UserId:         user.Id,
		Key:            "codexmodelstestkey",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}).Error)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:            1,
		Type:          constant.ChannelTypeAccountPool,
		Status:        common.ChannelStatusEnabled,
		Name:          "codex-pool",
		Models:        "gpt-4.1,gpt-5.6-sol,gpt-6.3-astra,text-embedding-3-small,gpt-image-1",
		OtherSettings: `{"allow_service_tier":true}`,
	}).Error)
	require.NoError(t, model.DB.Create(&[]model.Ability{
		{Group: "default", Model: "gpt-4.1", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "gpt-5.6-sol", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "gpt-6.3-astra", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "text-embedding-3-small", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "gpt-image-1", ChannelId: 1, Enabled: true},
	}).Error)

	engine := gin.New()
	SetRelayRouter(engine)

	unauthorized := httptest.NewRecorder()
	engine.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/codex/models?client_version=0.167.0", nil))
	require.Equal(t, http.StatusUnauthorized, unauthorized.Code)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/codex/models?client_version=0.167.0", nil)
	request.Header.Set("Authorization", "Bearer codexmodelstestkey")
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Less(t, recorder.Body.Len(), 1024*1024)
	assert.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))

	var payload struct {
		Models []struct {
			Slug                     string `json:"slug"`
			DisplayName              string `json:"display_name"`
			BaseInstructions         string `json:"base_instructions"`
			ShellType                string `json:"shell_type"`
			Visibility               string `json:"visibility"`
			SupportedInAPI           bool   `json:"supported_in_api"`
			DefaultReasoningLevel    string `json:"default_reasoning_level"`
			SupportedReasoningLevels []struct {
				Effort string `json:"effort"`
			} `json:"supported_reasoning_levels"`
			AdditionalSpeedTiers []string `json:"additional_speed_tiers"`
			ServiceTiers         []struct {
				ID          string `json:"id"`
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"service_tiers"`
			TruncationPolicy struct {
				Mode  string `json:"mode"`
				Limit int    `json:"limit"`
			} `json:"truncation_policy"`
		} `json:"models"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.Len(t, payload.Models, 3)

	modelsBySlug := make(map[string]int, len(payload.Models))
	for i, catalogModel := range payload.Models {
		modelsBySlug[catalogModel.Slug] = i
		assert.Equal(t, catalogModel.Slug, catalogModel.DisplayName)
		assert.NotEmpty(t, catalogModel.BaseInstructions)
		assert.Equal(t, "shell_command", catalogModel.ShellType)
		assert.Equal(t, "list", catalogModel.Visibility)
		assert.True(t, catalogModel.SupportedInAPI)
		assert.Equal(t, "tokens", catalogModel.TruncationPolicy.Mode)
		assert.Equal(t, 10000, catalogModel.TruncationPolicy.Limit)
	}

	gpt41 := payload.Models[modelsBySlug["gpt-4.1"]]
	assert.Empty(t, gpt41.SupportedReasoningLevels)
	assert.Empty(t, gpt41.DefaultReasoningLevel)
	assert.Empty(t, gpt41.AdditionalSpeedTiers)
	assert.Empty(t, gpt41.ServiceTiers)

	gpt56 := payload.Models[modelsBySlug["gpt-5.6-sol"]]
	assert.Equal(t, "medium", gpt56.DefaultReasoningLevel)
	require.Len(t, gpt56.SupportedReasoningLevels, 6)
	assert.Equal(t, []string{"low", "medium", "high", "xhigh", "max", "ultra"}, []string{
		gpt56.SupportedReasoningLevels[0].Effort,
		gpt56.SupportedReasoningLevels[1].Effort,
		gpt56.SupportedReasoningLevels[2].Effort,
		gpt56.SupportedReasoningLevels[3].Effort,
		gpt56.SupportedReasoningLevels[4].Effort,
		gpt56.SupportedReasoningLevels[5].Effort,
	})
	assert.Equal(t, []string{"fast"}, gpt56.AdditionalSpeedTiers)
	require.Len(t, gpt56.ServiceTiers, 1)
	assert.Equal(t, "priority", gpt56.ServiceTiers[0].ID)

	gpt63 := payload.Models[modelsBySlug["gpt-6.3-astra"]]
	assert.Equal(t, "medium", gpt63.DefaultReasoningLevel)
	require.Len(t, gpt63.SupportedReasoningLevels, 7)
	assert.Equal(t, []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}, []string{
		gpt63.SupportedReasoningLevels[0].Effort,
		gpt63.SupportedReasoningLevels[1].Effort,
		gpt63.SupportedReasoningLevels[2].Effort,
		gpt63.SupportedReasoningLevels[3].Effort,
		gpt63.SupportedReasoningLevels[4].Effort,
		gpt63.SupportedReasoningLevels[5].Effort,
		gpt63.SupportedReasoningLevels[6].Effort,
	})
	assert.Equal(t, []string{"fast"}, gpt63.AdditionalSpeedTiers)
	require.Len(t, gpt63.ServiceTiers, 1)
	assert.Equal(t, "priority", gpt63.ServiceTiers[0].ID)
	assert.Equal(t, "Fast", gpt63.ServiceTiers[0].Name)
	assert.Equal(t, "Faster inference", gpt63.ServiceTiers[0].Description)
}

func TestCodexModelCatalogFastDependsOnServingChannel(t *testing.T) {
	originalSelfUseMode := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = originalSelfUseMode
	})

	tests := []struct {
		name        string
		channelType int
		settings    string
		setting     string
		wantFast    bool
	}{
		{
			name:        "codex pool with service tier passthrough",
			channelType: constant.ChannelTypeAccountPool,
			settings:    `{"allow_service_tier":true}`,
			wantFast:    true,
		},
		{
			name:        "codex channel with body passthrough",
			channelType: constant.ChannelTypeCodex,
			setting:     `{"pass_through_body_enabled":true}`,
			wantFast:    true,
		},
		{
			name:        "codex pool without passthrough",
			channelType: constant.ChannelTypeAccountPool,
			wantFast:    false,
		},
		{
			name:        "non-codex channel does not advertise fast",
			channelType: constant.ChannelTypeOpenAI,
			settings:    `{"allow_service_tier":true}`,
			wantFast:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupRelayRouterTestDB(t)

			user := model.User{
				Username: "codex-fast-user",
				Status:   common.UserStatusEnabled,
				Group:    "default",
				Quota:    100,
			}
			require.NoError(t, model.DB.Create(&user).Error)
			require.NoError(t, model.DB.Create(&model.Token{
				UserId:         user.Id,
				Key:            "codexfasttestkey",
				Status:         common.TokenStatusEnabled,
				ExpiredTime:    -1,
				UnlimitedQuota: true,
			}).Error)

			channel := model.Channel{
				Id:            1,
				Type:          tt.channelType,
				Status:        common.ChannelStatusEnabled,
				Name:          "codex-fast-test",
				Models:        "gpt-6.3-astra",
				OtherSettings: tt.settings,
			}
			if tt.setting != "" {
				channel.Setting = &tt.setting
			}
			require.NoError(t, model.DB.Create(&channel).Error)
			require.NoError(t, model.DB.Create(&model.Ability{
				Group: "default", Model: "gpt-6.3-astra", ChannelId: 1, Enabled: true,
			}).Error)

			engine := gin.New()
			SetRelayRouter(engine)
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/codex/models?client_version=0.179.0", nil)
			request.Header.Set("Authorization", "Bearer codexfasttestkey")
			engine.ServeHTTP(recorder, request)
			require.Equal(t, http.StatusOK, recorder.Code)

			var payload struct {
				Models []struct {
					Slug                 string   `json:"slug"`
					AdditionalSpeedTiers []string `json:"additional_speed_tiers"`
					ServiceTiers         []struct {
						ID string `json:"id"`
					} `json:"service_tiers"`
				} `json:"models"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			require.Len(t, payload.Models, 1)
			assert.Equal(t, "gpt-6.3-astra", payload.Models[0].Slug)
			if tt.wantFast {
				assert.Equal(t, []string{"fast"}, payload.Models[0].AdditionalSpeedTiers)
				require.Len(t, payload.Models[0].ServiceTiers, 1)
				assert.Equal(t, "priority", payload.Models[0].ServiceTiers[0].ID)
			} else {
				assert.Empty(t, payload.Models[0].AdditionalSpeedTiers)
				assert.Empty(t, payload.Models[0].ServiceTiers)
			}
		})
	}
}

func TestGeminiRelayHandsLongRunningPredictionToPluginRoute(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	user := model.User{Username: "veo-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{UserId: user.Id, Key: "veotestkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)

	engine := gin.New()
	SetRelayRouter(engine)
	source, err := plugins.Source("google")
	require.NoError(t, err)
	registry := jsplugin.NewRegistry()
	_, err = registry.RegisterFactory(source, jsplugin.Options{Key: "google"})
	require.NoError(t, err)
	// The plugin route authenticates as in production, then names itself.
	handlers := func(generation *jsplugin.RoutingGeneration, group jsplugin.RouteGroup) []gin.HandlerFunc {
		production := productionPluginRouteHandlers(generation, group)
		return []gin.HandlerFunc{production[0], production[1], production[2], func(c *gin.Context) {
			c.String(http.StatusOK, "plugin %s for user %d", group.Bindings[0].Plugin.Meta.Key, c.GetInt("id"))
		}}
	}
	require.NoError(t, registry.SetGenerationPreparer(newPluginGenerationBuilder(engine.Routes(), nil, handlers).prepare))
	require.Empty(t, registry.RoutingErrors())
	previousRegistry := defaultPluginDispatcher.registry
	defaultPluginDispatcher.registry = registry
	t.Cleanup(func() { defaultPluginDispatcher.registry = previousRegistry })
	engine.NoRoute(defaultPluginDispatcher.dispatch)

	for _, testCase := range []struct {
		method   string
		path     string
		toPlugin bool
	}{
		{method: http.MethodPost, path: "/v1beta/models/veo-3.1-generate-preview:predictLongRunning", toPlugin: true},
		{method: http.MethodGet, path: "/v1beta/models/veo-3.1-generate-preview/operations/task_sample", toPlugin: true},
		{method: http.MethodPost, path: "/v1beta/models/gemini-2.5-flash:generateContent"},
	} {
		t.Run(testCase.path, func(t *testing.T) {
			request := httptest.NewRequest(testCase.method, testCase.path, strings.NewReader(`{}`))
			request.Header.Set("x-goog-api-key", "veotestkey")
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)

			if testCase.toPlugin {
				assert.Equal(t, fmt.Sprintf("plugin google for user %d", user.Id), recorder.Body.String())
				return
			}
			// The relay looks for a Gemini channel serving the model; there is none.
			assert.Equal(t, http.StatusNotFound, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"code":"model_not_found"`)
		})
	}
}

func setupRelayRouterTestDB(t *testing.T) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	originalIsMasterNode := common.IsMasterNode
	originalRedisEnabled := common.RedisEnabled
	originalSQLitePath := common.SQLitePath
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalSQLDSN, hadSQLDSN := os.LookupEnv("SQL_DSN")

	common.IsMasterNode = false
	common.RedisEnabled = false
	common.SQLitePath = fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, os.Setenv("SQL_DSN", "local"))
	require.NoError(t, model.InitDB())
	model.LOG_DB = model.DB
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.Ability{}, &model.Channel{}))

	t.Cleanup(func() {
		if sqlDB, err := model.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		common.IsMasterNode = originalIsMasterNode
		common.RedisEnabled = originalRedisEnabled
		common.SQLitePath = originalSQLitePath
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		if hadSQLDSN {
			require.NoError(t, os.Setenv("SQL_DSN", originalSQLDSN))
		} else {
			require.NoError(t, os.Unsetenv("SQL_DSN"))
		}
	})
}
