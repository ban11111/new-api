package common

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// PublicError builds a separate wire error. Never edit the error retained by
// retries, reporting, or administrators, or trust a provider's code or param.
func PublicError(err *types.NewAPIError, requestID string) *types.NewAPIError {
	code, message := "service_error", "The service could not complete the request. Please try again."
	if err.GetErrorType() == types.ErrorTypeNewAPIError {
		switch err.GetErrorCode() {
		case types.ErrorCodeRequestRejected, types.ErrorCodeResponseRejected:
			// Explicit gateway policy rejections are authored locally.
			return err
		case types.ErrorCodeInvalidRequest:
			if err.Error() == "a response control event is already pending" {
				return err
			}
		}
	}
	switch err.StatusCode {
	case 400, 413, 422:
		code, message = "invalid_request", "The request could not be processed. Check the input and parameters."
	case 429:
		code, message = "rate_limit_error", "Service is busy. Please retry later."
	case 408, 504:
		code, message = "timeout", "The request timed out."
	}
	switch err.GetErrorCode() {
	case types.ErrorCodeInsufficientUserQuota, types.ErrorCodePreConsumeTokenQuotaFailed:
		code, message = "insufficient_user_quota", "Insufficient balance or quota."
	case types.ErrorCodeAccessDenied:
		code, message = "access_denied", "Access denied."
	case types.ErrorCodePromptBlocked, types.ErrorCodeSensitiveWordsDetected:
		code, message = "content_policy_violation", "The request was blocked by the content policy."
	case "overloaded_error":
		code, message = "overloaded_error", "Service is busy. Please retry later."
	case "context_length_exceeded":
		code, message = "context_length_exceeded", "The input exceeds the context window."
	}
	if requestID != "" {
		message = common.MessageWithRequestId(message, requestID)
	}
	return types.WithOpenAIError(types.OpenAIError{Type: code, Code: code, Message: message}, err.StatusCode)
}

// SSE event names are emitted outside JSON. Reject unrecognised names and
// line breaks instead of interpolating an arbitrary upstream string.
func PublicEventName(name string) string {
	switch name {
	case "upstream_error":
		return "error"
	case "error", "ping", "message_start", "message_delta", "message_stop", "content_block_start", "content_block_delta", "content_block_stop":
		return name
	}
	if len(name) <= 100 && (strings.HasPrefix(name, "response.") || strings.HasPrefix(name, "image_generation.") || strings.HasPrefix(name, "image_edit.")) && strings.IndexFunc(name, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_') }) < 0 {
		return name
	}
	return "message"
}

type wireObject map[string]json.RawMessage

// Keep only protocol envelope fields. Text, tool arguments and tool results
// are application payloads and must not undergo search-and-replace.
var wireFields = func() map[string]bool {
	fields := make(map[string]bool)
	for _, name := range strings.Fields(`
 title id object url thinking signature partial_json citation redacted_thinking input_json reasoning_text refusal logprobs prompt_logprobs tool_use_id tool_name allowed_tools
 tool_calls tool_call_id function_call function reasoning_content reasoning_details annotations
 finishReason safetyRatings groundingMetadata citationMetadata avgLogprobs logprobsResult
 token_count dimensions input output_text execution_result
 file_id filename file_data output_compression type model created created_at completed_at status error choices usage data
 service_tier moderation results index text logprobs finish_reason stop_reason stop_sequence
 response response_id event_id stream_id sequence_number output_index content_index item_id
 item part delta arguments call_id name summary_index annotation_index annotation refusal
 output parallel_tool_calls previous_response_id instructions incomplete_details max_output_tokens
 max_tool_calls prompt_cache_retention reasoning store temperature tool_choice tools top_p top_logprobs
 truncation background conversation prompt encrypted_content summary
 action interpreter_id container_id outputs queries partial_image_index partial_image_b64
 result b64_json revised_prompt size quality output_format background_color
 role content message content_block completion stop_details context_management
 modelVersion candidates promptFeedback usageMetadata predictions embeddings embedding
 values input_tokens audio duration language segments words task chunks
 citations search_results images videos related_questions documents scores
 session conversation_id audio_base64 item_index transcript audio_end_ms audio_start_ms
 previous_item_id output_audio_format modalities voice content_part response_index
 `) {
		fields[name] = true
	}
	return fields
}()

func PublicResponseBody(c *gin.Context, data []byte) []byte {
	model, ok := common.GetContextKeyType[publicModel](c, constant.ContextKeyPublicResponseModel)
	if !ok {
		return data
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("[DONE]")) {
		return data
	}
	if model.format == types.RelayFormatOpenAIAudio && trimmed[0] != '{' {
		return data
	}
	if trimmed[0] != '{' && trimmed[0] != '[' {
		return []byte(`{"error":{"message":"Invalid service response","type":"service_error"}}`)
	}
	out, err := model.envelope(trimmed, c.GetString(common.RequestIdKey), 0)
	if err != nil {
		return []byte(`{"error":{"message":"Invalid service response","type":"service_error"}}`)
	}
	return out
}

