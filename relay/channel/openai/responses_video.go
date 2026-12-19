package openai

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	responsesVideoUploadTTL         = 55 * time.Minute
	responsesVideoExpirationSeconds = 3600
	maxResponsesVideoBytes          = 100 << 20
	responsesVideoUploadTimeout     = 5 * time.Minute
	responsesVideoRequestTimeout    = 60 * time.Second
	responsesVideoFinalizeTimeout   = 30 * time.Second
	responsesVideoFinalizeRetry     = 250 * time.Millisecond
)

// ResponsesHeaderSetter applies the channel's normal upstream request headers
// to a Files API request.
type ResponsesHeaderSetter func(c *gin.Context, header *http.Header, info *relaycommon.RelayInfo) error

type responsesVideoUploadEntry struct {
	fileID    string
	expiresAt time.Time
}

var responsesVideoUploadCache sync.Map

// IsResponsesMediaModel reports whether an OpenAI model supports native audio
// and video understanding in the Responses API.
func IsResponsesMediaModel(modelName string) bool {
	base, _, _ := kitreasoning.TrimEffortSuffixWithSuffixes(strings.TrimSpace(modelName), kitreasoning.OpenAIEffortSuffixes)
	if slash := strings.LastIndexByte(base, '/'); slash >= 0 {
		base = base[slash+1:]
	}
	if base == "gpt-6.3-astra" {
		return true
	}
	snapshot, ok := strings.CutPrefix(base, "gpt-6.3-astra-")
	if !ok {
		return false
	}
	_, err := time.Parse(time.DateOnly, snapshot)
	return err == nil
}

// ChatRequestNeedsResponsesMedia reports whether a Chat Completions request
// carries audio or video that GPT-6.3 Astra accepts through Responses.
func ChatRequestNeedsResponsesMedia(request *dto.GeneralOpenAIRequest) bool {
	if request == nil {
		return false
	}
	for i := range request.Messages {
		for _, part := range request.Messages[i].ParseContent() {
			switch part.Type {
			case dto.ContentTypeInputAudio:
				return true
			case dto.ContentTypeFile:
				file := part.GetFile()
				if file == nil {
					continue
				}
				mediaType, _, ok := parseResponsesVideoDataURL(file.FileData)
				if ok {
					if strings.HasPrefix(mediaType, "audio/") ||
						strings.HasPrefix(mediaType, "video/") ||
						videoMimeTypeFromFilename(file.FileName) != "" ||
						audioMimeTypeFromFilename(file.FileName) != "" {
						return true
					}
				}
			case dto.ContentTypeVideoUrl:
				videoURL := ""
				if value, ok := part.VideoUrl.(string); ok {
					videoURL = value
				}
				if video := part.GetVideoUrl(); video != nil && videoURL == "" {
					videoURL = video.Url
				}
				if mediaType, _, ok := parseResponsesVideoDataURL(videoURL); ok && strings.HasPrefix(mediaType, "video/") {
					return true
				}
			}
		}
	}
	return false
}

// PrepareResponsesVideoRequest uploads inline video parts to the selected
// upstream Files API and rewrites them into input_video_reference items.
func PrepareResponsesVideoRequest(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	request *dto.OpenAIResponsesRequest,
	modelName string,
	setupHeaders ResponsesHeaderSetter,
) error {
	if request == nil || info == nil || info.ChannelMeta == nil || setupHeaders == nil || len(request.Input) == 0 {
		return nil
	}
	if info.RelayMode == relayconstant.RelayModeResponsesCompact || !supportsUpstreamVideoUpload(info.ChannelType) {
		return nil
	}
	if !IsResponsesMediaModel(modelName) {
		return nil
	}
	if !bytes.Contains(request.Input, []byte(`"input_file"`)) &&
		!bytes.Contains(request.Input, []byte(`"input_video"`)) &&
		!bytes.Contains(request.Input, []byte(`"input_video_reference"`)) {
		return nil
	}
	if c == nil {
		return errors.New("request context is required to upload video input")
	}
	return rewriteResponsesVideoInput(c, info, request, setupHeaders)
}

