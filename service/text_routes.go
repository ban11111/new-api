package service

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Only explicitly managed groups use the release catalog. The ordered channel
// lists are additional constraints, never a grant of access to a channel.
type reviewRoute struct {
	Primary, Fallback int
}

type textCatalogGroup struct {
	Review               *reviewRoute
	IndependentResponses []string
	IndependentGemini    []string
	ImageGeneration      *imageToolRoute
	Default              string
	Ratio                float64
	Models               map[string][]textRoute
}

type textRoute struct {
	Channel                          int
	Path                             string
	MinInput, MaxInput               int
	TextOnly, NoTools, ToolsOnly     bool
	Streaming, MultiTurn, SingleTurn bool
	NeedsThinking, ShortMargin       bool
	UnsupportedEfforts               []string
	ChatAdapter                      types.RelayFormat
}

var textCatalog map[string]textCatalogGroup

// LoadTextCatalog runs before serving requests. A broken release file must
// never silently restore the legacy fallback pool.
func LoadTextCatalog(path string) error {
	if path == "" {
		return nil
	}
	data, err := common.CatalogFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return err
	}
	var groups map[string]textCatalogGroup
	if err := ValidateTextCatalog(data, &groups); err != nil {
		return err
	}
	textCatalog = groups
	return nil
}

func ValidateTextCatalog(data []byte, target *map[string]textCatalogGroup) error {
	var groups map[string]textCatalogGroup
	var err error
	if err = common.Unmarshal(data, &groups); err != nil {
		return err
	}
	if len(groups) == 0 {
		return fmt.Errorf("empty text catalog")
	}
	pairs := make(map[[2]string]bool)
	for group, g := range groups {
		if r := g.Review; r != nil && (group != "default" || r.Primary <= 0 || r.Fallback <= 0 || r.Primary == r.Fallback || len(g.Models["codex-auto-review"]) > 0) {
			return fmt.Errorf("invalid review route in %s", group)
		}
		if group == "" || group == "auto" || g.Ratio < 0 || g.Models == nil || g.Default != "" && len(g.Models[g.Default]) == 0 {
			return fmt.Errorf("invalid text catalog group %q", group)
		}
		if r := g.ImageGeneration; r != nil && (r.Channel <= 0 || r.Group == "" || !strings.HasPrefix(r.Model, "gpt-image-") || !strings.HasPrefix(r.Origin, "https://") || strings.ContainsAny(strings.TrimPrefix(r.Origin, "https://"), "/?#@")) {
			return fmt.Errorf("invalid image generation route in %s", group)
		}
		if r := g.ImageGeneration; r != nil && r.Alternate != nil {
			a := r.Alternate
			pair := [2]string{r.Group, r.Model}
			if pairs[pair] || a.Channel <= 0 || a.Channel == r.Channel || a.Group != r.Group || a.Model != r.Model || a.Alternate != nil || !strings.HasPrefix(a.Origin, "https://") || strings.ContainsAny(strings.TrimPrefix(a.Origin, "https://"), "/?#@") || a.Origin == "https://" {
				return fmt.Errorf("invalid alternate image route in %s", group)
			}
			pairs[pair] = true
		}
		for _, name := range g.IndependentResponses {
			if !slices.ContainsFunc(g.Models[name], func(r textRoute) bool { return r.Path == "/v1/responses" }) {
				return fmt.Errorf("missing direct responses route for %s/%s", group, name)
			}
		}
		for _, name := range g.IndependentGemini {
			if !slices.ContainsFunc(g.Models[name], func(r textRoute) bool { return r.Path == "gemini" }) {
				return fmt.Errorf("missing native Gemini route for %s/%s", group, name)
			}
			for _, r := range g.Models[name] {
				if !r.TextOnly || (r.Path != "gemini" && (r.Path != "/v1/chat/completions" || r.ChatAdapter != types.RelayFormatGemini)) {
					return fmt.Errorf("incompatible Gemini text route for %s/%s", group, name)
				}
			}
		}
		for name, rules := range g.Models {
			if name == "" || len(rules) == 0 {
				return fmt.Errorf("missing routes in %s", group)
			}
			var chatFormat types.RelayFormat
			for _, r := range rules {
				if r.ChatAdapter != "" && (r.Path != "/v1/chat/completions" || r.ChatAdapter != types.RelayFormatClaude && r.ChatAdapter != types.RelayFormatGemini || r.ShortMargin) {
					return fmt.Errorf("invalid chat adapter for %s/%s", group, name)
				}
				if r.Path == "/v1/chat/completions" {
					format := r.ChatAdapter
					if format == "" {
						format = types.RelayFormatOpenAI
					}
					if chatFormat != "" && chatFormat != format {
						return fmt.Errorf("inconsistent chat adapters for %s/%s", group, name)
					}
					chatFormat = format
				}
				if r.NoTools && r.ToolsOnly {
					return fmt.Errorf("conflicting tool requirements for %s/%s", group, name)
				}
				if r.Channel <= 0 || r.MinInput < 0 || r.MaxInput < 0 || r.MaxInput > 0 && r.MinInput > r.MaxInput || r.SingleTurn && r.MultiTurn || r.Path == "" {
					return fmt.Errorf("invalid route for %s/%s", group, name)
				}
			}
		}
	}
	if target != nil {
		*target = groups
	}
	return nil
}

