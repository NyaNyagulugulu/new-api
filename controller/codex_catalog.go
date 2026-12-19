package controller

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

const codexCatalogInstructions = "You are Codex, a coding agent. You and the user share the same workspace. Inspect the repository before changing it, use the available tools, make focused changes, and verify the result. Ask the user only when a decision materially affects the outcome."

type codexCatalogResponse struct {
	Models []codexCatalogModel `json:"models"`
}

type codexCatalogModel struct {
	Slug                        string                 `json:"slug"`
	DisplayName                 string                 `json:"display_name"`
	Description                 string                 `json:"description"`
	DefaultReasoningLevel       *string                `json:"default_reasoning_level,omitempty"`
	SupportedReasoningLevels    []codexReasoningPreset `json:"supported_reasoning_levels"`
	AdditionalSpeedTiers        []string               `json:"additional_speed_tiers"`
	ServiceTiers                []codexServiceTier     `json:"service_tiers"`
	ShellType                   string                 `json:"shell_type"`
	Visibility                  string                 `json:"visibility"`
	SupportedInAPI              bool                   `json:"supported_in_api"`
	Priority                    int                    `json:"priority"`
	SupportVerbosity            bool                   `json:"support_verbosity"`
	ApplyPatchToolType          *string                `json:"apply_patch_tool_type,omitempty"`
	WebSearchToolType           string                 `json:"web_search_tool_type"`
	TruncationPolicy            codexTruncationPolicy  `json:"truncation_policy"`
	ExperimentalSupportedTools  []string               `json:"experimental_supported_tools"`
	InputModalities             []string               `json:"input_modalities"`
	BaseInstructions            string                 `json:"base_instructions"`
	SupportsReasoningSummary    bool                   `json:"supports_reasoning_summary_parameter"`
	IncludeAppsInstructions     bool                   `json:"include_apps_usage_instructions"`
	SupportsImageDetailOriginal bool                   `json:"supports_image_detail_original"`
}

type codexReasoningPreset struct {
	Effort      string `json:"effort"`
	Description string `json:"description"`
}

type codexServiceTier struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type codexTruncationPolicy struct {
	Mode  string `json:"mode"`
	Limit int    `json:"limit"`
}

// Models whose upstream Codex catalog advertises the priority ("fast") speed
// tier. Fast is only exposed when the preferred channel for the user's group is
// a Codex-native channel that allows service_tier passthrough.
var codexFastCapableModels = map[string]struct{}{
	"gpt-6.3-astra":     {},
	"gpt-6.2-astra":     {},
	"gpt-6.2-sol":       {},
	"gpt-6.1-terra":     {},
	"gpt-6.1-sol":       {},
	"gpt-6-astra":       {},
	"gpt-6-sol":         {},
	"gpt-6-luna":        {},
	"gpt-5.6-sol":       {},
	"gpt-5.6-terra":     {},
	"gpt-5.6-luna":      {},
	"gpt-reserve":       {},
	"codex-auto-review": {},
}

var codexDefaultReasoningEfforts = []string{"low", "medium", "high"}

var codexReasoningDescriptions = map[string]string{
	"low":        "Fast responses with lighter reasoning",
	"medium":     "Balanced speed and reasoning depth",
	"high":       "Greater reasoning depth for complex tasks",
	"xhigh":      "Extra high reasoning depth for complex problems",
	"max":        "Maximum reasoning depth for the hardest problems",
	"ultra":      "Maximum reasoning with automatic task delegation",
	"persistent": "Keep working on long-running tasks",
}

// Official reasoning efforts advertised by the upstream Codex catalog for each
// fast-capable model. Models not listed here keep the default low/medium/high
// levels when they support reasoning.
var codexModelReasoningEfforts = map[string][]string{
	"gpt-6.3-astra":     {"low", "medium", "high", "xhigh", "max", "ultra", "persistent"},
	"gpt-6.2-astra":     {"low", "medium", "high", "xhigh", "max", "ultra"},
	"gpt-6.2-sol":       {"low", "medium", "high", "xhigh", "max", "ultra"},
	"gpt-6.1-terra":     {"low", "medium", "high", "xhigh", "max", "ultra"},
	"gpt-6.1-sol":       {"low", "medium", "high", "xhigh", "max", "ultra"},
	"gpt-6-astra":       {"low", "medium", "high", "xhigh", "max", "ultra"},
	"gpt-6-sol":         {"low", "medium", "high", "xhigh", "max", "ultra"},
	"gpt-6-luna":        {"low", "medium", "high", "xhigh", "max"},
	"gpt-5.6-sol":       {"low", "medium", "high", "xhigh", "max", "ultra"},
	"gpt-5.6-terra":     {"low", "medium", "high", "xhigh", "max", "ultra"},
	"gpt-5.6-luna":      {"low", "medium", "high", "xhigh", "max"},
	"gpt-reserve":       {"low", "medium", "high", "xhigh", "max"},
	"codex-auto-review": {"low", "medium", "high", "xhigh", "max"},
}