func supportsUpstreamVideoUpload(channelType int) bool {
	switch channelType {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeCodex, constant.ChannelTypeAccountPool:
		return true
	default:
		return false
	}
}

func rewriteResponsesVideoInput(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	request *dto.OpenAIResponsesRequest,
	setupHeaders ResponsesHeaderSetter,
) error {
	var items []common.RawMessage
	if err := common.Unmarshal(request.Input, &items); err != nil {
		return nil
	}
	changed := false
	hasServerVideo := false
	hasClientVideo := false

	for i, rawItem := range items {
		var item map[string]common.RawMessage
		if err := common.Unmarshal(rawItem, &item); err != nil {
			continue
		}
		contentRaw, ok := item["content"]
		if !ok || common.GetJsonType(contentRaw) != "array" {
			continue
		}
		var parts []common.RawMessage
		if err := common.Unmarshal(contentRaw, &parts); err != nil {
			continue
		}
		contentChanged := false

		for j, rawPart := range parts {
			var part map[string]common.RawMessage
			if err := common.Unmarshal(rawPart, &part); err != nil {
				continue
			}
			switch jsonRawString(part["type"]) {
			case "input_file":
				replacement, serverVideo, err := rewriteInputFileVideoPart(c, info, setupHeaders, part)
				if err != nil {
					return err
				}
				if replacement != nil {
					parts[j] = replacement
					contentChanged = true
				}
				hasServerVideo = hasServerVideo || serverVideo
			case "input_video":
				replacement, serverVideo, err := rewriteInputVideoPart(c, info, setupHeaders, part)
				if err != nil {
					return err
				}
				if replacement != nil {
					parts[j] = replacement
					contentChanged = true
				}
				hasServerVideo = hasServerVideo || serverVideo
			case "input_video_reference":
				switch jsonRawString(part["execution"]) {
				case "server":
					hasServerVideo = true
				case "client":
					hasClientVideo = true
				}
			}
		}

		if contentChanged {
			newContent, err := common.Marshal(parts)
			if err != nil {
				return err
			}
			item["content"] = newContent
			newItem, err := common.Marshal(item)
			if err != nil {
				return err
			}
			items[i] = newItem
			changed = true
		}
	}

	if changed {
		newInput, err := common.Marshal(items)
		if err != nil {
			return err
		}
		request.Input = newInput
	}
	if hasServerVideo && hasClientVideo {
		return errors.New("cannot mix client and server video references in one request")
	}
	if hasServerVideo {
		return ensureResponsesVideoReadTool(request, "server")
	}
	return nil
}

func rewriteInputFileVideoPart(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	setupHeaders ResponsesHeaderSetter,
	part map[string]common.RawMessage,
) (common.RawMessage, bool, error) {
	fields := part
	if nestedRaw, ok := part["file"]; ok && common.GetJsonType(nestedRaw) == "object" {
		var nested map[string]common.RawMessage
		if err := common.Unmarshal(nestedRaw, &nested); err == nil && len(nested) > 0 {
			fields = nested
		}
	}
	filename := jsonRawString(fields["filename"])
	fileData := jsonRawString(fields["file_data"])
	fileID := jsonRawString(fields["file_id"])
	mimeType := jsonRawString(part["mime_type"])
	if mimeType == "" {
		mimeType = jsonRawString(fields["mime_type"])
	}

	if fileData != "" {
		mediaType, payload, ok := parseResponsesVideoDataURL(fileData)
		if !ok {
			return nil, false, nil
		}
		resolved, ok := resolveResponsesVideoMime(mediaType, filename)
		if !ok && (mediaType == "" || mediaType == "application/octet-stream") &&
			strings.HasPrefix(strings.ToLower(strings.TrimSpace(mimeType)), "video/") {
			resolved = strings.ToLower(strings.TrimSpace(mimeType))
			ok = true
		}
		if !ok {
			return nil, false, nil
		}
		mediaType = resolved
		data, err := decodeResponsesVideoBase64(payload)
		if err != nil {
			return nil, false, fmt.Errorf("invalid video file_data: %w", err)
		}
		fileID, err = uploadResponsesVideo(c, info, setupHeaders, videoFilename(filename, mediaType), mediaType, data)
		if err != nil {
			return nil, false, err
		}
		replacement, err := videoReferencePart(fileID)
		return replacement, true, err
	}

	if fileID != "" && isVideoFilenameOrMime(filename, mimeType) {
		replacement, err := videoReferencePart(fileID)
		return replacement, true, err
	}
	return nil, false, nil
}