// The dedicated review endpoint has its own pricing and existing channel pool.
func managedTextGroup(group, name string) (textCatalogGroup, bool) {
	g, managed := textCatalog[group]
	if group == "default" && name == "codex-auto-review" {
		return g, false
	}
	return g, managed
}

func TextModelListed(group, name string) bool {
	g, managed := managedTextGroup(group, name)
	return !managed || len(g.Models[name]) > 0
}

func playgroundModelListed(group, name string) bool {
	g, managed := textCatalog[group]
	return !managed || slices.ContainsFunc(g.Models[name], func(r textRoute) bool { return r.Path == "/v1/chat/completions" })
}

func TextDefaultModel(group, fallback string) string {
	if g, managed := textCatalog[group]; managed {
		return g.Default
	}
	return fallback
}

// NativeChatFormat identifies the upstream usage contract for an explicitly
// configured Chat Completions route. All retries must use the same format.
func NativeChatFormat(group, name string) types.RelayFormat {
	for _, r := range textCatalog[group].Models[name] {
		if r.Path == "/v1/chat/completions" {
			return r.ChatAdapter
		}
	}
	return ""
}

// ResponsesRoute prefers explicit routes even when the request fails their filters.
// Otherwise use only an unambiguous native contract for the entire retry pool.
func ResponsesRoute(group, name string) (string, types.RelayFormat) {
	const direct = "/v1/responses"
	// Explicit Gemini text routes do not imply a Responses adapter.
	if slices.Contains(textCatalog[group].IndependentGemini, name) {
		return direct, ""
	}
	path := direct
	var format types.RelayFormat
	for _, r := range textCatalog[group].Models[name] {
		switch r.Path {
		case direct:
			return direct, ""
		case "/v1/messages", "gemini":
			if path != direct && path != r.Path {
				return direct, ""
			}
			path = r.Path
			if path == "gemini" {
				format = types.RelayFormatGemini
			} else {
				format = types.RelayFormatClaude
			}
		}
	}
	return path, format
}

type textScenario struct {
	path, effort                          string
	input                                 int
	tools, stream, multi, disabled, media bool
}

func classifyText(name, path string, raw []byte) textScenario {
	root := gjson.ParseBytes(raw)
	s := textScenario{path: path, input: -1, tools: len(root.Get("tools").Array()) > 0 || root.Get("functions").Exists(), stream: root.Get("stream").Bool(), disabled: root.Get("thinking.type").Str == "disabled"}
	switch path {
	case "/v1/chat/completions":
		s.effort = root.Get("reasoning_effort").Str
	case "/v1/responses":
		s.effort = root.Get("reasoning.effort").Str
		s.disabled = s.effort == "none"
		for _, item := range root.Get("input").Array() {
			if item.Get("role").Str == "assistant" || strings.HasSuffix(item.Get("type").Str, "_call_output") {
				s.multi = true
				break
			}
		}
		s.tools = s.tools || root.Get(`input.#(type=="additional_tools").tools.0`).Exists()
	}
	for _, m := range root.Get("messages").Array() {
		if m.Get("role").Str == "assistant" {
			s.multi = true
		}
		for _, p := range m.Get("content").Array() {
			if p.Get("type").Str == "tool_result" {
				s.multi = true
			}
		}
	}
	if root.Get("contents").IsArray() && (strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent")) {
		if root.Get("systemInstruction").Exists() && !root.Get("systemInstruction.parts").IsArray() {
			s.media = true
		}
		for _, part := range root.Get("systemInstruction.parts").Array() {
			if part.Get("text").Type != gjson.String {
				s.media = true
			}
		}
		s.input = 0
		for _, key := range []string{"generationConfig.responseModalities", "generation_config.response_modalities", "generationConfig.response_modalities"} {
			for _, modality := range root.Get(key).Array() {
				if modality.Str != "TEXT" {
					s.media = true
				}
			}
		}
		for _, m := range root.Get("contents").Array() {
			for _, p := range m.Get("parts").Array() {
				if p.Get("text").Type == gjson.String {
					s.input += tokenkit.Count(name, p.Get("text").Str)
				}
				if p.Get("inlineData").Exists() || p.Get("fileData").Exists() || p.Get("inline_data").Exists() || p.Get("file_data").Exists() || !p.Get("text").Exists() && !p.Get("functionCall").Exists() && !p.Get("functionResponse").Exists() {
					s.media = true
				}
			}
		}
		if root.Get("cachedContent").Exists() {
			s.media = true
		}
	} else if n, ok := textInputSize(name, raw, path == "/v1/responses"); ok {
		s.input = n
	} else {
		s.media = true
	}
	return s
}

