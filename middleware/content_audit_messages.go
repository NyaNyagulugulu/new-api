package middleware

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	contentAuditMessageFileLimit = 16 << 20
	contentAuditMessageTextLimit = 256 << 10
	contentAuditMessageLimit     = 400
)

func contentAuditExtractMessages(baseDir string, entry *model.ContentAuditLog, includeFirstUser bool) []model.ContentAuditMessageInput {
	messages := make([]model.ContentAuditMessageInput, 0)
	if entry.WebSocketFile != "" {
		messages = append(messages, contentAuditWebSocketMessages(contentAuditMessagePath(baseDir, entry.WebSocketFile))...)
	} else {
		if entry.RequestFile != "" {
			messages = append(messages, contentAuditRequestMessages(entry.Kind, entry.RequestContentType, contentAuditMessagePath(baseDir, entry.RequestFile), includeFirstUser)...)
		}
		if entry.ResponseFile != "" {
			messages = append(messages, contentAuditResponseMessages(entry.Kind, entry.ResponseContentType, contentAuditMessagePath(baseDir, entry.ResponseFile))...)
		}
	}
	return contentAuditNormalizeMessages(messages)
}

func contentAuditMessagePath(baseDir, relativePath string) string {
	fullPath, err := contentAuditFullPath(baseDir, relativePath)
	if err != nil {
		return ""
	}
	return fullPath
}

func contentAuditReadMessageFile(path string) []byte {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, contentAuditMessageFileLimit))
	if err != nil {
		return nil
	}
	return data
}

func contentAuditRequestMessages(kind, contentType, path string, includeFirstUser bool) []model.ContentAuditMessageInput {
	if mediaType, params, err := mime.ParseMediaType(contentType); err == nil &&
		mediaType == "multipart/form-data" && params["boundary"] != "" {
		data := contentAuditReadMessageFile(path)
		if len(data) == 0 {
			return nil
		}
		return contentAuditMultipartMessages(data, params["boundary"])
	}
	if !isTextualContentType(contentType) {
		return nil
	}
	data := contentAuditReadMessageFile(path)
	if len(data) == 0 {
		return nil
	}
	var payload any
	if err := common.Unmarshal(data, &payload); err != nil {
		return []model.ContentAuditMessageInput{{
			Role: "user",
			Body: contentAuditLimitText(string(data)),
		}}
	}
	record, ok := payload.(map[string]any)
	if !ok {
		return []model.ContentAuditMessageInput{{
			Role: "user",
			Body: contentAuditLimitText(string(data)),
		}}
	}
	return contentAuditRequestRecord(record, kind, includeFirstUser)
}

func contentAuditMultipartMessages(data []byte, boundary string) []model.ContentAuditMessageInput {
	reader := multipart.NewReader(bytes.NewReader(data), boundary)
	messages := make([]model.ContentAuditMessageInput, 0)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		if part.FileName() != "" {
			_ = part.Close()
			continue
		}
		content, readErr := io.ReadAll(io.LimitReader(part, contentAuditMessageTextLimit))
		_ = part.Close()
		if readErr != nil || len(content) == 0 {
			continue
		}
		messages = append(messages, model.ContentAuditMessageInput{
			Role: "user",
			Name: part.FormName(),
			Body: contentAuditLimitText(string(content)),
		})
	}
	return messages
}

func contentAuditRequestRecord(record map[string]any, kind string, includeFirstUser bool) []model.ContentAuditMessageInput {
	if rawMessages, ok := record["messages"].([]any); ok {
		return contentAuditNewTurn(contentAuditMessagesFromArray(rawMessages, "user"), includeFirstUser)
	}
	if input, exists := record["input"]; exists {
		return contentAuditNewTurn(contentAuditInputMessages(input), includeFirstUser)
	}
	if contents, ok := record["contents"].([]any); ok {
		return contentAuditNewTurn(contentAuditMessagesFromArray(contents, "user"), includeFirstUser)
	}
	messages := make([]model.ContentAuditMessageInput, 0)
	if instructions, exists := record["instructions"]; exists {
		if message, ok := contentAuditMessageFromValue(instructions, "developer"); ok {
			messages = append(messages, message)
		}
	}
	if system, exists := record["system"]; exists {
		if message, ok := contentAuditMessageFromValue(system, "system"); ok {
			messages = append(messages, message)
		}
	}
	for _, key := range []string{"prompt", "text", "content"} {
		if value, exists := record[key]; exists {
			if message, ok := contentAuditMessageFromValue(value, "user"); ok {
				messages = append(messages, message)
			}
		}
	}
	if len(messages) == 0 && kind != "" {
		if body := contentAuditFlattenJSONText(record, 0); body != "" {
			messages = append(messages, model.ContentAuditMessageInput{
				Role: "user",
				Body: body,
			})
		}
	}
	return messages
}