func rewriteInputVideoPart(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	setupHeaders ResponsesHeaderSetter,
	part map[string]common.RawMessage,
) (common.RawMessage, bool, error) {
	videoURL := responsesPartStringOrURL(part["video_url"])
	if videoURL == "" {
		return nil, false, nil
	}
	mediaType, payload, ok := parseResponsesVideoDataURL(videoURL)
	if !ok {
		return nil, false, nil
	}
	mediaType, ok = resolveResponsesVideoMime(mediaType, "")
	if !ok {
		return nil, false, nil
	}
	data, err := decodeResponsesVideoBase64(payload)
	if err != nil {
		return nil, false, fmt.Errorf("invalid video_url data URL: %w", err)
	}
	fileID, err := uploadResponsesVideo(c, info, setupHeaders, videoFilename("", mediaType), mediaType, data)
	if err != nil {
		return nil, false, err
	}
	replacement, err := videoReferencePart(fileID)
	return replacement, true, err
}

func videoReferencePart(fileID string) (common.RawMessage, error) {
	return common.Marshal(map[string]any{
		"type":      "input_video_reference",
		"execution": "server",
		"file_id":   fileID,
	})
}

func ensureResponsesVideoReadTool(request *dto.OpenAIResponsesRequest, execution string) error {
	if len(request.Tools) == 0 || common.GetJsonType(request.Tools) == "null" {
		tools, err := common.Marshal([]map[string]any{{
			"type":      "video_read",
			"execution": execution,
		}})
		if err != nil {
			return err
		}
		request.Tools = tools
		return nil
	}
	if common.GetJsonType(request.Tools) != "array" {
		return errors.New("responses tools must be an array to add video_read")
	}
	var tools []common.RawMessage
	if err := common.Unmarshal(request.Tools, &tools); err != nil {
		return nil
	}
	for i, raw := range tools {
		var tool struct {
			Type      string `json:"type"`
			Execution string `json:"execution"`
		}
		if err := common.Unmarshal(raw, &tool); err != nil || strings.TrimSpace(tool.Type) != "video_read" {
			continue
		}
		if tool.Execution == "" {
			var fields map[string]common.RawMessage
			if err := common.Unmarshal(raw, &fields); err == nil {
				fields["execution"], _ = common.Marshal(execution)
				updated, err := common.Marshal(fields)
				if err != nil {
					return err
				}
				tools[i] = updated
				updatedTools, err := common.Marshal(tools)
				if err != nil {
					return err
				}
				request.Tools = updatedTools
				return nil
			}
		}
		if tool.Execution != execution {
			return fmt.Errorf("cannot combine video_read execution %q with %q video input", tool.Execution, execution)
		}
		return nil
	}
	tool, err := common.Marshal(map[string]any{
		"type":      "video_read",
		"execution": execution,
	})
	if err != nil {
		return err
	}
	tools = append(tools, tool)
	updated, err := common.Marshal(tools)
	if err != nil {
		return err
	}
	request.Tools = updated
	return nil
}

func uploadResponsesVideo(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	setupHeaders ResponsesHeaderSetter,
	filename string,
	mediaType string,
	data []byte,
) (string, error) {
	cacheKey := responsesVideoCacheKey(info, data)
	now := time.Now()
	if fileID, ok := cachedResponsesVideoFileID(cacheKey, now); ok {
		return fileID, nil
	}

	var fileID string
	var err error
	switch info.ChannelType {
	case constant.ChannelTypeOpenAI:
		fileID, err = uploadOpenAIFilesVideo(c, info, setupHeaders, filename, mediaType, data)
	case constant.ChannelTypeCodex, constant.ChannelTypeAccountPool:
		fileID, err = uploadCodexVideo(c, info, setupHeaders, filename, mediaType, data)
	default:
		return "", fmt.Errorf("video input is not supported for channel type %d", info.ChannelType)
	}
	if err != nil {
		return "", err
	}
	responsesVideoUploadCache.Store(cacheKey, responsesVideoUploadEntry{
		fileID:    fileID,
		expiresAt: now.Add(responsesVideoUploadTTL),
	})
	return fileID, nil
}