func (s textScenario) matches(r textRoute) bool {
	return (r.Path == s.path || r.Path == "gemini" && (strings.HasSuffix(s.path, ":generateContent") || strings.HasSuffix(s.path, ":streamGenerateContent"))) &&
		(!r.NoTools || !s.tools) && (!r.ToolsOnly || s.tools) && (!r.TextOnly || !s.media) && (!r.Streaming || s.stream) &&
		(!r.SingleTurn || !s.multi) && (!r.MultiTurn || s.multi) && (!r.NeedsThinking || !s.disabled)
}

// Gemini text opt-ins permit regular function calls but no separately priced tools.
func geminiTextRequest(raw []byte, path string) bool {
	root := gjson.ParseBytes(raw)
	if path == "/v1/chat/completions" {
		if choice := root.Get("tool_choice"); choice.Exists() && choice.Str != "auto" && choice.Str != "none" {
			return false
		}
		for _, tool := range root.Get("tools").Array() {
			if tool.Get("type").Str != "function" {
				return false
			}
		}
		for _, modality := range root.Get("modalities").Array() {
			if modality.Str != "text" {
				return false
			}
		}
		if choice := root.Get("function_call"); choice.Exists() && choice.Str != "auto" && choice.Str != "none" {
			return false
		}
		return !root.Get("audio").Exists() && !root.Get("web_search_options").Exists()
	}
	if !strings.HasSuffix(path, ":generateContent") && !strings.HasSuffix(path, ":streamGenerateContent") {
		return false
	}
	for _, k := range []string{"toolConfig.functionCallingConfig.mode", "tool_config.function_calling_config.mode", "toolConfig.function_calling_config.mode", "tool_config.functionCallingConfig.mode"} {
		if mode := root.Get(k); mode.Exists() && !strings.EqualFold(mode.Str, "AUTO") && !strings.EqualFold(mode.Str, "NONE") {
			return false
		}
	}
	for _, tool := range root.Get("tools").Array() {
		for key := range tool.Map() {
			if key != "functionDeclarations" && key != "function_declarations" {
				return false
			}
		}
	}
	return true
}

func channelAvailableDuringProbe(c *gin.Context, id int, tag string) bool {
	ch, err := model.CacheGetChannel(id)
	if err != nil || ch == nil {
		return false
	}
	if ch.GetTag() != tag {
		return true
	}
	// During validation use only the authenticated account and its server-side probe flag.
	user, err := model.GetUserById(c.GetInt("id"), false)
	return err == nil && user.IsProbe && user.Status == common.UserStatusEnabled && user.Role == common.RoleCommonUser
}

// The review pool keeps supplier-reported settlement and the existing retail
// expression. Only the explicitly priced Responses subset gets a new primary.
func reviewPool(group, name string) *reviewRoute {
	if group == "default" && name == "codex-auto-review" {
		return textCatalog[group].Review
	}
	return nil
}

func (r *reviewRoute) acceptsPrimary(c *gin.Context, name string) bool {
	if c.Request.Method != http.MethodPost || common.NormalizeRelayPath(c.Request.URL.Path) != "/v1/responses" || !channelAvailableDuringProbe(c, r.Primary, "review-probe-only") {
		return false
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return false
	}
	c.Request.Body = io.NopCloser(storage)
	// Leave headroom for provider instructions below the unquoted long-context
	// band. Stateful, non-text and tool requests stay on the original provider.
	if storage.Size() > 256*1024 {
		return false
	}
	raw, err := storage.Bytes()
	if _, seekErr := storage.Seek(0, io.SeekStart); err != nil || seekErr != nil {
		return false
	}
	root := gjson.ParseBytes(raw)
	if !root.Get("input").Exists() || root.Get("background").Bool() || root.Get("tools.0").Exists() || root.Get("prompt").Exists() {
		return false
	}
	_, ok := textInputSize(name, raw, true)
	return ok
}