func (model publicModel) envelope(raw []byte, id string, depth int) ([]byte, error) {
	if depth > 12 {
		return nil, fmt.Errorf("response envelope too deep")
	}
	if raw[0] == '[' {
		var entries []json.RawMessage
		if err := common.Unmarshal(raw, &entries); err != nil {
			return nil, err
		}
		dirty := false
		for i, item := range entries {
			if len(item) > 0 && item[0] == '{' {
				clean, err := model.envelope(item, id, depth+1)
				if err != nil {
					return nil, err
				}
				dirty = dirty || !bytes.Equal(item, clean)
				entries[i] = clean
			}
		}
		if !dirty {
			return raw, nil
		}
		return common.Marshal(entries)
	}
	var obj wireObject
	if err := common.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	var kind string
	if v := obj["type"]; v != nil {
		_ = common.Unmarshal(v, &kind)
	}
	changed := false
	for k, v := range obj {
		if !wireFields[k] && k != "code" {
			changed = true
			delete(obj, k)
			continue
		}
		switch k {
		case "code":
			if kind == "error" || kind == "code_interpreter_call" || kind == "response.code_interpreter_call_code.done" {
				continue
			}
			delete(obj, k)
			changed = true
		case "url":
			if model.format != types.RelayFormatOpenAIImage || !bytes.HasPrefix(v, []byte(`"data:image/`)) {
				delete(obj, k)
				changed = true
			}
		case "model", "modelVersion":
			if model.name != "" {
				obj[k], _ = common.Marshal(model.name)
				changed = changed || !bytes.Equal(obj[k], v)
			} else {
				changed = true
				delete(obj, k)
			}
		case "message":
			if len(v) == 0 || v[0] != '{' {
				delete(obj, k)
				changed = true
				continue
			}
			fallthrough
		case "response", "session", "content_block", "choices", "output", "item", "candidate", "candidates", "data", "delta":
			if k == "data" && model.format != types.RelayFormatOpenAIImage && model.format != types.RelayFormatEmbedding {
				delete(obj, k)
				changed = true
				continue
			}

			if len(v) > 0 && (v[0] == '{' || v[0] == '[') {
				nested, err := model.envelope(v, id, depth+1)
				if err != nil {
					return nil, err
				}
				obj[k] = nested
				changed = changed || !bytes.Equal(nested, v)
			}
		case "usage", "usageMetadata":
			var usage wireObject
			if common.Unmarshal(v, &usage) == nil && usage != nil {
				dirty := false
				for key := range usage {
					if !publicUsageField(key) {
						delete(usage, key)
						dirty = true
						continue
					}
					detail := usage[key]
					if len(detail) > 0 && detail[0] == '{' {
						var counts wireObject
						if common.Unmarshal(detail, &counts) != nil {
							delete(usage, key)
							dirty = true
							continue
						}
						prior := len(counts)
						for name, value := range counts {
							if !publicUsageField(name) || len(value) == 0 || value[0] < '0' || value[0] > '9' {
								delete(counts, name)
								dirty = true
							}
						}
						if len(counts) != prior {
							usage[key], _ = common.Marshal(counts)
						}
					} else if strings.HasSuffix(key, "_tokens") && (len(detail) == 0 || detail[0] < '0' || detail[0] > '9') {
						delete(usage, key)
						dirty = true
					}
				}
				if dirty {
					obj[k], _ = common.Marshal(usage)
					changed = true
				}
			}
		}
	}
	if v := obj["error"]; kind == "error" || kind == "upstream_error" || kind == "response.failed" && obj["response"] == nil || len(v) > 0 && string(v) != "null" {
		changed = true
		if kind == "upstream_error" {
			obj["type"] = json.RawMessage(`"error"`)
		}
		var failure struct {
			Type string
			Code string
		}
		_ = common.Unmarshal(v, &failure)
		if failure.Code == "" && string(obj["code"]) == `"context_length_exceeded"` {
			failure.Code = "context_length_exceeded"
			delete(obj, "code")
		}
		if failure.Code == "" {
			failure.Code = failure.Type
		}
		safe := PublicError(types.WithOpenAIError(types.OpenAIError{Code: failure.Code}, 502), id)
		if kind == "error" && obj["error"] == nil && model.format == types.RelayFormatOpenAIResponses {
			e := safe.ToOpenAIError()
			return common.Marshal(gin.H{"type": "error", "message": e.Message, "code": e.Code, "param": nil, "sequence_number": obj["sequence_number"]})
		}
		if model.format == types.RelayFormatClaude {
			obj["error"], _ = common.Marshal(safe.ToClaudeError())
		} else {
			obj["error"], _ = common.Marshal(safe.ToOpenAIError())
		}
		for k := range obj {
			switch k {
			case "type", "error", "sequence_number", "status", "id", "object", "response_id", "event_id", "stream_id", "model", "usage":
			default:
				changed = true
				delete(obj, k)
			}
		}
	}
	if !changed {
		return raw, nil
	}
	return common.Marshal(obj)
}

func publicUsageField(k string) bool {
	switch k {
	case "web_search_requests", "web_fetch_requests", "ephemeral_5m_input_tokens", "ephemeral_1h_input_tokens", "promptTokenCount", "cachedContentTokenCount", "candidatesTokenCount", "totalTokenCount", "toolUsePromptTokenCount", "thoughtsTokenCount", "promptTokensDetails", "cacheTokensDetails", "candidatesTokensDetails", "toolUsePromptTokensDetails", "cache_creation", "server_tool_use", "service_tier", "duration", "seconds", "type", "total_characters", "images", "image_count", "audio_seconds", "iterations", "output_tokens_details", "input_tokens_details", "prompt_tokens_details", "completion_tokens_details":
		return true
	}
	return strings.HasSuffix(k, "_tokens")
}