func uploadOpenAIFilesVideo(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	setupHeaders ResponsesHeaderSetter,
	filename string,
	mediaType string,
	data []byte,
) (string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("purpose", "user_data"); err != nil {
		return "", err
	}
	if err := writer.WriteField("expires_after[anchor]", "created_at"); err != nil {
		return "", err
	}
	if err := writer.WriteField("expires_after[seconds]", fmt.Sprint(responsesVideoExpirationSeconds)); err != nil {
		return "", err
	}
	disposition := mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": filename})
	if disposition == "" {
		disposition = `form-data; name="file"; filename="` + strings.ReplaceAll(filename, `"`, `\"`) + `"`
	}
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", disposition)
	header.Set("Content-Type", mediaType)
	part, err := writer.CreatePart(header)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(data); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}

	baseURL := strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	if baseURL == "" {
		baseURL = constant.GetChannelBaseURL(constant.ChannelTypeOpenAI)
	}
	uploadURL := relaycommon.GetFullRequestURL(baseURL, "/v1/files", constant.ChannelTypeOpenAI)
	responseBody, err := doResponsesFileAPIRequest(
		c, info, setupHeaders,
		http.MethodPost, uploadURL, body.Bytes(), writer.FormDataContentType(),
		responsesVideoUploadTimeout,
	)
	if err != nil {
		return "", err
	}
	var response struct {
		ID string `json:"id"`
	}
	if err := common.Unmarshal(responseBody, &response); err != nil {
		return "", fmt.Errorf("decode OpenAI video file upload response: %w", err)
	}
	if strings.TrimSpace(response.ID) == "" {
		return "", errors.New("OpenAI video file upload response missing file id")
	}
	return response.ID, nil
}

func uploadCodexVideo(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	setupHeaders ResponsesHeaderSetter,
	filename string,
	mediaType string,
	data []byte,
) (string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	if baseURL == "" {
		baseURL = constant.GetChannelBaseURL(constant.ChannelTypeCodex)
	}
	createPayload := map[string]any{
		"file_name": filename,
		"file_size": len(data),
		"use_case":  "codex",
	}
	createBody, err := common.Marshal(createPayload)
	if err != nil {
		return "", err
	}
	createURL := relaycommon.GetFullRequestURL(baseURL, "/backend-api/files", info.ChannelType)
	responseBody, err := doResponsesFileAPIRequest(
		c, info, setupHeaders,
		http.MethodPost, createURL, createBody, "application/json",
		responsesVideoRequestTimeout,
	)
	if err != nil {
		return "", err
	}
	var created struct {
		FileID             string            `json:"file_id"`
		UploadURL          string            `json:"upload_url"`
		UploadHeaders      map[string]string `json:"upload_headers"`
		PDFC2PAReservation bool              `json:"pdf_c2pa_reservation"`
	}
	if err := common.Unmarshal(responseBody, &created); err != nil {
		return "", fmt.Errorf("decode Codex video file upload response: %w", err)
	}
	if strings.TrimSpace(created.FileID) == "" || strings.TrimSpace(created.UploadURL) == "" {
		return "", errors.New("Codex video file upload response missing file id or upload_url")
	}
	if err := putCodexVideoBlob(c, info, created.UploadURL, mediaType, created.UploadHeaders, data); err != nil {
		return "", err
	}

	finalizePayload := map[string]any{}
	if created.PDFC2PAReservation {
		finalizePayload["pdf_c2pa_create_request"] = createPayload
	}
	finalizeBody, err := common.Marshal(finalizePayload)
	if err != nil {
		return "", err
	}
	finalizeURL := relaycommon.GetFullRequestURL(
		baseURL,
		"/backend-api/files/"+url.PathEscape(created.FileID)+"/uploaded",
		info.ChannelType,
	)
	deadline := time.Now().Add(responsesVideoFinalizeTimeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return "", errors.New("Codex video file upload finalization timed out")
		}
		responseBody, err = doResponsesFileAPIRequest(
			c, info, setupHeaders,
			http.MethodPost, finalizeURL, finalizeBody, "application/json",
			remaining,
		)
		if err != nil {
			return "", err
		}
		var status struct {
			Status       string `json:"status"`
			ErrorMessage string `json:"error_message"`
		}
		if err := common.Unmarshal(responseBody, &status); err != nil {
			return "", fmt.Errorf("decode Codex video file finalize response: %w", err)
		}
		switch status.Status {
		case "success":
			return created.FileID, nil
		case "retry":
			if time.Now().After(deadline) {
				return "", errors.New("Codex video file upload finalization timed out")
			}
			timer := time.NewTimer(responsesVideoFinalizeRetry)
			select {
			case <-timer.C:
			case <-responsesRequestContext(c).Done():
				timer.Stop()
				return "", responsesRequestContext(c).Err()
			}
		default:
			if strings.TrimSpace(status.ErrorMessage) != "" {
				return "", fmt.Errorf("Codex video file upload failed: %s", status.ErrorMessage)
			}
			return "", fmt.Errorf("Codex video file upload finalization returned status %q", status.Status)
		}
	}
}