func textRouteIDs(c *gin.Context, group, name string) []int {
	key := "text.routes/" + group + "/" + name
	if cached, ok := c.Get(key); ok {
		return cached.([]int)
	}
	if r := reviewPool(group, name); r != nil {
		ids := []int{r.Fallback}
		if r.acceptsPrimary(c, name) {
			ids = []int{r.Primary, r.Fallback}
		}
		c.Set(key, ids)
		return ids
	}
	rules := textCatalog[group].Models[name]
	if len(rules) == 0 {
		return nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage.Size() > shadowMaxBytes {
		return nil
	}
	raw, err := storage.Bytes()
	if err != nil || !gjson.ValidBytes(raw) {
		return nil
	}
	if _, err = storage.Seek(0, io.SeekStart); err != nil {
		return nil
	}
	c.Request.Body = io.NopCloser(storage)
	c.Set("text.route.managed", true)
	scenario := classifyText(name, common.NormalizeRelayPath(c.Request.URL.Path), raw)
	if scenario.path == "/v1/responses" && c.Request.Method == http.MethodPost {
		scenario.path, _ = ResponsesRoute(group, name)
	}
	gemini := slices.Contains(textCatalog[group].IndependentGemini, name)
	if gemini && !geminiTextRequest(raw, scenario.path) {
		return nil
	}
	// Legacy length bands rank compatible routes. They must never leave a
	// request without a channel. Keep catalog order within each band.
	var ids, rejected []int
	for _, preferred := range []bool{true, false} {
		for _, r := range rules {
			inRange := (r.MinInput == 0 || scenario.input >= r.MinInput) &&
				(r.MaxInput == 0 || scenario.input >= 0 && scenario.input <= r.MaxInput)
			if inRange != preferred || !scenario.matches(r) || slices.Contains(ids, r.Channel) {
				continue
			}
			if gemini && !channelAvailableDuringProbe(c, r.Channel, "gemini-probe-only") {
				continue
			}
			if scenario.effort != "" && slices.Contains(r.UnsupportedEfforts, scenario.effort) {
				if !slices.Contains(rejected, r.Channel) {
					rejected = append(rejected, r.Channel)
				}
				continue
			}
			ids = append(ids, r.Channel)
		}
	}
	// If no alternative matches, let the provider return its parameter error
	// instead of disguising it as a channel outage or changing the effort.
	if len(ids) == 0 {
		ids = rejected
	}
	c.Set(key, ids)
	return ids
}

func eligibleTextChannel(c *gin.Context, group, name string, id int) bool {
	if group == "auto" && len(textCatalog) > 0 {
		for _, g := range GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup)) {
			if g != "auto" && model.IsChannelEnabledForGroupModel(g, name, id) && eligibleTextChannel(c, g, name, id) {
				return true
			}
		}
		return false
	}
	if _, managed := managedTextGroup(group, name); !managed && reviewPool(group, name) == nil {
		return true
	}
	return slices.Contains(textRouteIDs(c, group, name), id) && model.IsChannelEnabledForGroupModel(group, name, id)
}

// ImageGenerationModel exposes only the configured image tool of this group.
// Its supplier group remains private and does not determine the caller's rate.
func ImageGenerationModel(group string) string {
	if r := textCatalog[group].ImageGeneration; r != nil && len(r.channels(nil, nil)) > 0 {
		return r.Model
	}
	return ""
}

func delegatedImageRoute(group, name, path string) *imageToolRoute {
	if r := textCatalog[group].ImageGeneration; path == "/v1/images/generations" && r != nil && r.Model == name {
		return r
	}
	return nil
}

func selectTextChannel(p *RetryParam, group string, priority int) (*model.Channel, error) {
	filters := GetChannelConstraints(p.Ctx).Filters
	r := managedImagePair(group, p.ModelName)
	if r == nil {
		r = delegatedImageRoute(group, p.ModelName, p.RequestPath)
	}
	if r != nil {
		channels := r.channels(p.Ctx.GetStringSlice("use_channel"), filters)
		if len(channels) == 0 {
			return nil, nil
		}
		p.Ctx.Set("managed_image_pair", true)
		return channels[0], nil
	}
	if _, managed := managedTextGroup(group, p.ModelName); !managed && reviewPool(group, p.ModelName) == nil {
		return model.GetRandomSatisfiedChannel(group, p.ModelName, priority, filters)
	}
	used := p.Ctx.GetStringSlice("use_channel")
	for _, id := range textRouteIDs(p.Ctx, group, p.ModelName) {
		if slices.Contains(used, strconv.Itoa(id)) || !model.IsChannelEnabledForGroupModel(group, p.ModelName, id) {
			continue
		}
		ch, err := model.CacheGetChannel(id)
		if err != nil || ch == nil || ch.Status != common.ChannelStatusEnabled {
			continue
		}
		if ok, _ := model.ChannelSatisfiesFilters(ch, p.ModelName, filters); ok {
			return ch, nil
		}
	}
	return nil, nil
}
