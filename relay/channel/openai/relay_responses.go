package openai

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := responsesResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	info.ObserveResponseModel(responsesResponse.Model)
	responseBody = rewriteSGLangResponsesCreatedAt(info, responseBody, "created_at", responsesResponse.CreatedAt)

	// 写入新的 response body
	service.IOCopyBytesGracefully(c, resp, responseBody)

	// compute usage
	usage := &dto.Usage{}
	service.ApplyResponsesUsage(usage, responsesResponse.Usage)
	// Count actual tool invocations from Output (not tool declarations).
	for _, output := range responsesResponse.Output {
		switch output.Type {
		case dto.BuildInCallWebSearchCall:
			info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
		case dto.BuildInCallFileSearchCall:
			info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
		case dto.BuildInCallFunctionCall:
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, output.Name)
		}
	}
	info.ApplyVendorToolUsage(responseBody)

	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	for i := range responsesResponse.Output {
		imageCounter.Observe(&responsesResponse.Output[i], &i)
	}
	imageCounter.Commit(info)

	return usage, nil
}

// OaiResponsesBufferedStreamHandler serves a non-streaming Responses client
// from an upstream that requires streaming, such as the Codex backend.
func OaiResponsesBufferedStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	defer service.CloseResponseBodyGracefully(resp)

	info.StreamStatus = relaycommon.NewStreamStatus()
	accumulator := relayconvert.NewResponsesBufferedAccumulator()
	usageAccumulator := service.NewResponsesUsageAccumulator(info)
	var finalResponse *dto.OpenAIResponsesResponse
	var streamErr *types.NewAPIError

	scanner := helper.NewStreamScanner(resp.Body)
	scanner.Split(bufio.ScanLines)
	for scanner.Scan() {
		line := scanner.Text()
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}

		var streamResp dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResp); err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			break
		}
		if streamResp.Type == "error" {
			var errorEvent struct {
				Error *types.OpenAIError `json:"error"`
			}
			if err := common.UnmarshalJsonStr(data, &errorEvent); err == nil && errorEvent.Error != nil {
				streamErr = types.WithOpenAIError(*errorEvent.Error, http.StatusServiceUnavailable)
				break
			}
		}
		usageAccumulator.Observe(&streamResp, common.StringToByteSlice(data))
		accumulator.ProcessEvent(&streamResp)

		switch streamResp.Type {
		case "response.completed", "response.done", "response.incomplete":
			finalResponse = streamResp.Response
			if finalResponse == nil {
				finalResponse = &dto.OpenAIResponsesResponse{}
			}
			if streamResp.Type == "response.incomplete" && len(finalResponse.Status) == 0 {
				finalResponse.Status = []byte(`"incomplete"`)
			}
		case "response.error", "response.failed", "error":
			if streamResp.Response != nil {
				if oaiErr := streamResp.Response.GetOpenAIError(); oaiErr != nil && oaiErr.Type != "" {
					streamErr = types.WithOpenAIError(*oaiErr, http.StatusInternalServerError)
					break
				}
			}
			streamErr = types.NewOpenAIError(
				fmt.Errorf("responses stream error: %s", streamResp.Type),
				types.ErrorCodeBadResponse,
				http.StatusInternalServerError,
			)
		}
		if streamErr != nil || finalResponse != nil {
			break
		}
	}
	if streamErr != nil {
		return nil, streamErr
	}
	if err := scanner.Err(); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	if finalResponse == nil {
		finalResponse = &dto.OpenAIResponsesResponse{
			ID:        helper.GetResponseID(c),
			CreatedAt: dto.IntValue(time.Now().Unix()),
			Model:     info.UpstreamModelName,
			Status:    []byte(`"completed"`),
		}
	}
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	accumulator.SupplementResponseOutput(finalResponse)
	usage := usageAccumulator.Finish()
	finalResponse.Usage = usage

	responseBody, err := common.Marshal(finalResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}
	service.IOCopyBytesGracefully(c, resp, responseBody)
	return usage, nil
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid response or response body"))
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	accumulator := service.NewResponsesUsageAccumulator(info)
	type bufferedResponseEvent struct {
		response dto.ResponsesStreamResponse
		data     string
	}
	var (
		buffered   []bufferedResponseEvent
		wroteEvent bool
		streamErr  *types.NewAPIError
	)
	retryBeforeOutput := info.GetChannelType() == constant.ChannelTypeCodex || info.GetChannelType() == constant.ChannelTypeAccountPool
	flushBuffered := func() error {
		for _, event := range buffered {
			if err := helper.ResponseChunkData(c, event.response, event.data); err != nil {
				return err
			}
			wroteEvent = true
		}
		buffered = nil
		return nil
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {

		// 检查当前数据是否包含 completed 状态和 usage 信息
		var streamResponse dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal stream response: %s", err.Error()))
			sr.Error(err)
			return
		}
		if streamResponse.Response != nil {
			data = string(rewriteSGLangResponsesCreatedAt(info, []byte(data), "response.created_at", streamResponse.Response.CreatedAt))
		}
		accumulator.Observe(&streamResponse, common.StringToByteSlice(data))
		switch streamResponse.Type {
		case "response.created", "response.in_progress", "response.queued", "response.metadata":
			if retryBeforeOutput {
				buffered = append(buffered, bufferedResponseEvent{response: streamResponse, data: data})
				return
			}
		}
		if streamResponse.Type == "error" || streamResponse.Type == "response.failed" || streamResponse.Type == "response.error" {
			message := streamResponse.Message
			code := streamResponse.Code
			errorType := ""
			if streamResponse.Response != nil {
				if oaiErr := streamResponse.Response.GetOpenAIError(); oaiErr != nil {
					if oaiErr.Message != "" {
						message = oaiErr.Message
					}
					if oaiErr.Code != nil {
						code = fmt.Sprint(oaiErr.Code)
					}
					errorType = oaiErr.Type
				}
			}
			if message == "" && code == "" {
				var errorEvent struct {
					Error *types.OpenAIError `json:"error"`
				}
				if err := common.UnmarshalJsonStr(data, &errorEvent); err == nil && errorEvent.Error != nil {
					message = errorEvent.Error.Message
					if errorEvent.Error.Code != nil {
						code = fmt.Sprint(errorEvent.Error.Code)
					}
					errorType = errorEvent.Error.Type
				}
			}
			if message == "" {
				message = "responses stream error: " + streamResponse.Type
			}
			streamErr = types.WithOpenAIError(types.OpenAIError{
				Message: message,
				Type:    errorType,
				Code:    code,
			}, http.StatusServiceUnavailable)
			if !retryBeforeOutput || wroteEvent {
				if err := helper.ResponseChunkData(c, streamResponse, data); err != nil {
					sr.Stop(err)
					return
				}
				wroteEvent = true
			}
			sr.Stop(types.WithOpenAIError(types.OpenAIError{
				Message: types.UpstreamFailureMessage,
				Type:    errorType,
				Code:    code,
			}, http.StatusServiceUnavailable))
			return
		}
		if retryBeforeOutput && !wroteEvent {
			if err := flushBuffered(); err != nil {
				sr.Stop(err)
				return
			}
		}
		if err := helper.ResponseChunkData(c, streamResponse, data); err != nil {
			sr.Stop(err)
			return
		}
		wroteEvent = true
		if (streamResponse.Type == "response.completed" || streamResponse.Type == "response.done") &&
			streamResponse.Response != nil && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted) {
			sr.Done()
		}
	})

	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, info.StreamStatus)
	info.StreamStatus.RequireTerminal()
	if retryBeforeOutput && streamErr != nil && !wroteEvent {
		return nil, streamErr
	}
	if retryBeforeOutput && !wroteEvent && streamErr == nil &&
		info.StreamStatus.EndReason == relaycommon.StreamEndReasonEOF && !info.StreamStatus.HasErrors() {
		return nil, types.NewError(fmt.Errorf("upstream stream ended before response output"), types.ErrorCodeBadResponse)
	}
	return accumulator.Finish(), nil
}

func rewriteSGLangResponsesCreatedAt(info *relaycommon.RelayInfo, payload []byte, path string, createdAt dto.IntValue) []byte {
	if info.GetChannelType() != constant.ChannelTypeSGLang {
		return payload
	}
	if !ojson.GetBytes(payload, path).Exists() {
		return payload
	}
	patched, err := ojson.SetBytes(payload, path, int(createdAt))
	if err != nil {
		return payload
	}
	return patched
}
