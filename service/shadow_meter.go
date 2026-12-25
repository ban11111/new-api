package service

import (
	"bytes"
	"strings"

	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/tidwall/gjson"
)

// Codex declares client tools inline, optionally grouped in one namespace.
// Hosted tools must go through the top-level validation and charging paths.
func validAdditionalTools(tools gjson.Result, allowNamespace bool) bool {
	if !tools.IsArray() || !tools.Get("0").Exists() {
		return false
	}
	for _, tool := range tools.Array() {
		name := strings.TrimSpace(tool.Get("name").Str)
		if name == "" || name == imageFunction {
			return false
		}
		switch tool.Get("type").Str {
		case "function", "custom":
			if tool.Get("tools").Exists() {
				return false
			}
		case "namespace":
			if !allowNamespace || !validAdditionalTools(tool.Get("tools"), false) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Routing and pre-consumption share the visible text estimate. Responses can
// replay encrypted reasoning from earlier turns. Only its plaintext parts
// contribute to this estimate. Settlement still uses verified upstream usage.
func textInputSize(model string, body []byte, responses bool) (int, bool) {
	if !gjson.ValidBytes(body) {
		return 0, false
	}
	root := gjson.ParseBytes(body)
	if root.Get("previous_response_id").Exists() || root.Get("conversation").Exists() {
		return 0, false
	}
	total := 0
	content := func(v gjson.Result) bool {
		if v.Type == gjson.String {
			total += tokenkit.Count(model, v.Str)
			return true
		}
		if !v.IsArray() {
			return false
		}
		for _, part := range v.Array() {
			switch part.Get("type").Str {
			case "text", "input_text", "output_text":
				total += tokenkit.Count(model, part.Get("text").Str)
			case "tool_use", "tool_result":
				total += tokenkit.Count(model, part.Raw)
			default:
				return false
			}
		}
		return true
	}
	for _, k := range []string{"instructions", "system", "tools", "response_format", "text.format"} {
		v := root.Get(k)
		if !v.Exists() {
			continue
		}
		if k == "instructions" || k == "system" {
			if !content(v) {
				return 0, false
			}
		} else {
			total += tokenkit.Count(model, v.Raw)
		}
	}
	msgs := root.Get("messages")
	if msgs.Exists() {
		responses = false
	} else {
		msgs = root.Get("input")
	}
	if msgs.Type == gjson.String {
		return total + tokenkit.Count(model, msgs.Str), true
	}
	if !msgs.IsArray() {
		return 0, false
	}
	for _, msg := range msgs.Array() {
		switch msg.Get("type").Str {
		case "additional_tools":
			tools := msg.Get("tools")
			if !responses || !validAdditionalTools(tools, true) {
				return 0, false
			}
			total += tokenkit.Count(model, tools.Raw)
		case "custom_tool_call":
			if !responses || msg.Get("input").Type != gjson.String {
				return 0, false
			}
			total += tokenkit.Count(model, msg.Raw)
		case "custom_tool_call_output":
			if !responses || !content(msg.Get("output")) {
				return 0, false
			}
		case "reasoning":
			encrypted := msg.Get("encrypted_content")
			if !responses || (encrypted.Type != gjson.Null && encrypted.Type != gjson.String) {
				return 0, false
			}
			for field, kind := range map[string]string{"summary": "summary_text", "content": "reasoning_text"} {
				parts := msg.Get(field)
				if parts.Type == gjson.Null {
					continue
				}
				if !parts.IsArray() {
					return 0, false
				}
				for _, part := range parts.Array() {
					if part.Get("type").Str != kind || part.Get("text").Type != gjson.String {
						return 0, false
					}
					total += tokenkit.Count(model, part.Get("text").Str)
				}
			}
		case "function_call", "function_call_output":
			total += tokenkit.Count(model, msg.Raw)
		case "", "message":
			calls := msg.Get("tool_calls")
			if calls.Exists() {
				total += tokenkit.Count(model, calls.Raw)
			}
			if calls.Exists() && msg.Get("content").Type == gjson.Null {
				continue
			}
			if !content(msg.Get("content")) {
				return 0, false
			}
		default:
			return 0, false
		}
	}
	return total, total > 0
}

// Buffer complete deltas by logical output, never counting protocol wrappers,
// thinking blocks or both a terminal snapshot and its deltas.
func shadowOutput(model string, body []byte) (int, bool) {
	type slot struct {
		choice, index int64
		field         string
	}
	parts := make(map[slot]*strings.Builder)
	add := func(id slot, text string) {
		if text == "" {
			return
		}
		if parts[id] == nil {
			parts[id] = new(strings.Builder)
		}
		parts[id].WriteString(text)
	}
	parse := func(data []byte) bool {
		if !gjson.ValidBytes(data) {
			return false
		}
		v := gjson.ParseBytes(data)
		if v.Get("error").IsObject() {
			return false
		}
		switch v.Get("type").Str {
		case "response.output_text.delta", "response.refusal.delta":
			add(slot{v.Get("output_index").Int(), v.Get("content_index").Int(), "text"}, v.Get("delta").Str)
		case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
			add(slot{v.Get("output_index").Int(), 0, "args"}, v.Get("delta").Str)
		case "response.output_item.added":
			item := v.Get("item")
			if kind := item.Get("type").Str; kind == "function_call" || kind == "custom_tool_call" {
				add(slot{v.Get("output_index").Int(), 0, "name"}, item.Get("name").Str)
			}
		case "response.completed", "response.done", "response.incomplete":
			// A terminal snapshot may fill an item omitted by the delta stream.
			// Never append the same output twice, or replace delivered deltas.
			v = v.Get("response")

		case "content_block_start", "content_block_delta":
			block := v.Get("content_block")
			if !block.Exists() {
				block = v.Get("delta")
			}
			idx := v.Get("index").Int()
			switch block.Get("type").Str {
			case "text", "text_delta":
				add(slot{0, idx, "text"}, block.Get("text").Str)
			case "tool_use":
				add(slot{0, idx, "name"}, block.Get("name").Str)
			case "input_json_delta":
				add(slot{0, idx, "args"}, block.Get("partial_json").Str)
			}
		}
		for i, ch := range v.Get("choices").Array() {
			idx := int64(i)
			if ch.Get("index").Exists() {
				idx = ch.Get("index").Int()
			}
			msg := ch.Get("delta")
			if !msg.Exists() {
				msg = ch.Get("message")
			}
			add(slot{idx, 0, "text"}, msg.Get("content").Str)
			add(slot{idx, 0, "refusal"}, msg.Get("refusal").Str)
			for j, call := range msg.Get("tool_calls").Array() {
				n := int64(j)
				if call.Get("index").Exists() {
					n = call.Get("index").Int()
				}
				add(slot{idx, n, "name"}, call.Get("function.name").Str)
				add(slot{idx, n, "args"}, call.Get("function.arguments").Str)
			}
		}
		items := v.Get("output").Array()
		if v.Get("content").IsArray() {
			items = v.Get("content").Array()
		}
		fill := func(key slot, text string) {
			if parts[key] == nil {
				add(key, text)
			}
		}
		for i, item := range items {
			idx := int64(i)
			switch item.Get("type").Str {
			case "message":
				for j, p := range item.Get("content").Array() {
					if p.Get("type").Str == "output_text" {
						fill(slot{idx, int64(j), "text"}, p.Get("text").Str)
					}
					if p.Get("type").Str == "refusal" {
						fill(slot{idx, int64(j), "text"}, p.Get("refusal").Str)
					}
				}
			case "text":
				fill(slot{idx, 0, "text"}, item.Get("text").Str)
			case "custom_tool_call":
				fill(slot{idx, 0, "name"}, item.Get("name").Str)
				fill(slot{idx, 0, "args"}, item.Get("input").Str)
			case "function_call", "tool_use":
				fill(slot{idx, 0, "name"}, item.Get("name").Str)
				fill(slot{idx, 0, "args"}, item.Get("arguments").Str+item.Get("input").Raw)
			}
		}
		return true
	}
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return 0, false
	}
	if body[0] == '{' {
		if !parse(body) {
			return 0, false
		}
	} else {
		for line := range bytes.Lines(body) {
			data, found := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
			data = bytes.TrimSpace(data)
			if !found || len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
				continue
			}
			if !parse(data) {
				return 0, false
			}
		}
	}
	total := 0
	for _, p := range parts {
		total += tokenkit.Count(model, p.String())
	}
	return total, total > 0
}
