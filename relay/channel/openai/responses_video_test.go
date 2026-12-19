package openai

import (
	"encoding/base64"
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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func clearResponsesVideoUploadCacheForTest() {
	responsesVideoUploadCache.Range(func(key, _ any) bool {
		responsesVideoUploadCache.Delete(key)
		return true
	})
}

func newVideoTestContext(t *testing.T) *gin.Context {
	t.Helper()
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	return c
}

func videoInputRequest(t *testing.T, filename, mediaType string, data []byte) dto.OpenAIResponsesRequest {
	t.Helper()
	dataURL := "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data)
	input, err := common.Marshal([]map[string]any{{
		"role": "user",
		"content": []map[string]any{
			{"type": "input_text", "text": "describe the video"},
			{"type": "input_file", "filename": filename, "file_data": dataURL},
		},
	}})
	require.NoError(t, err)
	return dto.OpenAIResponsesRequest{Model: "gpt-6.3-astra", Input: input}
}

func TestConvertOpenAIResponsesRequestUploadsInlineVideo(t *testing.T) {
	clearResponsesVideoUploadCacheForTest()
	t.Cleanup(clearResponsesVideoUploadCacheForTest)

	video := []byte("fake-mp4-video")
	var mu sync.Mutex
	var uploads atomic.Int32
	var got struct {
		auth      string
		purpose   string
		anchor    string
		seconds   string
		filename  string
		mediaType string
		fileBytes []byte
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/files" {
			http.NotFound(w, r)
			return
		}
		uploads.Add(1)
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		data, err := io.ReadAll(file)
		_ = file.Close()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		got.auth = r.Header.Get("Authorization")
		got.purpose = r.FormValue("purpose")
		got.anchor = r.FormValue("expires_after[anchor]")
		got.seconds = r.FormValue("expires_after[seconds]")
		got.filename = header.Filename
		got.mediaType = header.Header.Get("Content-Type")
		got.fileBytes = data
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"file-openai-video"}`))
	}))
	defer server.Close()

	c := newVideoTestContext(t)
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeOpenAI,
			ChannelId:         11,
			ChannelBaseUrl:    server.URL,
			ApiKey:            "test-key",
			UpstreamModelName: "gpt-6.3-astra",
		},
		RelayMode: relayconstant.RelayModeResponses,
	}
	request := videoInputRequest(t, "clip.mp4", "video/mp4", video)

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err)
	convertedRequest, ok := converted.(dto.OpenAIResponsesRequest)
	require.True(t, ok)

	mu.Lock()
	captured := got
	mu.Unlock()
	assert.Equal(t, int32(1), uploads.Load())
	assert.Equal(t, "Bearer test-key", captured.auth)
	assert.Equal(t, "user_data", captured.purpose)
	assert.Equal(t, "created_at", captured.anchor)
	assert.Equal(t, "3600", captured.seconds)
	assert.Equal(t, "clip.mp4", captured.filename)
	assert.Equal(t, "video/mp4", captured.mediaType)
	assert.Equal(t, video, captured.fileBytes)

	var input []struct {
		Content []map[string]any `json:"content"`
	}
	require.NoError(t, common.Unmarshal(convertedRequest.Input, &input))
	require.Len(t, input, 1)
	require.Len(t, input[0].Content, 2)
	assert.Equal(t, map[string]any{
		"type":      "input_video_reference",
		"execution": "server",
		"file_id":   "file-openai-video",
	}, input[0].Content[1])

	var tools []map[string]any
	require.NoError(t, common.Unmarshal(convertedRequest.Tools, &tools))
	assert.Contains(t, tools, map[string]any{"type": "video_read", "execution": "server"})

	_, err = (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err)
	assert.Equal(t, int32(1), uploads.Load(), "repeated video input reuses the cached upload")
}

func TestPrepareResponsesVideoRequestAddsVideoReadForExistingReference(t *testing.T) {
	c := newVideoTestContext(t)
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeOpenAI,
			UpstreamModelName: "gpt-6.3-astra",
		},
		RelayMode: relayconstant.RelayModeResponses,
	}
	request := dto.OpenAIResponsesRequest{
		Model: "gpt-6.3-astra",
		Input: []byte(`[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"file-existing"}]}]`),
	}
	setupCalled := false
	err := PrepareResponsesVideoRequest(c, info, &request, "gpt-6.3-astra", func(*gin.Context, *http.Header, *relaycommon.RelayInfo) error {
		setupCalled = true
		return nil
	})
	require.NoError(t, err)
	assert.False(t, setupCalled)

	var tools []map[string]any
	require.NoError(t, common.Unmarshal(request.Tools, &tools))
	assert.Equal(t, []map[string]any{{"type": "video_read", "execution": "server"}}, tools)
}

func TestChatRequestNeedsResponsesMedia(t *testing.T) {
	tests := []struct {
		name    string
		content []any
		want    bool
	}{
		{
			name: "m4a file",
			content: []any{map[string]any{
				"type": "file",
				"file": map[string]any{
					"filename":  "clip.m4a",
					"file_data": "data:application/octet-stream;base64,YXVkaW8=",
				},
			}},
			want: true,
		},
		{
			name: "mp4 file",
			content: []any{map[string]any{
				"type": "file",
				"file": map[string]any{
					"filename":  "clip.mp4",
					"file_data": "data:application/octet-stream;base64,dmlkZW8=",
				},
			}},
			want: true,
		},
		{
			name: "pdf file",
			content: []any{map[string]any{
				"type": "file",
				"file": map[string]any{
					"filename":  "spec.pdf",
					"file_data": "data:application/pdf;base64,cGRm",
				},
			}},
			want: false,
		},
		{
			name: "chat input audio",
			content: []any{map[string]any{
				"type":        "input_audio",
				"input_audio": map[string]any{"data": "YXVkaW8=", "format": "mp3"},
			}},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := &dto.GeneralOpenAIRequest{
				Model:    "gpt-6.3-astra",
				Messages: []dto.Message{{Role: "user", Content: tt.content}},
			}
			assert.Equal(t, tt.want, ChatRequestNeedsResponsesMedia(request))
		})
	}
}