func contentAuditInputMessages(input any) []model.ContentAuditMessageInput {
	switch value := input.(type) {
	case string:
		if strings.TrimSpace(value) == "" {
			return nil
		}
		return []model.ContentAuditMessageInput{{
			Role: "user",
			Body: contentAuditLimitText(value),
		}}
	case []any:
		return contentAuditMessagesFromArray(value, "user")
	case map[string]any:
		if message, ok := contentAuditMessageFromValue(value, "user"); ok {
			return []model.ContentAuditMessageInput{message}
		}
	}
	return nil
}

func contentAuditMessagesFromArray(values []any, fallbackRole string) []model.ContentAuditMessageInput {
	messages := make([]model.ContentAuditMessageInput, 0, len(values))
	for _, value := range values {
		if message, ok := contentAuditMessageFromValue(value, fallbackRole); ok {
			messages = append(messages, message)
		}
		if record, ok := value.(map[string]any); ok {
			messages = append(messages, contentAuditToolMessagesFromRecord(record)...)
		}
	}
	return messages
}

func contentAuditNewTurn(messages []model.ContentAuditMessageInput, includeFirstUser bool) []model.ContentAuditMessageInput {
	lastUser := -1
	userCount := 0
	for index, message := range messages {
		if message.Role != "user" {
			continue
		}
		lastUser = index
		userCount++
	}
	if lastUser < 0 || userCount == 1 {
		return messages
	}
	turn := append([]model.ContentAuditMessageInput(nil), messages[lastUser:]...)
	if !includeFirstUser {
		return turn
	}
	for index := 0; index < lastUser; index++ {
		message := messages[index]
		if message.Role == "user" && contentAuditIsMeaningfulTitleText(message.Body) {
			return append([]model.ContentAuditMessageInput{message}, turn...)
		}
	}
	return turn
}

func contentAuditMessageFromValue(value any, fallbackRole string) (model.ContentAuditMessageInput, bool) {
	if text, ok := value.(string); ok {
		text = contentAuditLimitText(text)
		if text == "" {
			return model.ContentAuditMessageInput{}, false
		}
		return model.ContentAuditMessageInput{
			Role: contentAuditNormalizeRole(fallbackRole),
			Body: text,
		}, true
	}
	record, ok := value.(map[string]any)
	if !ok {
		return model.ContentAuditMessageInput{}, false
	}
	role := contentAuditNormalizeRole(contentAuditString(record["role"]))
	if role == "" {
		role = contentAuditNormalizeRole(fallbackRole)
	}
	name := contentAuditString(record["name"])
	body := contentAuditContentText(record["content"])
	if body == "" {
		body = contentAuditContentText(record["parts"])
	}
	if body == "" {
		body = contentAuditContentText(record["input"])
	}
	if body == "" {
		body = contentAuditString(record["text"])
	}
	if body == "" {
		body = contentAuditString(record["output"])
	}
	if body == "" {
		body = contentAuditString(record["result"])
	}
	if body == "" {
		body = contentAuditString(record["arguments"])
	}
	reasoning := contentAuditString(record["reasoning_content"])
	if reasoning == "" {
		reasoning = contentAuditString(record["reasoning"])
	}
	if reasoning == "" {
		reasoning = contentAuditString(record["thinking"])
	}
	if reasoning == "" {
		reasoning = contentAuditString(record["thought"])
	}
	if functionRecord, ok := record["function"].(map[string]any); ok {
		if name == "" {
			name = contentAuditString(functionRecord["name"])
		}
		if body == "" {
			body = contentAuditString(functionRecord["arguments"])
		}
	}
	switch strings.ToLower(contentAuditString(record["type"])) {
	case "function_call", "tool_use", "tool_call":
		if role == "" {
			role = "tool"
		}
		if body == "" {
			body = contentAuditString(record["arguments"])
		}
	case "function_call_output", "tool_result", "function_response", "tool_response":
		if role == "" {
			role = "tool"
		}
		if body == "" {
			body = contentAuditString(record["output"])
		}
	}
	body = contentAuditLimitText(body)
	reasoning = contentAuditLimitText(reasoning)
	if body == "" && reasoning == "" {
		return model.ContentAuditMessageInput{}, false
	}
	if role == "" {
		role = "user"
	}
	return model.ContentAuditMessageInput{
		Role:      role,
		Name:      contentAuditLimitName(name),
		Body:      body,
		Reasoning: reasoning,
	}, true
}

