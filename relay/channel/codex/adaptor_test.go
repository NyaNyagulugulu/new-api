package codex

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetRequestURLAlphaSearch(t *testing.T) {
	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeCodex,
			ChannelBaseUrl: "https://chatgpt.com",
		},
		RelayMode: relayconstant.RelayModeAlphaSearch,
	}

	url, err := adaptor.GetRequestURL(info)
	require.NoError(t, err)
	assert.Equal(t, "https://chatgpt.com/backend-api/codex/alpha/search", url)
}

// The Codex backend rejects these fields, so the adaptor clears them rather
// than forwarding what the client sent.
func TestConvertOpenAIResponsesRequestDropsPenalties(t *testing.T) {
	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeCodex},
		RelayMode:   relayconstant.RelayModeResponses,
	}

	converted, err := adaptor.ConvertOpenAIResponsesRequest(nil, info, dto.OpenAIResponsesRequest{
		Model:            "gpt-5-codex",
		Input:            json.RawMessage(`"hello"`),
		MaxOutputTokens:  lo.ToPtr(uint(128)),
		Temperature:      lo.ToPtr(1.0),
		TopP:             lo.ToPtr(0.9),
		FrequencyPenalty: json.RawMessage(`1.5`),
		PresencePenalty:  json.RawMessage(`1.5`),
	})
	require.NoError(t, err)

	request, ok := converted.(dto.OpenAIResponsesRequest)
	require.True(t, ok)
	assert.Nil(t, request.MaxOutputTokens)
	assert.Nil(t, request.Temperature)
	assert.Nil(t, request.TopP)
	assert.Nil(t, request.FrequencyPenalty)
	assert.Nil(t, request.PresencePenalty)
	require.NotNil(t, request.Stream)
	assert.True(t, *request.Stream)

	var input []map[string]any
	require.NoError(t, common.Unmarshal(request.Input, &input))
	require.Len(t, input, 1)
	assert.Equal(t, "message", input[0]["type"])
	assert.Equal(t, "user", input[0]["role"])
}

func TestSetupRequestHeaderRequestsSSEForResponses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: constant.ChannelTypeCodex,
			ApiKey:      `{"access_token":"access-token","account_id":"account-id"}`,
		},
		RelayMode: relayconstant.RelayModeResponses,
	}
	header := http.Header{}
	require.NoError(t, adaptor.SetupRequestHeader(c, &header, info))
	assert.Equal(t, "text/event-stream", header.Get("Accept"))
}

func TestConvertOpenAIResponsesRequestNormalizesServiceTier(t *testing.T) {
	adaptor := &Adaptor{}
	tests := []struct {
		name     string
		service  string
		infoTier string
		want     string
	}{
		{name: "fast maps to priority", service: "fast", want: "priority"},
		{name: "priority is preserved", service: "priority", want: "priority"},
		{name: "default is preserved", service: "default", want: "default"},
		{name: "empty stays empty", want: ""},
		{name: "effective channel tier fills an empty request", infoTier: "priority", want: "priority"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType: constant.ChannelTypeCodex,
				},
				ServiceTier: tt.infoTier,
				RelayMode:   relayconstant.RelayModeResponses,
			}
			converted, err := adaptor.ConvertOpenAIResponsesRequest(nil, info, dto.OpenAIResponsesRequest{
				Model:       "gpt-6.3-astra",
				Input:       json.RawMessage(`"hello"`),
				ServiceTier: tt.service,
			})
			require.NoError(t, err)
			request, ok := converted.(dto.OpenAIResponsesRequest)
			require.True(t, ok)
			assert.Equal(t, tt.want, request.ServiceTier)
		})
	}
}

func TestSetupRequestHeaderSetsCodexRoutingHint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	adaptor := &Adaptor{}
	for _, tt := range []struct {
		name     string
		tier     string
		wantHint string
	}{
		{name: "fast tier", tier: "priority", wantHint: "model=gpt-6.3-astra;tier=priority"},
		{name: "no tier", tier: "", wantHint: "model=gpt-6.3-astra"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:       constant.ChannelTypeCodex,
					ApiKey:            `{"access_token":"access-token","account_id":"account-id"}`,
					UpstreamModelName: "gpt-6.3-astra",
				},
				ServiceTier: tt.tier,
				RelayMode:   relayconstant.RelayModeResponses,
			}
			header := http.Header{}
			require.NoError(t, adaptor.SetupRequestHeader(c, &header, info))
			assert.Equal(t, tt.wantHint, header.Get("x-codex-routing-hint"))
		})
	}
}