func putCodexVideoBlob(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	uploadURL string,
	mediaType string,
	uploadHeaders map[string]string,
	data []byte,
) error {
	client, err := responsesVideoHTTPClient(info)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(responsesRequestContext(c), responsesVideoUploadTimeout)
	defer cancel()
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, bytes.NewReader(data))
		if err != nil {
			return err
		}
		req.ContentLength = int64(len(data))
		req.Header.Set("x-ms-blob-type", "BlockBlob")
		req.Header.Set("x-ms-client-request-id", uuid.NewString())
		if mediaType != "" {
			req.Header.Set("Content-Type", mediaType)
		}
		for name, value := range uploadHeaders {
			req.Header.Set(name, value)
		}
		resp, requestErr := client.Do(req)
		if requestErr == nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			if readErr != nil {
				body = nil
			}
			lastErr = fmt.Errorf("Codex video blob upload failed with status %d: %s", resp.StatusCode, trimUpstreamBody(body))
			if resp.StatusCode != http.StatusBadGateway &&
				resp.StatusCode != http.StatusServiceUnavailable &&
				resp.StatusCode != http.StatusGatewayTimeout {
				return lastErr
			}
		} else {
			lastErr = requestErr
		}
		if attempt < 3 {
			timer := time.NewTimer(time.Duration(attempt) * 250 * time.Millisecond)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
		}
	}
	return lastErr
}

func doResponsesFileAPIRequest(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	setupHeaders ResponsesHeaderSetter,
	method string,
	requestURL string,
	body []byte,
	contentType string,
	timeout time.Duration,
) ([]byte, error) {
	ctx, cancel := context.WithTimeout(responsesRequestContext(c), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, requestURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	headers := req.Header
	if err := setupHeaders(c, &headers, info); err != nil {
		return nil, err
	}
	if err := channel.ApplyHeaderOverride(info, c, req); err != nil {
		return nil, err
	}
	headers.Set("Content-Type", contentType)
	headers.Set("Accept", "application/json")

	client, err := responsesVideoHTTPClient(info)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s %s failed with status %d: %s", method, requestURL, resp.StatusCode, trimUpstreamBody(responseBody))
	}
	return responseBody, nil
}

func responsesVideoHTTPClient(info *relaycommon.RelayInfo) (*http.Client, error) {
	if info == nil || info.ChannelMeta == nil {
		return nil, errors.New("channel metadata is required for video upload")
	}
	return service.GetHttpClientWithProxySettings(info.ChannelSetting.Proxy, info.ChannelSetting)
}

func responsesRequestContext(c *gin.Context) context.Context {
	if c != nil && c.Request != nil {
		return c.Request.Context()
	}
	return context.Background()
}