func contentAuditToolMessagesFromRecord(record map[string]any) []model.ContentAuditMessageInput {
	toolCalls, ok := record["tool_calls"].([]any)
	if !ok {
		return nil
	}
	messages := make([]model.ContentAuditMessageInput, 0, len(toolCalls))
	for _, item := range toolCalls {
		tool, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := contentAuditString(tool["name"])
		arguments := contentAuditString(tool["arguments"])
		if functionRecord, ok := tool["function"].(map[string]any); ok {
			if name == "" {
				name = contentAuditString(functionRecord["name"])
			}
			if arguments == "" {
				arguments = contentAuditString(functionRecord["arguments"])
			}
		}
		if name == "" && arguments == "" {
			continue
		}
		messages = append(messages, model.ContentAuditMessageInput{
			Role: "tool",
			Name: contentAuditLimitName(name),
			Body: contentAuditLimitText(arguments),
		})
	}
	return messages
}

func contentAuditIsMeaningfulTitleText(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{
		"<system-reminder",
		"background subagent",
		"agent tasks sent a message",
		"time sampled while preparing",
		"the working directory changed",
		"this is an automatically generated checkpoint",
		"the following information describes your current session",
		"a skill is a reusable set",
		"browser time zone for this request",
		"generate a summary of our previous conversation history",
		"you are an ai agent",
		"[tool:",
		"chunk id:",
		"wall time:",
		"process exited with code",
		"exit code:",
		"original token count",
		"> task",
		"build successful",
		"output:",
	} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return false
	}
	if strings.Contains(lower, "<system_reminder") || strings.Contains(lower, "<system-reminder") {
		return false
	}
	if strings.Count(trimmed, "\"") > 8 {
		return false
	}
	return true
}