func CodexListModels(c *gin.Context) {
	modelNames, ownerGroups, err := getListedModelNames(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": gin.H{
				"message": "failed to list models",
				"type":    "server_error",
			},
		})
		return
	}

	catalogNames := make([]string, 0, len(modelNames))
	for _, modelName := range modelNames {
		if isCodexCatalogModel(modelName) {
			catalogNames = append(catalogNames, modelName)
		}
	}

	routes, err := model.GetPreferredModelChannels(catalogNames, ownerGroups)
	if err != nil {
		common.SysError(common.LogText("failed to resolve Codex model channels: %s", err.Error()))
		routes = map[string]model.PreferredModelChannel{}
	}

	models := make([]codexCatalogModel, 0, len(catalogNames))
	for i, modelName := range catalogNames {
		models = append(models, buildCodexCatalogModel(modelName, i, codexCatalogSupportsFast(modelName, routes[modelName])))
	}

	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, codexCatalogResponse{Models: models})
}

func codexCatalogSupportsFast(modelName string, route model.PreferredModelChannel) bool {
	if _, ok := codexFastCapableModels[codexModelCapabilityBase(modelName)]; !ok {
		return false
	}
	if route.ChannelType != constant.ChannelTypeCodex && route.ChannelType != constant.ChannelTypeAccountPool {
		return false
	}
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled {
		return true
	}
	if route.OtherSettings != "" {
		var settings dto.ChannelOtherSettings
		if common.UnmarshalJsonStr(route.OtherSettings, &settings) == nil && settings.AllowServiceTier {
			return true
		}
	}
	if route.Setting != "" {
		var settings dto.ChannelSettings
		if common.UnmarshalJsonStr(route.Setting, &settings) == nil && settings.PassThroughBodyEnabled {
			return true
		}
	}
	return false
}

func codexModelCapabilityBase(modelName string) string {
	name := strings.ToLower(strings.TrimSpace(modelName))
	if _, ok := codexFastCapableModels[name]; ok {
		return name
	}
	for base := range codexFastCapableModels {
		snapshot, ok := strings.CutPrefix(name, base+"-")
		if !ok {
			continue
		}
		if _, err := time.Parse(time.DateOnly, snapshot); err == nil {
			return base
		}
	}
	return name
}

func codexReasoningLevels(modelName string) ([]codexReasoningPreset, *string) {
	if !codexModelSupportsReasoning(modelName) {
		return []codexReasoningPreset{}, nil
	}
	efforts := codexDefaultReasoningEfforts
	if configured, ok := codexModelReasoningEfforts[codexModelCapabilityBase(modelName)]; ok {
		efforts = configured
	}
	levels := make([]codexReasoningPreset, 0, len(efforts))
	for _, effort := range efforts {
		levels = append(levels, codexReasoningPreset{
			Effort:      effort,
			Description: codexReasoningDescriptions[effort],
		})
	}
	defaultReasoning := "medium"
	return levels, &defaultReasoning
}

func buildCodexCatalogModel(modelName string, priority int, supportsFast bool) codexCatalogModel {
	reasoningLevels, defaultReasoning := codexReasoningLevels(modelName)
	additionalSpeedTiers := []string{}
	serviceTiers := []codexServiceTier{}
	if supportsFast {
		additionalSpeedTiers = []string{"fast"}
		serviceTiers = []codexServiceTier{{
			ID:          "priority",
			Name:        "Fast",
			Description: "Faster inference",
		}}
	}

	applyPatchToolType := "freeform"
	return codexCatalogModel{
		Slug:                        modelName,
		DisplayName:                 modelName,
		Description:                 "Available through NekoAI",
		DefaultReasoningLevel:       defaultReasoning,
		SupportedReasoningLevels:    reasoningLevels,
		AdditionalSpeedTiers:        additionalSpeedTiers,
		ServiceTiers:                serviceTiers,
		ShellType:                   "shell_command",
		Visibility:                  "list",
		SupportedInAPI:              true,
		Priority:                    priority,
		SupportVerbosity:            false,
		ApplyPatchToolType:          &applyPatchToolType,
		WebSearchToolType:           "text",
		TruncationPolicy:            codexTruncationPolicy{Mode: "tokens", Limit: 10000},
		ExperimentalSupportedTools:  []string{},
		InputModalities:             []string{"text", "image"},
		BaseInstructions:            codexCatalogInstructions,
		SupportsReasoningSummary:    false,
		IncludeAppsInstructions:     false,
		SupportsImageDetailOriginal: false,
	}
}

func isCodexCatalogModel(modelName string) bool {
	endpoints := model.GetModelSupportEndpointTypes(modelName)
	if slices.Contains(endpoints, constant.EndpointTypeImageGeneration) ||
		slices.Contains(endpoints, constant.EndpointTypeEmbeddings) ||
		slices.Contains(endpoints, constant.EndpointTypeOpenAIVideo) {
		return false
	}

	name := strings.ToLower(modelName)
	for _, marker := range []string{
		"embedding",
		"image",
		"tts",
		"asr",
		"whisper",
		"transcri",
		"speech",
		"video",
		"rerank",
		"moderation",
	} {
		if strings.Contains(name, marker) {
			return false
		}
	}
	return true
}

func codexModelSupportsReasoning(modelName string) bool {
	name := strings.ToLower(strings.TrimSpace(modelName))
	if dto.IsOpenAIReasoningOModel(name) || dto.IsOpenAIGPT5Model(name) {
		return true
	}
	for _, marker := range []string{
		"gpt-6",
		"deepseek",
		"claude-3-7",
		"claude-4",
		"gemini-2.5",
		"gemini-3",
		"qwen3",
		"qwq",
		"grok-4",
		"thinking",
		"reasoner",
		"reasoning",
	} {
		if strings.Contains(name, marker) {
			return true
		}
	}
	return false
}