func responsesVideoCacheKey(info *relaycommon.RelayInfo, data []byte) string {
	keyHash := sha256.Sum256([]byte(info.ApiKey))
	dataHash := sha256.Sum256(data)
	return fmt.Sprintf(
		"%d|%d|%s|%s|%s",
		info.ChannelType,
		info.ChannelId,
		info.ChannelBaseUrl,
		hex.EncodeToString(keyHash[:]),
		hex.EncodeToString(dataHash[:]),
	)
}

func cachedResponsesVideoFileID(key string, now time.Time) (string, bool) {
	value, ok := responsesVideoUploadCache.Load(key)
	if !ok {
		return "", false
	}
	entry, ok := value.(responsesVideoUploadEntry)
	if !ok || !entry.expiresAt.After(now) {
		responsesVideoUploadCache.Delete(key)
		return "", false
	}
	return entry.fileID, true
}

func parseResponsesVideoDataURL(dataURL string) (string, string, bool) {
	header, payload, ok := strings.Cut(strings.TrimSpace(dataURL), ",")
	if !ok || strings.TrimSpace(payload) == "" {
		return "", "", false
	}
	scheme, metadata, ok := strings.Cut(header, ":")
	if !ok || !strings.EqualFold(scheme, "data") {
		return "", "", false
	}
	mediaType, params, _ := strings.Cut(metadata, ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	base64Encoded := false
	for param := range strings.SplitSeq(params, ";") {
		if strings.EqualFold(strings.TrimSpace(param), "base64") {
			base64Encoded = true
			break
		}
	}
	if !base64Encoded {
		return "", "", false
	}
	return mediaType, payload, true
}

func decodeResponsesVideoBase64(payload string) ([]byte, error) {
	clean := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\n', '\r', '\t':
			return -1
		default:
			return r
		}
	}, payload)
	if len(clean) > (maxResponsesVideoBytes/3)*4+16 {
		return nil, fmt.Errorf("video exceeds %d MiB limit", maxResponsesVideoBytes>>20)
	}
	data, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(clean)
	}
	if err != nil {
		return nil, err
	}
	if len(data) > maxResponsesVideoBytes {
		return nil, fmt.Errorf("video exceeds %d MiB limit", maxResponsesVideoBytes>>20)
	}
	return data, nil
}

func resolveResponsesVideoMime(mediaType, filename string) (string, bool) {
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if strings.HasPrefix(mediaType, "video/") {
		return mediaType, true
	}
	if mediaType != "" && mediaType != "application/octet-stream" {
		return "", false
	}
	inferred := videoMimeTypeFromFilename(filename)
	if inferred == "" {
		return "", false
	}
	return inferred, true
}

func isVideoFilenameOrMime(filename, mediaType string) bool {
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if strings.HasPrefix(mediaType, "video/") {
		return true
	}
	return videoMimeTypeFromFilename(filename) != ""
}

func videoMimeTypeFromFilename(filename string) string {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(filename))) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/x-msvideo"
	default:
		return ""
	}
}

func audioMimeTypeFromFilename(filename string) string {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(filename))) {
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".m4a", ".m4b":
		return "audio/mp4"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".weba":
		return "audio/webm"
	case ".flac":
		return "audio/flac"
	case ".aac":
		return "audio/aac"
	case ".opus":
		return "audio/opus"
	default:
		return ""
	}
}

func videoFilename(filename, mediaType string) string {
	filename = strings.TrimSpace(filename)
	if filename != "" {
		return filepath.Base(filename)
	}
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "video/quicktime":
		return "video.mov"
	case "video/webm":
		return "video.webm"
	case "video/x-matroska":
		return "video.mkv"
	case "video/x-msvideo":
		return "video.avi"
	default:
		return "video.mp4"
	}
}

func jsonRawString(raw common.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	if err := common.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func responsesPartStringOrURL(raw common.RawMessage) string {
	if value := jsonRawString(raw); value != "" {
		return value
	}
	if len(raw) == 0 {
		return ""
	}
	var object struct {
		URL string `json:"url"`
	}
	if err := common.Unmarshal(raw, &object); err != nil {
		return ""
	}
	return strings.TrimSpace(object.URL)
}

func trimUpstreamBody(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if len(trimmed) > 512 {
		return trimmed[:512]
	}
	return trimmed
}
