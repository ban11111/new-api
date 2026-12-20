package service

import (
	"context"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/go-redis/redis/v8"
	"github.com/tidwall/gjson"
)

// Only the scoped key reaches Redis. The text slice lives until the initial
// lookup, so only the longest matching checkpoint needs to be tokenized.
type billingPrefix struct {
	key, text string
	before    int
}

// Bind all non-content fields (including model, tools and role) to the
// running digest. A NUL separator cannot occur in valid raw JSON.
func prefixEnvelope(state, raw, field string) (string, gjson.Result) {
	v := gjson.Get(raw, field)
	if v.Index <= 0 || v.Index+len(v.Raw) > len(raw) {
		return "", gjson.Result{}
	}
	return common.GenerateHMAC(state + "/field/" + raw[:v.Index] + "\x00" + raw[v.Index+len(v.Raw):]), v
}

func billingPrefixes(format, model, raw string) []billingPrefix {
	field := "input"
	if gjson.Get(raw, "messages").Exists() {
		field = "messages"
	}
	state, input := prefixEnvelope("billing:prefix:v1/"+format, raw, field)
	var prefixes []billingPrefix
	before := 0
	var previous string
	// Geometric checkpoints bound the Redis pipeline even for a 4 MiB
	// message. A changed suffix only qualifies up to a shared checkpoint.
	const maxPrefixes = 128
	addText := func(v gjson.Result) bool {
		if v.Type != gjson.String || !utf8.ValidString(v.Str) {
			return false
		}
		before += tokenkit.Count(model, previous)
		text := v.Str
		for start, end := 0, 32; start < len(text); {
			end = min(end, len(text))
			for end < len(text) && !utf8.RuneStart(text[end]) {
				end++
			}
			state = common.GenerateHMAC(state + "/text/" + text[start:end])
			prefixes = append(prefixes, billingPrefix{key: state, before: before, text: text[:end]})
			if len(prefixes) == maxPrefixes {
				return false
			}
			start = end
			end += max(32, end/8)
		}
		state = common.GenerateHMAC(state + "/end")
		previous = text
		return true
	}
	if input.Type == gjson.String {
		addText(input)
		return prefixes
	}
	if !input.IsArray() {
		return nil
	}
	state = common.GenerateHMAC(state + "/messages")
	for _, msg := range input.Array() {
		var content gjson.Result
		state, content = prefixEnvelope(state, msg.Raw, "content")
		if !content.IsArray() {
			if !addText(content) {
				break
			}
			continue
		}
		state = common.GenerateHMAC(state + "/parts")
		for _, part := range content.Array() {
			switch part.Get("type").Str {
			case "text", "input_text", "output_text":
			default:
				return prefixes
			}
			var value gjson.Result
			state, value = prefixEnvelope(state, part.Raw, "text")
			if !addText(value) {
				return prefixes
			}
		}
		state = common.GenerateHMAC(state + "/end-parts")
	}
	return prefixes
}

func (s *TextShadow) lookupPrefixes(ctx context.Context, scope string) bool {
	var exact *redis.DurationCmd
	checks := make([]*redis.DurationCmd, len(s.prefixes))
	_, err := s.cache.Pipelined(ctx, func(p redis.Pipeliner) error {
		exact = p.PTTL(ctx, s.cacheKey)
		for i := range s.prefixes {
			marker := &s.prefixes[i]
			marker.key = "billing:prefix:v1:" + common.GenerateHMAC(scope+marker.key)
			checks[i] = p.PTTL(ctx, marker.key)
		}
		return nil
	})
	defer func() {
		for i := range s.prefixes {
			s.prefixes[i].text = ""
		}
	}()
	best := -1
	if err != nil || exact.Val() == -1 || exact.Val() > billingRepeatTTL {
		return false
	}
	for i, check := range checks {
		ttl := check.Val()
		if ttl == -1 || ttl > billingRepeatTTL {
			return false
		}
		if ttl > 0 {
			best = i
		}
	}
	s.repeat = exact.Val() > 0
	if !s.repeat && best >= 0 {
		match := s.prefixes[best]
		s.bundle.Customer.VerifiedPrefix = min(s.bundle.Customer.Input, match.before+tokenkit.Count(s.bundle.Model, match.text))
	}
	return true
}