func contentAuditContentText(value any) string {
	switch content := value.(type) {
	case nil:
		return ""
	case string:
		trimmed := strings.TrimSpace(content)
		if strings.HasPrefix(trimmed, "data:") {
			return ""
		}
		return contentAuditLimitText(content)
	case []any:
		parts := make([]string, 0, len(content))
		for _, part := range content {
			if text := contentAuditContentText(part); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		switch strings.ToLower(contentAuditString(content["type"])) {
		case "image_url", "input_image", "input_audio", "audio", "inline_data", "inlinedata",
			"file", "input_file", "file_data", "image":
			return ""
		case "tool_use", "function_call", "tool_call":
			name := contentAuditString(content["name"])
			arguments := contentAuditString(content["arguments"])
			if functionRecord, ok := content["function"].(map[string]any); ok {
				if name == "" {
					name = contentAuditString(functionRecord["name"])
				}
				if arguments == "" {
					arguments = contentAuditString(functionRecord["arguments"])
				}
			}
			return strings.TrimSpace(fmt.Sprintf("[tool: %s]\n%s", name, arguments))
		case "tool_result", "function_call_output", "function_response", "tool_response":
			return contentAuditContentText(content["output"])
		}
		for _, key := range []string{"text", "content", "output", "result", "value", "arguments"} {
			if nested, exists := content[key]; exists {
				if text := contentAuditContentText(nested); text != "" {
					return text
				}
			}
		}
		return contentAuditFlattenJSONText(content, 1)
	default:
		return fmt.Sprint(content)
	}
}

func contentAuditFlattenJSONText(value any, depth int) string {
	if depth > 8 {
		return ""
	}
	switch content := value.(type) {
	case nil:
		return ""
	case string:
		trimmed := strings.TrimSpace(content)
		if strings.HasPrefix(trimmed, "data:") {
			return ""
		}
		return contentAuditLimitText(content)
	case []any:
		parts := make([]string, 0, len(content))
		for _, item := range content {
			if text := contentAuditFlattenJSONText(item, depth+1); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		parts := make([]string, 0, len(content))
		for key, item := range content {
			switch strings.ToLower(key) {
			case "data", "b64_json", "base64", "embedding", "image_url", "audio", "file_data":
				continue
			}
			if text := contentAuditFlattenJSONText(item, depth+1); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return fmt.Sprint(content)
	}
}

func contentAuditResponseMessages(kind, contentType, path string) []model.ContentAuditMessageInput {
	if !isTextualContentType(contentType) {
		return nil
	}
	data := contentAuditReadMessageFile(path)
	if len(data) == 0 {
		return nil
	}
	text := string(data)
	if contentAuditLooksLikeSSE(contentType, text) {
		return contentAuditStreamMessages(text)
	}
	var payload any
	if err := common.Unmarshal(data, &payload); err != nil {
		return []model.ContentAuditMessageInput{{
			Role: "assistant",
			Body: contentAuditLimitText(text),
		}}
	}
	record, ok := payload.(map[string]any)
	if !ok {
		return []model.ContentAuditMessageInput{{
			Role: "assistant",
			Body: contentAuditLimitText(text),
		}}
	}
	return contentAuditResponseRecord(record, kind)
}

func contentAuditLooksLikeSSE(contentType, text string) bool {
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		return true
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		return strings.HasPrefix(trimmed, "data:") || strings.HasPrefix(trimmed, "event:")
	}
	return false
}

type contentAuditStreamAccumulator struct {
	text      strings.Builder
	reasoning strings.Builder
	finalText string
	errorText string
	tools     map[string]*model.ContentAuditMessageInput
}

func newContentAuditStreamAccumulator() *contentAuditStreamAccumulator {
	return &contentAuditStreamAccumulator{tools: make(map[string]*model.ContentAuditMessageInput)}
}

func contentAuditStreamMessages(text string) []model.ContentAuditMessageInput {
	accumulator := newContentAuditStreamAccumulator()
	buffer := make([]string, 0)
	flush := func() {
		if len(buffer) == 0 {
			return
		}
		data := strings.Join(buffer, "\n")
		buffer = buffer[:0]
		if data == "" || strings.TrimSpace(data) == "[DONE]" {
			return
		}
		var payload any
		if err := common.Unmarshal([]byte(data), &payload); err == nil {
			contentAuditConsumeStreamEvent(accumulator, payload)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "data:") {
			buffer = append(buffer, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	flush()

	messages := make([]model.ContentAuditMessageInput, 0)
	if accumulator.errorText != "" {
		messages = append(messages, model.ContentAuditMessageInput{
			Role: "error",
			Body: contentAuditLimitText(accumulator.errorText),
		})
	}
	body := accumulator.finalText
	if body == "" {
		body = accumulator.text.String()
	}
	reasoning := accumulator.reasoning.String()
	if body != "" || reasoning != "" {
		messages = append(messages, model.ContentAuditMessageInput{
			Role:      "assistant",
			Body:      contentAuditLimitText(body),
			Reasoning: contentAuditLimitText(reasoning),
		})
	}
	for _, tool := range accumulator.tools {
		if tool.Body == "" && tool.Name == "" {
			continue
		}
		messages = append(messages, model.ContentAuditMessageInput{
			Role: "tool",
			Name: contentAuditLimitName(tool.Name),
			Body: contentAuditLimitText(tool.Body),
		})
	}
	return messages
}

func contentAuditConsumeStreamEvent(accumulator *contentAuditStreamAccumulator, payload any) {
	record, ok := payload.(map[string]any)
	if !ok {
		if text, ok := payload.(string); ok {
			accumulator.text.WriteString(text)
		}
		return
	}
	if errorText := contentAuditErrorMessage(record["error"]); errorText != "" {
		accumulator.errorText = errorText
		return
	}
	if choices, ok := record["choices"].([]any); ok {
		for _, item := range choices {
			choice, ok := item.(map[string]any)
			if !ok {
				continue
			}
			message := choice["message"]
			if message == nil {
				message = choice["delta"]
			}
			messageRecord, ok := message.(map[string]any)
			if !ok {
				continue
			}
			accumulator.text.WriteString(contentAuditContentText(messageRecord["content"]))
			accumulator.reasoning.WriteString(contentAuditString(messageRecord["reasoning_content"]))
			accumulator.reasoning.WriteString(contentAuditString(messageRecord["reasoning"]))
			if toolCalls, ok := messageRecord["tool_calls"].([]any); ok {
				contentAuditAppendToolDeltas(accumulator, toolCalls)
			}
		}
		return
	}
	eventType := strings.ToLower(contentAuditString(record["type"]))
	switch eventType {
	case "response.output_text.delta", "response.text.delta", "response.audio_transcript.delta":
		accumulator.text.WriteString(contentAuditString(record["delta"]))
	case "response.reasoning_text.delta", "response.reasoning_summary_text.delta":
		accumulator.reasoning.WriteString(contentAuditString(record["delta"]))
	case "response.output_item.done", "response.output_item.added":
		item, ok := record["item"].(map[string]any)
		if !ok {
			return
		}
		message, ok := contentAuditMessageFromValue(item, "assistant")
		if !ok {
			return
		}
		if strings.ToLower(contentAuditString(item["type"])) == "function_call" {
			key := contentAuditString(item["id"])
			if key == "" {
				key = contentAuditString(item["call_id"])
			}
			accumulator.tools[key] = &message
			return
		}
		if eventType == "response.output_item.done" {
			accumulator.finalText = message.Body
			if message.Reasoning != "" {
				accumulator.reasoning.Reset()
				accumulator.reasoning.WriteString(message.Reasoning)
			}
			return
		}
		accumulator.text.WriteString(message.Body)
	case "response.function_call_arguments.delta":
		key := contentAuditString(record["item_id"])
		if key == "" {
			key = contentAuditString(record["call_id"])
		}
		tool := accumulator.tools[key]
		if tool == nil {
			tool = &model.ContentAuditMessageInput{
				Role: "tool",
				Name: contentAuditString(record["name"]),
			}
			accumulator.tools[key] = tool
		}
		tool.Body += contentAuditString(record["delta"])
	case "content_block_delta":
		delta, ok := record["delta"].(map[string]any)
		if !ok {
			return
		}
		switch strings.ToLower(contentAuditString(delta["type"])) {
		case "thinking_delta":
			accumulator.reasoning.WriteString(contentAuditString(delta["thinking"]))
		case "input_json_delta":
			key := contentAuditString(record["index"])
			tool := accumulator.tools[key]
			if tool == nil {
				tool = &model.ContentAuditMessageInput{Role: "tool", Name: "tool"}
				accumulator.tools[key] = tool
			}
			tool.Body += contentAuditString(delta["partial_json"])
		default:
			accumulator.text.WriteString(contentAuditString(delta["text"]))
		}
	case "content_block_start":
		block, ok := record["content_block"].(map[string]any)
		if !ok || strings.ToLower(contentAuditString(block["type"])) != "tool_use" {
			return
		}
		key := contentAuditString(record["index"])
		accumulator.tools[key] = &model.ContentAuditMessageInput{
			Role: "tool",
			Name: contentAuditString(block["name"]),
		}
	case "response.completed", "response.done":
		response, ok := record["response"].(map[string]any)
		if !ok {
			return
		}
		for _, message := range contentAuditResponseRecord(response, "responses") {
			switch message.Role {
			case "assistant":
				if message.Body != "" {
					accumulator.finalText = message.Body
				}
				if message.Reasoning != "" {
					accumulator.reasoning.Reset()
					accumulator.reasoning.WriteString(message.Reasoning)
				}
			case "tool":
				key := message.Name
				if key == "" {
					key = fmt.Sprintf("tool-%d", len(accumulator.tools))
				}
				accumulator.tools[key] = &message
			case "error":
				accumulator.errorText = message.Body
			}
		}
	}
}

func contentAuditAppendToolDeltas(accumulator *contentAuditStreamAccumulator, toolCalls []any) {
	for index, item := range toolCalls {
		record, ok := item.(map[string]any)
		if !ok {
			continue
		}
		key := contentAuditString(record["id"])
		if key == "" {
			key = contentAuditString(record["index"])
		}
		if key == "" {
			key = fmt.Sprint(index)
		}
		tool := accumulator.tools[key]
		if tool == nil {
			tool = &model.ContentAuditMessageInput{Role: "tool"}
			accumulator.tools[key] = tool
		}
		if name := contentAuditString(record["name"]); name != "" {
			tool.Name += name
		}
		if functionRecord, ok := record["function"].(map[string]any); ok {
			tool.Name += contentAuditString(functionRecord["name"])
			tool.Body += contentAuditString(functionRecord["arguments"])
		}
		tool.Body += contentAuditString(record["arguments"])
	}
}

func contentAuditResponseRecord(record map[string]any, kind string) []model.ContentAuditMessageInput {
	if errorText := contentAuditErrorMessage(record["error"]); errorText != "" {
		return []model.ContentAuditMessageInput{{
			Role: "error",
			Body: contentAuditLimitText(errorText),
		}}
	}
	messages := make([]model.ContentAuditMessageInput, 0)
	if choices, ok := record["choices"].([]any); ok {
		for _, item := range choices {
			choice, ok := item.(map[string]any)
			if !ok {
				continue
			}
			message := choice["message"]
			if message == nil {
				message = choice["delta"]
			}
			if parsed, ok := contentAuditMessageFromValue(message, "assistant"); ok {
				parsed.Role = "assistant"
				messages = append(messages, parsed)
			}
			if messageRecord, ok := message.(map[string]any); ok {
				messages = append(messages, contentAuditToolMessagesFromRecord(messageRecord)...)
			}
		}
	}
	if output, ok := record["output"].([]any); ok {
		for _, item := range output {
			if parsed, ok := contentAuditMessageFromValue(item, "assistant"); ok {
				messages = append(messages, parsed)
			}
		}
	}
	if len(messages) == 0 {
		if content, exists := record["content"]; exists {
			if parsed, ok := contentAuditMessageFromValue(content, "assistant"); ok {
				parsed.Role = "assistant"
				messages = append(messages, parsed)
			}
		}
	}
	if len(messages) == 0 {
		if candidates, ok := record["candidates"].([]any); ok && len(candidates) > 0 {
			if candidate, ok := candidates[0].(map[string]any); ok {
				if parsed, ok := contentAuditMessageFromValue(candidate["content"], "assistant"); ok {
					parsed.Role = "assistant"
					messages = append(messages, parsed)
				}
			}
		}
	}
	if len(messages) == 0 {
		for _, key := range []string{"text", "transcript"} {
			if text := contentAuditString(record[key]); text != "" {
				messages = append(messages, model.ContentAuditMessageInput{
					Role: "assistant",
					Body: contentAuditLimitText(text),
				})
				break
			}
		}
	}
	if len(messages) == 0 {
		if body := contentAuditFlattenJSONText(record, 0); body != "" {
			messages = append(messages, model.ContentAuditMessageInput{
				Role: "assistant",
				Body: body,
			})
		}
	}
	return messages
}

func contentAuditErrorMessage(value any) string {
	switch errorValue := value.(type) {
	case nil:
		return ""
	case string:
		return errorValue
	case map[string]any:
		for _, key := range []string{"message", "detail", "error", "code"} {
			if text := contentAuditString(errorValue[key]); text != "" {
				return text
			}
		}
		return contentAuditFlattenJSONText(errorValue, 1)
	default:
		return fmt.Sprint(errorValue)
	}
}

func contentAuditWebSocketMessages(path string) []model.ContentAuditMessageInput {
	data := contentAuditReadMessageFile(path)
	if len(data) == 0 {
		return nil
	}
	messages := make([]model.ContentAuditMessageInput, 0)
	var userText strings.Builder
	var assistantText strings.Builder
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var frame map[string]any
		if err := common.Unmarshal([]byte(line), &frame); err != nil {
			continue
		}
		direction := strings.ToLower(contentAuditString(frame["direction"]))
		payloadText := contentAuditString(frame["text"])
		if payloadText == "" {
			continue
		}
		var payload any
		if err := common.Unmarshal([]byte(payloadText), &payload); err != nil {
			if direction == "client" {
				userText.WriteString(payloadText)
			} else {
				assistantText.WriteString(payloadText)
			}
			continue
		}
		record, ok := payload.(map[string]any)
		if !ok {
			if direction == "client" {
				userText.WriteString(payloadText)
			} else {
				assistantText.WriteString(payloadText)
			}
			continue
		}
		switch strings.ToLower(contentAuditString(record["type"])) {
		case "conversation.item.input_audio_transcription.completed":
			userText.WriteString(contentAuditString(record["transcript"]))
		case "response.audio_transcript.delta", "response.text.delta", "response.output_text.delta":
			assistantText.WriteString(contentAuditString(record["delta"]))
		case "response.done", "response.completed":
			response, ok := record["response"].(map[string]any)
			if !ok {
				continue
			}
			for _, message := range contentAuditResponseRecord(response, "realtime") {
				if message.Role == "assistant" && message.Body != "" {
					assistantText.WriteString(message.Body)
				}
			}
		case "conversation.item.created", "conversation.item.added", "conversation.item.done":
			item, ok := record["item"].(map[string]any)
			if !ok {
				continue
			}
			fallback := "user"
			if direction != "client" {
				fallback = "assistant"
			}
			if message, ok := contentAuditMessageFromValue(item, fallback); ok {
				messages = append(messages, message)
			}
		default:
			if text := contentAuditContentText(record["text"]); text != "" {
				if direction == "client" {
					userText.WriteString(text)
				} else {
					assistantText.WriteString(text)
				}
			}
		}
	}
	if userText.Len() > 0 {
		messages = append([]model.ContentAuditMessageInput{{
			Role: "user",
			Body: contentAuditLimitText(userText.String()),
		}}, messages...)
	}
	if assistantText.Len() > 0 {
		messages = append(messages, model.ContentAuditMessageInput{
			Role: "assistant",
			Body: contentAuditLimitText(assistantText.String()),
		})
	}
	return messages
}

func contentAuditNormalizeMessages(messages []model.ContentAuditMessageInput) []model.ContentAuditMessageInput {
	result := make([]model.ContentAuditMessageInput, 0, min(len(messages), contentAuditMessageLimit))
	seen := make(map[string]struct{}, len(messages))
	for _, message := range messages {
		role := contentAuditNormalizeRole(message.Role)
		if role == "" {
			role = "user"
		}
		body := contentAuditLimitText(message.Body)
		reasoning := contentAuditLimitText(message.Reasoning)
		if body == "" && reasoning == "" {
			continue
		}
		if role == "user" {
			lowerBody := strings.ToLower(body)
			if strings.HasPrefix(lowerBody, "time sampled while preparing") ||
				strings.HasPrefix(lowerBody, "<system-reminder") ||
				strings.HasPrefix(lowerBody, "generate a summary of our previous conversation history") {
				continue
			}
		}
		name := contentAuditLimitName(message.Name)
		key := role + "\x00" + name + "\x00" + body + "\x00" + reasoning
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, model.ContentAuditMessageInput{
			Role:      role,
			Name:      name,
			Body:      body,
			Reasoning: reasoning,
		})
		if len(result) >= contentAuditMessageLimit {
			break
		}
	}
	return result
}

func contentAuditNormalizeRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "":
		return ""
	case "system":
		return "system"
	case "developer":
		return "developer"
	case "user", "human":
		return "user"
	case "assistant", "model":
		return "assistant"
	case "tool", "function":
		return "tool"
	case "error":
		return "error"
	case "reasoning":
		return "reasoning"
	default:
		return "user"
	}
}

func contentAuditLimitText(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	value = strings.ToValidUTF8(value, "\uFFFD")
	if len(value) <= contentAuditMessageTextLimit {
		return value
	}
	truncated := value[:contentAuditMessageTextLimit]
	for len(truncated) > 0 && !utf8.ValidString(truncated) {
		truncated = truncated[:len(truncated)-1]
	}
	return truncated + "…"
}

func contentAuditLimitName(value string) string {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) <= 64 {
		return value
	}
	return string([]rune(value)[:64])
}

func contentAuditString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}
