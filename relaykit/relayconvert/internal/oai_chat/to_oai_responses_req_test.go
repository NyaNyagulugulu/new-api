package oaichat

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChatCompletionsRequestToResponsesRequestInstructionsAndTools(t *testing.T) {
	req := &dto.GeneralOpenAIRequest{
		Model: "gpt-test",
		N:     lo.ToPtr(1),
		Messages: []dto.Message{
			{Role: "system", Content: "system rules"},
			{Role: "developer", Content: "developer rules"},
			{Role: "user", Content: []any{
				map[string]any{"type": "text", "text": "look"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.test/a.png"}},
			}},
			assistantMessageWithTool("partial text", "call_1", "lookup", `{"q":"x"}`),
			{Role: "tool", ToolCallId: "call_1", Content: "tool result"},
		},
	}

	got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), req)
	require.NoError(t, err)

	assert.Equal(t, "gpt-test", got.Model)
	assert.Equal(t, `"system rules\n\ndeveloper rules"`, string(got.Instructions))
	assert.Equal(t, "input_image", ojson.GetBytes(got.Input, "0.content.1.type").String())
	assert.Equal(t, "function_call", ojson.GetBytes(got.Input, "2.type").String())
	assert.Equal(t, "call_1", ojson.GetBytes(got.Input, "2.call_id").String())
	assert.Equal(t, "function_call_output", ojson.GetBytes(got.Input, "3.type").String())
}

func TestChatCompletionsRequestToResponsesRequestImageDetail(t *testing.T) {
	tests := []struct {
		name     string
		imageURL any
		want     string
	}{
		{name: "object without detail defaults to auto", imageURL: map[string]any{"url": "https://example.test/a.png"}, want: "auto"},
		{name: "low detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "low"}, want: "low"},
		{name: "high detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "high"}, want: "high"},
		{name: "auto detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "auto"}, want: "auto"},
		{name: "original detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "original"}, want: "original"},
		{name: "unknown detail falls back to auto", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "bogus"}, want: "auto"},
		{name: "plain string url defaults to auto", imageURL: "https://example.test/a.png", want: "auto"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
				Model: "gpt-test",
				Messages: []dto.Message{{Role: "user", Content: []any{
					map[string]any{"type": "image_url", "image_url": tt.imageURL},
				}}},
			})
			require.NoError(t, err)

			assert.Equal(t, "input_image", ojson.GetBytes(got.Input, "0.content.0.type").String())
			assert.Equal(t, tt.want, ojson.GetBytes(got.Input, "0.content.0.detail").String())
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestPreservesPromptCacheKey(t *testing.T) {
	t.Run("present", func(t *testing.T) {
		key := "session-\"quoted\"\\path\n世界"
		got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
			Model:          "gpt-test",
			Messages:       []dto.Message{{Role: "user", Content: "hello"}},
			PromptCacheKey: key,
		})
		require.NoError(t, err)

		keyRaw, err := kitutil.Marshal(key)
		require.NoError(t, err)
		assert.Equal(t, keyRaw, []byte(got.PromptCacheKey))

		encoded, err := kitutil.Marshal(got)
		require.NoError(t, err)
		assert.Equal(t, key, ojson.GetBytes(encoded, "prompt_cache_key").String())
	})

	t.Run("absent", func(t *testing.T) {
		got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
			Model:    "gpt-test",
			Messages: []dto.Message{{Role: "user", Content: "hello"}},
		})
		require.NoError(t, err)

		encoded, err := kitutil.Marshal(got)
		require.NoError(t, err)
		assert.False(t, ojson.GetBytes(encoded, "prompt_cache_key").Exists())
	})
}

