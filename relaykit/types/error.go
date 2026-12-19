package types

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

type OpenAIError struct {
	Code    any    `json:"code"`
	Message string `json:"message"`
	Type    string `json:"type"`
	// Param names the request field at fault. It is omitted when no field is at
	// fault, matching the project's client error envelope.
	Param    any             `json:"param,omitempty"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

type ClaudeError struct {
	Type    string `json:"type,omitempty"`
	Message string `json:"message,omitempty"`
}

type ErrorType string

const (
	ErrorTypeNewAPIError     ErrorType = "new_api_error"
	ErrorTypeOpenAIError     ErrorType = "openai_error"
	ErrorTypeClaudeError     ErrorType = "claude_error"
	ErrorTypeMidjourneyError ErrorType = "midjourney_error"
	ErrorTypeGeminiError     ErrorType = "gemini_error"
	ErrorTypeRerankError     ErrorType = "rerank_error"
	ErrorTypeUpstreamError   ErrorType = "upstream_error"
)

type ErrorCode string

const (
	ErrorCodeInvalidRequest         ErrorCode = "invalid_request"
	ErrorCodeSensitiveWordsDetected ErrorCode = "sensitive_words_detected"
	ErrorCodeRequestRejected        ErrorCode = "request_rejected"
	ErrorCodeRequestPluginFailed    ErrorCode = "request_plugin_failed"
	ErrorCodeResponseRejected       ErrorCode = "response_rejected"
	ErrorCodeViolationFeeGrokCSAM   ErrorCode = "violation_fee.grok.csam"

	// new api error
	ErrorCodeCountTokenFailed   ErrorCode = "count_token_failed"
	ErrorCodeModelPriceError    ErrorCode = "model_price_error"
	ErrorCodeInvalidApiType     ErrorCode = "invalid_api_type"
	ErrorCodeJsonMarshalFailed  ErrorCode = "json_marshal_failed"
	ErrorCodeDoRequestFailed    ErrorCode = "do_request_failed"
	ErrorCodeGetChannelFailed   ErrorCode = "get_channel_failed"
	ErrorCodeGenRelayInfoFailed ErrorCode = "gen_relay_info_failed"

	// channel error
	ErrorCodeChannelNoAvailableKey        ErrorCode = "channel:no_available_key"
	ErrorCodeChannelParamOverrideInvalid  ErrorCode = "channel:param_override_invalid"
	ErrorCodeChannelHeaderOverrideInvalid ErrorCode = "channel:header_override_invalid"
	ErrorCodeChannelModelMappedError      ErrorCode = "channel:model_mapped_error"
	ErrorCodeChannelAwsClientError        ErrorCode = "channel:aws_client_error"
	ErrorCodeChannelInvalidKey            ErrorCode = "channel:invalid_key"
	ErrorCodeChannelResponseTimeExceeded  ErrorCode = "channel:response_time_exceeded"

	// client request error
	ErrorCodeReadRequestBodyFailed ErrorCode = "read_request_body_failed"
	ErrorCodeConvertRequestFailed  ErrorCode = "convert_request_failed"
	ErrorCodeAccessDenied          ErrorCode = "access_denied"

	// request error
	ErrorCodeBadRequestBody ErrorCode = "bad_request_body"

	// response error
	ErrorCodeReadResponseBodyFailed ErrorCode = "read_response_body_failed"
	ErrorCodeBadResponseStatusCode  ErrorCode = "bad_response_status_code"
	ErrorCodeBadResponse            ErrorCode = "bad_response"
	ErrorCodeBadResponseBody        ErrorCode = "bad_response_body"
	ErrorCodeEmptyResponse          ErrorCode = "empty_response"
	ErrorCodeAwsInvokeError         ErrorCode = "aws_invoke_error"
	ErrorCodeModelNotFound          ErrorCode = "model_not_found"
	ErrorCodePromptBlocked          ErrorCode = "prompt_blocked"

	// sql error
	ErrorCodeQueryDataError  ErrorCode = "query_data_error"
	ErrorCodeUpdateDataError ErrorCode = "update_data_error"

	// quota error
	ErrorCodeInsufficientUserQuota      ErrorCode = "insufficient_user_quota"
	ErrorCodePreConsumeTokenQuotaFailed ErrorCode = "pre_consume_token_quota_failed"
)

type NewAPIError struct {
	Err            error
	RelayError     any
	skipRetry      bool
	recordErrorLog *bool
	errorType      ErrorType
	errorCode      ErrorCode
	upstream       bool
	StatusCode     int
	Metadata       json.RawMessage
	// RetryAfter carries an upstream rate-limit reset hint when the provider
	// supplies one. Callers use it for local cooldown decisions.
	RetryAfter time.Duration
}

// Unwrap enables errors.Is / errors.As to work with NewAPIError by exposing the underlying error.
func (e *NewAPIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *NewAPIError) GetErrorCode() ErrorCode {
	if e == nil {
		return ""
	}
	return e.errorCode
}

func (e *NewAPIError) GetErrorType() ErrorType {
	if e == nil {
		return ""
	}
	return e.errorType
}

func (e *NewAPIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		// fallback message when underlying error is missing
		return string(e.errorCode)
	}
	return e.Err.Error()
}

func (e *NewAPIError) ErrorWithStatusCode() string {
	if e == nil {
		return ""
	}
	msg := e.Error()
	if e.StatusCode == 0 {
		return msg
	}
	if msg == "" {
		return fmt.Sprintf("status_code=%d", e.StatusCode)
	}
	return fmt.Sprintf("status_code=%d, %s", e.StatusCode, msg)
}

// MaskSensitiveError masks the upstream addresses of the channel that produced
// the error in the error text; see kitutil.MaskSensitiveInfo.
func (e *NewAPIError) MaskSensitiveError(upstreamURLs ...string) string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return string(e.errorCode)
	}
	return e.publicMessage(e.Err.Error(), upstreamURLs)
}

func (e *NewAPIError) publicMessage(message string, upstreamURLs []string) string {
	if kitutil.IsNetworkError(e.Err) || kitutil.PublicErrorText(message) != message {
		return kitutil.NetworkErrorMessage
	}
	// Providers can put the address and port in separate metadata fields.
	// WithOpenAIError also includes that metadata in the formatted message.
	if len(e.Metadata) != 0 {
		var detail any
		if kitutil.Unmarshal(e.Metadata, &detail) != nil || containsNetworkErrorDetail(detail) {
			return kitutil.NetworkErrorMessage
		}
	}
	if e.errorCode == ErrorCodeCountTokenFailed {
		return message
	}
	return kitutil.MaskSensitiveInfo(message, upstreamURLs...)
}

func containsNetworkErrorDetail(detail any) bool {
	switch value := detail.(type) {
	case string:
		return kitutil.PublicErrorText(value) != value
	case []any:
		for _, item := range value {
			if containsNetworkErrorDetail(item) {
				return true
			}
		}
	case map[string]any:
		for key, item := range value {
			switch strings.ToLower(key) {
			case "ip", "hostname", "host", "address", "port":
				return true
			}
			if containsNetworkErrorDetail(item) {
				return true
			}
		}
	}
	return false
}

func (e *NewAPIError) MaskSensitiveErrorWithStatusCode(upstreamURLs ...string) string {
	if e == nil {
		return ""
	}
	msg := e.MaskSensitiveError(upstreamURLs...)
	if e.StatusCode == 0 {
		return msg
	}
	if msg == "" {
		return fmt.Sprintf("status_code=%d", e.StatusCode)
	}
	return fmt.Sprintf("status_code=%d, %s", e.StatusCode, msg)
}

func (e *NewAPIError) SetMessage(message string) {
	e.Err = errors.New(message)
}

// ToOpenAIError masks the upstream addresses in the message; pass those of the
// channel that produced the error, or none when no channel did.
func (e *NewAPIError) ToOpenAIError(upstreamURLs ...string) OpenAIError {
	var result OpenAIError
	switch e.errorType {
	case ErrorTypeOpenAIError:
		if openAIError, ok := e.RelayError.(OpenAIError); ok {
			result = openAIError
		}
	case ErrorTypeClaudeError:
		if claudeError, ok := e.RelayError.(ClaudeError); ok {
			result = OpenAIError{
				Message: e.Error(),
				Type:    claudeError.Type,
				Param:   "",
				Code:    e.errorCode,
			}
		}
	default:
		result = OpenAIError{
			Message: e.Error(),
			Type:    string(e.errorType),
			Param:   "",
			Code:    e.errorCode,
		}
	}
	result.Message = e.publicMessage(result.Message, upstreamURLs)
	if result.Message == kitutil.NetworkErrorMessage {
		result.Metadata = nil
		result.Param = ""
	}
	if param, ok := result.Param.(string); ok && kitutil.PublicErrorText(param) != param {
		result.Param = ""
	}
	if kitutil.PublicErrorText(result.Type) != result.Type {
		result.Type = string(ErrorTypeUpstreamError)
	}
	if code := fmt.Sprint(result.Code); kitutil.PublicErrorText(code) != code || containsNetworkErrorDetail(result.Code) {
		result.Code = ErrorCodeBadResponseStatusCode
	}
	if result.Message == "" {
		result.Message = string(e.errorType)
	}
	return result
}

// ToClaudeError masks the upstream addresses like ToOpenAIError.
func (e *NewAPIError) ToClaudeError(upstreamURLs ...string) ClaudeError {
	var result ClaudeError
	switch e.errorType {
	case ErrorTypeOpenAIError:
		if openAIError, ok := e.RelayError.(OpenAIError); ok {
			result = ClaudeError{
				Message: e.Error(),
				Type:    fmt.Sprintf("%v", openAIError.Code),
			}
			if containsNetworkErrorDetail(openAIError.Code) {
				result.Type = string(ErrorTypeUpstreamError)
			}
		}
	case ErrorTypeClaudeError:
		if claudeError, ok := e.RelayError.(ClaudeError); ok {
			result = claudeError
		}
	default:
		result = ClaudeError{
			Message: e.Error(),
			Type:    string(e.errorType),
		}
	}
	result.Message = e.publicMessage(result.Message, upstreamURLs)
	if kitutil.PublicErrorText(result.Type) != result.Type {
		result.Type = string(ErrorTypeUpstreamError)
	}
	if result.Message == "" {
		result.Message = string(e.errorType)
	}
	return result
}

// UpstreamFailureMessage is the only text a caller sees when a channel failed.
// Whatever the upstream said (provider names, quota numbers, echoed request
// data, internal hostnames) stays in the gateway log.
const UpstreamFailureMessage = "upstream service error"

// ClientErrorCodeUpstream travels with every channel-sourced failure.
const ClientErrorCodeUpstream ErrorCode = "upstream_error"

// The error envelopes of the three protocols this gateway speaks. Every
// response sent for a failed request is built from one of them, so a caller can
// parse it with the SDK of the protocol it used.
type OpenAIErrorResponse struct {
	Error OpenAIError `json:"error"`
}

type ClaudeErrorResponse struct {
	Type  string      `json:"type"`
	Error ClaudeError `json:"error"`
}

type GeminiError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

type GeminiErrorResponse struct {
	Error GeminiError `json:"error"`
}

// ResponsesErrorEvent is the flat error event the Responses API sends inside a
// stream: no envelope, and a sequence number the client checks for ordering.
type ResponsesErrorEvent struct {
	Type           string `json:"type"`
	Code           string `json:"code"`
	Message        string `json:"message"`
	Param          any    `json:"param"`
	SequenceNumber int    `json:"sequence_number"`
}

// RelayFormatForPath picks the protocol from the request path, for failures
// raised before the request reaches the relay (auth, quota, rate limits).
func RelayFormatForPath(path string) RelayFormat {
	switch {
	case strings.HasPrefix(path, "/v1/messages"):
		return RelayFormatClaude
	case strings.HasPrefix(path, "/v1beta/"):
		return RelayFormatGemini
	default:
		return RelayFormatOpenAI
	}
}

// IsUpstreamFailure reports whether the error was produced by a channel rather
// than by this gateway. Callers use it to decide whether the message may be
// shown to the requester verbatim.
func (e *NewAPIError) IsUpstreamFailure() bool {
	if e == nil {
		return false
	}
	if e.upstream {
		return true
	}
	// Transport failures are upstream failures even when no body was parsed.
	return kitutil.IsNetworkError(e.Err)
}

// ErrOptionWithUpstreamFailure marks the error as produced by a channel. Set it
// wherever an upstream response body or status is converted into an error.
func ErrOptionWithUpstreamFailure() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.upstream = true
	}
}

// ClientStatusCode is the status code safe to send to the caller. Client-caused
// upstream failures keep their 4xx status so protocol clients can display the
// sanitized error instead of treating every rejected request as a server fault.
func (e *NewAPIError) ClientStatusCode() int {
	if e == nil || e.StatusCode == 0 {
		return http.StatusInternalServerError
	}
	if e.errorCode == ErrorCodeModelNotFound {
		return http.StatusNotFound
	}
	if e.IsUpstreamFailure() && e.StatusCode >= http.StatusInternalServerError {
		return http.StatusInternalServerError
	}
	return e.StatusCode
}

// ClientMessage is the only text the caller sees: everything the upstream said
// is replaced by one stable sentence, while our own errors keep their message.
func (e *NewAPIError) ClientMessage(requestID string, upstreamURLs ...string) string {
	message := UpstreamFailureMessage
	if !e.IsUpstreamFailure() {
		message = e.MaskSensitiveError(upstreamURLs...)
	}
	if message == "" {
		message = string(e.errorCode)
	}
	if message == "" {
		message = UpstreamFailureMessage
	}
	if requestID == "" {
		return message
	}
	// The relay appends the request id to the internal message before writing
	// the response; keep that from being added twice.
	suffix := " (request id: " + requestID + ")"
	if strings.HasSuffix(message, suffix) {
		return message
	}
	return message + suffix
}

// ClientErrorStatus is the status the payload reports as the failure's code. It
// is the channel's own status for an upstream failure and our status otherwise.
//
// The status line uses the same client-safe value, while the message remains
// sanitized so provider details never reach the caller.
func (e *NewAPIError) ClientErrorStatus() int {
	if e != nil && e.IsUpstreamFailure() && e.StatusCode >= 400 && e.StatusCode <= 599 {
		return e.StatusCode
	}
	return e.ClientStatusCode()
}

// ClientErrorCode is the machine-readable code that accompanies the message, or
// empty when the failure has none: the caller then sees a null code.
func (e *NewAPIError) ClientErrorCode() string {
	if e == nil {
		return ""
	}
	if e.IsUpstreamFailure() {
		if e.StatusCode >= 400 && e.StatusCode <= 599 {
			return strconv.Itoa(e.StatusCode)
		}
		return string(ClientErrorCodeUpstream)
	}
	return string(e.errorCode)
}

// ClientOpenAIError is the OpenAI-shaped error object for the caller.
func (e *NewAPIError) ClientOpenAIError(requestID string, upstreamURLs ...string) OpenAIError {
	var code any
	if value := e.ClientErrorCode(); value != "" {
		code = value
	}
	return OpenAIError{
		Message: e.ClientMessage(requestID, upstreamURLs...),
		Type:    string(ErrorTypeNewAPIError),
		Code:    code,
	}
}

// ClientClaudeError is the Anthropic-shaped error object for the caller.
func (e *NewAPIError) ClientClaudeError(requestID string, upstreamURLs ...string) ClaudeError {
	return ClaudeError{
		Type:    claudeClientErrorType(e.ClientStatusCode()),
		Message: e.ClientMessage(requestID, upstreamURLs...),
	}
}

// ClientGeminiError is the Google-shaped error object for the caller.
func (e *NewAPIError) ClientGeminiError(requestID string, upstreamURLs ...string) GeminiError {
	// Gemini has no separate type: code and status are the classification, and
	// its clients require the two to agree.
	status := e.ClientErrorStatus()
	return GeminiError{
		Code:    status,
		Message: e.ClientMessage(requestID, upstreamURLs...),
		Status:  geminiClientErrorStatus(status),
	}
}

// ClientErrorBody is the protocol-shaped body for a failed request.
func (e *NewAPIError) ClientErrorBody(format RelayFormat, requestID string, upstreamURLs ...string) any {
	switch format {
	case RelayFormatClaude:
		return ClaudeErrorResponse{Type: "error", Error: e.ClientClaudeError(requestID, upstreamURLs...)}
	case RelayFormatGemini:
		return GeminiErrorResponse{Error: e.ClientGeminiError(requestID, upstreamURLs...)}
	default:
		return OpenAIErrorResponse{Error: e.ClientOpenAIError(requestID, upstreamURLs...)}
	}
}

// ClientStreamErrorBody is the payload for a failure raised after the stream
// started. The Responses API has no envelope on the wire there: it sends a flat
// error event and closes the stream.
func (e *NewAPIError) ClientStreamErrorBody(format RelayFormat, requestID string, sequence int, upstreamURLs ...string) any {
	switch format {
	case RelayFormatOpenAIResponses, RelayFormatOpenAIResponsesCompaction:
		return ResponsesErrorEvent{
			Type:           "error",
			Code:           e.ClientErrorCode(),
			Message:        e.ClientMessage(requestID, upstreamURLs...),
			Param:          nil,
			SequenceNumber: sequence,
		}
	default:
		return e.ClientErrorBody(format, requestID, upstreamURLs...)
	}
}

// claudeClientErrorType maps a status to one of Anthropic's error types.
func claudeClientErrorType(status int) string {
	switch {
	case status == http.StatusUnauthorized:
		return "authentication_error"
	case status == http.StatusForbidden:
		return "permission_error"
	case status == http.StatusNotFound:
		return "not_found_error"
	case status == http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case status == http.StatusServiceUnavailable:
		return "overloaded_error"
	case status >= http.StatusInternalServerError:
		return "api_error"
	case status >= http.StatusBadRequest:
		return "invalid_request_error"
	default:
		return "api_error"
	}
}

// geminiClientErrorStatus maps a status to a google.rpc.Code name.
func geminiClientErrorStatus(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusConflict:
		return "ABORTED"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusGatewayTimeout:
		return "DEADLINE_EXCEEDED"
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return "UNAVAILABLE"
	}
	switch {
	case status >= http.StatusInternalServerError:
		return "INTERNAL"
	case status >= http.StatusBadRequest:
		return "INVALID_ARGUMENT"
	default:
		return "UNKNOWN"
	}
}

type NewAPIErrorOptions func(*NewAPIError)

func NewError(err error, errorCode ErrorCode, ops ...NewAPIErrorOptions) *NewAPIError {
	var newErr *NewAPIError
	// 保留深层传递的 new err
	if errors.As(err, &newErr) {
		for _, op := range ops {
			op(newErr)
		}
		return newErr
	}
	e := &NewAPIError{
		Err:        err,
		RelayError: nil,
		errorType:  ErrorTypeNewAPIError,
		StatusCode: http.StatusInternalServerError,
		errorCode:  errorCode,
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func NewOpenAIError(err error, errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	var newErr *NewAPIError
	// 保留深层传递的 new err
	if errors.As(err, &newErr) {
		if newErr.RelayError == nil {
			openaiError := OpenAIError{
				Message: newErr.Error(),
				Type:    string(errorCode),
				Code:    errorCode,
			}
			newErr.RelayError = openaiError
		}
		for _, op := range ops {
			op(newErr)
		}
		return newErr
	}
	openaiError := OpenAIError{
		Message: err.Error(),
		Type:    string(errorCode),
		Code:    errorCode,
	}
	return WithOpenAIError(openaiError, statusCode, ops...)
}

func InitOpenAIError(errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	openaiError := OpenAIError{
		Type: string(errorCode),
		Code: errorCode,
	}
	return WithOpenAIError(openaiError, statusCode, ops...)
}

func NewErrorWithStatusCode(err error, errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	e := &NewAPIError{
		Err: err,
		RelayError: OpenAIError{
			Message: err.Error(),
			Type:    string(errorCode),
		},
		errorType:  ErrorTypeNewAPIError,
		StatusCode: statusCode,
		errorCode:  errorCode,
	}
	for _, op := range ops {
		op(e)
	}

	return e
}

func WithOpenAIError(openAIError OpenAIError, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	code, ok := openAIError.Code.(string)
	if !ok {
		if openAIError.Code != nil {
			code = fmt.Sprintf("%v", openAIError.Code)
		} else {
			code = "unknown_error"
		}
	}
	if openAIError.Type == "" {
		openAIError.Type = "upstream_error"
	}
	e := &NewAPIError{
		RelayError: openAIError,
		errorType:  ErrorTypeOpenAIError,
		StatusCode: statusCode,
		Err:        errors.New(openAIError.Message),
		errorCode:  ErrorCode(code),
	}
	// OpenRouter
	if len(openAIError.Metadata) > 0 {
		openAIError.Message = fmt.Sprintf("%s (%s)", openAIError.Message, openAIError.Metadata)
		e.Metadata = openAIError.Metadata
		e.RelayError = openAIError
		e.Err = errors.New(openAIError.Message)
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func WithClaudeError(claudeError ClaudeError, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	if claudeError.Type == "" {
		claudeError.Type = "upstream_error"
	}
	e := &NewAPIError{
		RelayError: claudeError,
		errorType:  ErrorTypeClaudeError,
		StatusCode: statusCode,
		Err:        errors.New(claudeError.Message),
		errorCode:  ErrorCode(claudeError.Type),
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func IsChannelError(err *NewAPIError) bool {
	if err == nil {
		return false
	}
	return strings.HasPrefix(string(err.errorCode), "channel:")
}

func IsSkipRetryError(err *NewAPIError) bool {
	if err == nil {
		return false
	}

	return err.skipRetry
}

func ErrOptionWithSkipRetry() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.skipRetry = true
	}
}

func ErrOptionWithNoRecordErrorLog() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.recordErrorLog = kitutil.GetPointer(false)
	}
}

func ErrOptionWithStatusCode(statusCode int) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.StatusCode = statusCode
	}
}

func ErrOptionWithHideErrMsg(replaceStr string) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		if kitutil.Debug.Load() {
			fmt.Printf("ErrOptionWithHideErrMsg: %s, origin error: %s", replaceStr, e.Err)
		}
		e.Err = errors.New(replaceStr)
	}
}

func IsRecordErrorLog(e *NewAPIError) bool {
	if e == nil {
		return false
	}
	if e.recordErrorLog == nil {
		// default to true if not set
		return true
	}
	return *e.recordErrorLog
}
