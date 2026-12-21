// Package candidateprobe validates synthetic requests without retaining payloads.
package candidateprobe

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

type Result struct {
	FormatOK, AnswerOK, Complete bool
	Reason                       string
	LatencyMS                    int64
	Status                       int
}

func Run(ctx context.Context, client *http.Client, origin, key, model, protocol string, stream bool) (r Result) {
	start := time.Now()
	defer func() { r.LatencyMS = time.Since(start).Milliseconds() }()
	expected := "OK" + common.GetUUID()[:6]
	prompt := "Reply with exactly " + expected + " and nothing else."
	body := map[string]any{"model": model, "stream": stream, "messages": []any{map[string]string{"role": "user", "content": prompt}}}
	path := "/v1/chat/completions"
	switch protocol {
	case "chat":
	case "messages":
		path = "/v1/messages"
		body["max_tokens"] = 256
	case "responses":
		path = "/v1/responses"
		delete(body, "messages")
		body["input"] = prompt
	default:
		r.Reason = "invalid"
		return
	}
	raw, err := common.Marshal(body)
	if err != nil {
		r.Reason = "invalid"
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+path, bytes.NewReader(raw))
	if err != nil {
		r.Reason = "invalid"
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if protocol == "messages" {
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client.Timeout = 45 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		r.Reason = "network"
		if time.Since(start) >= 45*time.Second {
			r.Reason = "timeout"
		}
		return
	}
	defer resp.Body.Close()
	r.Status = resp.StatusCode
	if resp.StatusCode != 200 {
		r.Reason = "http"
		return
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		r.Reason = "interrupted"
		return
	}
	if stream && !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		r.Reason = "invalid"
		return
	}
	parsed := Validate(data, protocol, stream, expected)
	parsed.Status = r.Status
	return parsed
}

func Validate(data []byte, protocol string, stream bool, expected string) Result {
	var text strings.Builder
	var result Result
	events := []string{string(data)}
	if stream {
		events = nil
		for line := range strings.SplitSeq(string(data), "\n") {
			if payload, ok := strings.CutPrefix(line, "data:"); ok {
				events = append(events, strings.TrimSpace(payload))
			}
		}
	}
	invalid := Result{Reason: "invalid"}
	var stop bool
	for _, raw := range events {
		if result.Complete {
			return invalid
		}
		if stream && protocol == "chat" && raw == "[DONE]" {
			result.Complete = stop
			continue
		}
		var m struct {
			Type, Status string
			Error        any
			Stop         string `json:"stop_reason"`
			Choices      []struct {
				Message, Delta struct{ Content string }
				Finish         string `json:"finish_reason"`
			}
			Content  []struct{ Type, Text string }
			Output   []struct{ Content []struct{ Type, Text string } }
			Delta    any
			Response struct{ Status string }
		}
		if common.UnmarshalJsonStr(raw, &m) != nil || m.Error != nil {
			return invalid
		}
		switch protocol {
		case "chat":
			if len(m.Choices) == 0 {
				if stream && m.Choices != nil {
					continue
				}
				return invalid
			}
			ch := m.Choices[0]
			if ch.Finish != "" && ch.Finish != "stop" {
				return Result{Reason: "interrupted"}
			}
			stop = stop || ch.Finish == "stop"
			if stream {
				text.WriteString(ch.Delta.Content)
			} else {
				text.WriteString(ch.Message.Content)
				result.Complete = stop
			}
		case "messages":
			if stream {
				if m.Type == "" || m.Type == "error" {
					return invalid
				}
				delta, _ := m.Delta.(map[string]any)
				if m.Type == "content_block_delta" && delta["type"] == "text_delta" {
					v, _ := delta["text"].(string)
					text.WriteString(v)
				}
				if m.Type == "message_delta" {
					stop = delta["stop_reason"] == "end_turn"
				}
				if m.Type == "message_stop" {
					result.Complete = stop
				}
			} else {
				if m.Type != "message" {
					return invalid
				}
				for _, v := range m.Content {
					if v.Type == "text" {
						text.WriteString(v.Text)
					}
				}
				result.Complete = m.Stop == "end_turn"
			}
		case "responses":
			if stream {
				if !strings.HasPrefix(m.Type, "response.") || m.Type == "response.failed" || m.Type == "response.incomplete" {
					return invalid
				}
				if m.Type == "response.output_text.delta" {
					v, _ := m.Delta.(string)
					text.WriteString(v)
				}
				result.Complete = m.Type == "response.completed" && m.Response.Status == "completed"
			} else {
				for _, o := range m.Output {
					for _, v := range o.Content {
						if v.Type == "output_text" {
							text.WriteString(v.Text)
						}
					}
				}
				result.Complete = m.Status == "completed"
			}
		default:
			return invalid
		}
	}
	result.FormatOK = len(events) > 0
	result.AnswerOK = strings.TrimSpace(text.String()) == expected
	switch {
	case !result.FormatOK:
		return invalid
	case !result.Complete:
		result.Reason = "interrupted"
	case text.Len() == 0:
		result.Reason = "empty"
	case !result.AnswerOK:
		result.Reason = "answer"
	}
	return result
}