func TestChatCompletionsRequestToResponsesRequestPreservesServiceTier(t *testing.T) {
	tests := []struct {
		name        string
		serviceTier json.RawMessage
		want        string
	}{
		{name: "priority", serviceTier: json.RawMessage(`"priority"`), want: "priority"},
		{name: "fast", serviceTier: json.RawMessage(`"fast"`), want: "fast"},
		{name: "null is omitted", serviceTier: json.RawMessage(`null`), want: ""},
		{name: "absent is omitted", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
				Model:       "gpt-6.3-astra",
				Messages:    []dto.Message{{Role: "user", Content: "hello"}},
				ServiceTier: tt.serviceTier,
			})
			require.NoError(t, err)
			assert.Equal(t, tt.want, got.ServiceTier)
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestPreservesQwenThinkingBudget(t *testing.T) {
	tests := []struct {
		name   string
		budget json.RawMessage
		want   int64
	}{
		{name: "positive budget", budget: json.RawMessage(`128`), want: 128},
		{name: "zero budget", budget: json.RawMessage(`0`), want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &dto.GeneralOpenAIRequest{
				Model:          "qwen-plus",
				EnableThinking: json.RawMessage(`true`),
				ThinkingBudget: tt.budget,
				Messages: []dto.Message{
					{Role: "user", Content: "hello"},
				},
			}

			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), req)
			require.NoError(t, err)
			assert.Equal(t, tt.budget, got.ThinkingBudget)

			encoded, err := kitutil.Marshal(got)
			require.NoError(t, err)

			assert.True(t, ojson.GetBytes(encoded, "enable_thinking").Bool())
			value := ojson.GetBytes(encoded, "thinking_budget")
			assert.True(t, value.Exists())
			assert.Equal(t, tt.want, value.Int())
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestRejectsMultipleChoices(t *testing.T) {
	_, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
		Model: "gpt-test",
		N:     lo.ToPtr(2),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "n>1")
}

func TestChatCompletionsRequestToResponsesRequestConvertsAudioInput(t *testing.T) {
	const audioDataURL = "data:audio/mpeg;base64,YXVkaW8="
	const pdfDataURL = "data:application/pdf;base64,cGRm"

	tests := []struct {
		name        string
		content     map[string]any
		wantType    string
		wantDataKey string
		wantData    string
	}{
		{
			name: "file part carrying audio data URL becomes input audio",
			content: map[string]any{
				"type": "file",
				"file": map[string]any{
					"filename":  "clip.mp3",
					"file_data": audioDataURL,
				},
			},
			wantType:    "input_audio",
			wantDataKey: "audio_url",
			wantData:    audioDataURL,
		},
		{
			name: "m4a filename clarifies generic data URL",
			content: map[string]any{
				"type": "file",
				"file": map[string]any{
					"filename":  "clip.m4a",
					"file_data": "data:application/octet-stream;base64,YXVkaW8=",
				},
			},
			wantType:    "input_audio",
			wantDataKey: "audio_url",
			wantData:    "data:audio/mp4;base64,YXVkaW8=",
		},
		{
			name: "ogg filename clarifies application/ogg data URL",
			content: map[string]any{
				"type": "file",
				"file": map[string]any{
					"filename":  "clip.ogg",
					"file_data": "data:application/ogg;base64,YXVkaW8=",
				},
			},
			wantType:    "input_audio",
			wantDataKey: "audio_url",
			wantData:    "data:audio/ogg;base64,YXVkaW8=",
		},
		{
			name: "chat input audio becomes input audio data URL",
			content: map[string]any{
				"type":        "input_audio",
				"input_audio": map[string]any{"data": "YXVkaW8=", "format": "mp3"},
			},
			wantType:    "input_audio",
			wantDataKey: "audio_url",
			wantData:    audioDataURL,
		},
		{
			name: "chat m4a input audio becomes audio/mp4 data URL",
			content: map[string]any{
				"type":        "input_audio",
				"input_audio": map[string]any{"data": "YXVkaW8=", "format": "m4a"},
			},
			wantType:    "input_audio",
			wantDataKey: "audio_url",
			wantData:    "data:audio/mp4;base64,YXVkaW8=",
		},
		{
			name: "non-audio file remains input file",
			content: map[string]any{
				"type": "file",
				"file": map[string]any{
					"filename":  "spec.pdf",
					"file_data": pdfDataURL,
				},
			},
			wantType:    "input_file",
			wantDataKey: "file_data",
			wantData:    pdfDataURL,
		},
		{
			name: "video file remains input file for upstream upload",
			content: map[string]any{
				"type": "file",
				"file": map[string]any{
					"filename":  "clip.mp4",
					"file_data": "data:video/mp4;base64,dmlkZW8=",
				},
			},
			wantType:    "input_file",
			wantDataKey: "file_data",
			wantData:    "data:video/mp4;base64,dmlkZW8=",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
				Model:    "gpt-test",
				Messages: []dto.Message{{Role: "user", Content: []any{tt.content}}},
			})
			require.NoError(t, err)

			assert.Equal(t, tt.wantType, ojson.GetBytes(got.Input, "0.content.0.type").String())
			assert.Equal(t, tt.wantData, ojson.GetBytes(got.Input, "0.content.0."+tt.wantDataKey).String())
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestPreservesPenalties(t *testing.T) {
	tests := []struct {
		name          string
		frequency     *float64
		frequencyWant json.RawMessage
		presence      *float64
		presenceWant  json.RawMessage
	}{
		{
			name:          "positive values",
			frequency:     lo.ToPtr(0.5),
			frequencyWant: json.RawMessage(`0.5`),
			presence:      lo.ToPtr(1.5),
			presenceWant:  json.RawMessage(`1.5`),
		},
		{
			name:          "explicit zero values",
			frequency:     lo.ToPtr(0.0),
			frequencyWant: json.RawMessage(`0`),
			presence:      lo.ToPtr(0.0),
			presenceWant:  json.RawMessage(`0`),
		},
		{
			name:      "unset stays nil",
			frequency: nil,
			presence:  nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
				Model:            "gpt-test",
				Messages:         []dto.Message{{Role: "user", Content: "hello"}},
				FrequencyPenalty: tt.frequency,
				PresencePenalty:  tt.presence,
			})
			require.NoError(t, err)

			assert.Equal(t, tt.frequencyWant, got.FrequencyPenalty)
			assert.Equal(t, tt.presenceWant, got.PresencePenalty)
		})
	}
}

func assistantMessageWithTool(content string, id string, name string, args string) dto.Message {
	msg := dto.Message{Role: "assistant", Content: content}
	msg.SetToolCalls([]dto.ToolCallRequest{
		{
			ID:   id,
			Type: "function",
			Function: dto.FunctionRequest{
				Name:      name,
				Arguments: args,
			},
		},
	})
	return msg
}