func TestConvertOpenAIResponsesRequestUploadsVideoThroughCodexFiles(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	video := []byte("fake-mp4-video")
	dataURL := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(video)
	input, err := common.Marshal([]map[string]any{{
		"role": "user",
		"content": []map[string]any{
			{"type": "input_text", "text": "describe the video"},
			{"type": "input_file", "filename": "clip.mp4", "file_data": dataURL},
		},
	}})
	require.NoError(t, err)

	for _, channelType := range []int{constant.ChannelTypeCodex, constant.ChannelTypeAccountPool} {
		t.Run(fmt.Sprintf("channel-type-%d", channelType), func(t *testing.T) {
			var mu sync.Mutex
			var createPayload map[string]any
			var createAuth, createAccount string
			var blobAuth, blobType, blobRequestID, blobTagging, blobContentType string
			var blobBody []byte
			var finalizeAuth string
			var finalizeCalls atomic.Int32

			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files":
					body, _ := io.ReadAll(r.Body)
					var payload map[string]any
					_ = common.Unmarshal(body, &payload)
					mu.Lock()
					createPayload = payload
					createAuth = r.Header.Get("Authorization")
					createAccount = r.Header.Get("chatgpt-account-id")
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"file_id":"file-codex-video","upload_url":"` + server.URL + `/blob/file-codex-video","upload_headers":{"x-amz-tagging":"purpose=codex","Content-Type":"video/mp4"}}`))
				case r.Method == http.MethodPut && r.URL.Path == "/blob/file-codex-video":
					body, _ := io.ReadAll(r.Body)
					mu.Lock()
					blobBody = body
					blobAuth = r.Header.Get("Authorization")
					blobType = r.Header.Get("x-ms-blob-type")
					blobRequestID = r.Header.Get("x-ms-client-request-id")
					blobTagging = r.Header.Get("x-amz-tagging")
					blobContentType = r.Header.Get("Content-Type")
					mu.Unlock()
					w.WriteHeader(http.StatusOK)
				case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files/file-codex-video/uploaded":
					mu.Lock()
					finalizeAuth = r.Header.Get("Authorization")
					mu.Unlock()
					if finalizeCalls.Add(1) == 1 {
						_, _ = w.Write([]byte(`{"status":"retry"}`))
						return
					}
					_, _ = w.Write([]byte(`{"status":"success"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("Content-Type", "application/json")
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:       channelType,
					ChannelId:         50 + channelType,
					ChannelBaseUrl:    server.URL,
					ApiKey:            `{"access_token":"codex-token","account_id":"account-1"}`,
					UpstreamModelName: "gpt-6.3-astra",
				},
				RelayMode: relayconstant.RelayModeResponses,
			}

			converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
				Model: "gpt-6.3-astra",
				Input: input,
			})
			require.NoError(t, err)
			request, ok := converted.(dto.OpenAIResponsesRequest)
			require.True(t, ok)

			mu.Lock()
			gotCreate := createPayload
			gotCreateAuth := createAuth
			gotCreateAccount := createAccount
			gotBlobAuth := blobAuth
			gotBlobType := blobType
			gotBlobRequestID := blobRequestID
			gotBlobTagging := blobTagging
			gotBlobContentType := blobContentType
			gotBlobBody := append([]byte(nil), blobBody...)
			gotFinalizeAuth := finalizeAuth
			mu.Unlock()

			assert.Equal(t, map[string]any{
				"file_name": "clip.mp4",
				"file_size": float64(len(video)),
				"use_case":  "codex",
			}, gotCreate)
			assert.Equal(t, "Bearer codex-token", gotCreateAuth)
			assert.Equal(t, "account-1", gotCreateAccount)
			assert.Equal(t, video, gotBlobBody)
			assert.Empty(t, gotBlobAuth)
			assert.Equal(t, "BlockBlob", gotBlobType)
			assert.NotEmpty(t, gotBlobRequestID)
			assert.Equal(t, "purpose=codex", gotBlobTagging)
			assert.Equal(t, "video/mp4", gotBlobContentType)
			assert.Equal(t, int32(2), finalizeCalls.Load())
			assert.Equal(t, "Bearer codex-token", gotFinalizeAuth)

			var inputItems []struct {
				Content []map[string]any `json:"content"`
			}
			require.NoError(t, common.Unmarshal(request.Input, &inputItems))
			require.Len(t, inputItems, 1)
			require.Len(t, inputItems[0].Content, 2)
			assert.Equal(t, map[string]any{
				"type":      "input_video_reference",
				"execution": "server",
				"file_id":   "file-codex-video",
			}, inputItems[0].Content[1])

			var tools []map[string]any
			require.NoError(t, common.Unmarshal(request.Tools, &tools))
			assert.Contains(t, tools, map[string]any{"type": "video_read", "execution": "server"})
		})
	}
}
