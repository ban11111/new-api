package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPrepareResponsesRequestDeepSeekEffectiveReasoning(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	previous := settings.PassThroughRequestEnabled
	t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })
	settings.PassThroughRequestEnabled = false
	const input = `[{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"}]`
	for _, tc := range []struct {
		name, effort, override, endpoint         string
		passthrough, replaceInput, wantReasoning bool
		globalPassthrough                        bool
	}{
		{name: "override enables thinking", effort: "none", override: "high", wantReasoning: true},
		{name: "override disables thinking", effort: "high", override: "none"},
		{name: "override replaces history", effort: "high", override: "high", replaceInput: true, wantReasoning: true},
		{name: "no override", effort: "high", wantReasoning: true},
		{name: "thinking disabled", effort: "none"},
		{name: "third party endpoint", effort: "none", override: "high", endpoint: "https://other.example"},
		{name: "passthrough bypasses overrides and normalization", effort: "none", override: "high", passthrough: true},
		{name: "global passthrough bypasses normalization", effort: "high", globalPassthrough: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings.PassThroughRequestEnabled = tc.globalPassthrough
			endpoint := tc.endpoint
			if endpoint == "" {
				endpoint = "https://API.DEEPSEEK.COM:443/v1"
			}
			raw := `{"model":"deepseek-flash","reasoning":{"effort":"` + tc.effort + `"},"input":` + input + `}`
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-flash")
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeDeepSeek)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, endpoint)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough})
			if tc.override != "" {
				ops := []any{map[string]any{"path": "reasoning.effort", "mode": "set", "value": tc.override}, map[string]any{"path": "vendor_extension", "mode": "set", "value": "preserved"}}
				if tc.replaceInput {
					var replacement any
					require.NoError(t, common.Unmarshal([]byte(input), &replacement))
					ops = append(ops, map[string]any{"path": "input", "mode": "set", "value": replacement})
				}
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"operations": ops})
			}
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal([]byte(raw), &req))
			info := relaycommon.GenRelayInfoResponses(c, &req)
			_, body, closer, apiErr := PrepareResponsesRequest(c, info, &req)
			require.Nil(t, apiErr)
			t.Cleanup(func() { require.NoError(t, closer.Close()) })
			wire, err := io.ReadAll(body)
			require.NoError(t, err)
			if tc.passthrough || tc.globalPassthrough {
				assert.JSONEq(t, raw, string(wire))
				return
			}
			wantEffort := tc.effort
			if tc.override != "" {
				wantEffort = tc.override
				assert.Equal(t, "preserved", gjson.GetBytes(wire, "vendor_extension").String())
			}
			assert.Equal(t, wantEffort, gjson.GetBytes(wire, "reasoning.effort").String())
			if tc.wantReasoning {
				assert.Equal(t, "reasoning", gjson.GetBytes(wire, "input.0.type").String())
				assert.Equal(t, " ", gjson.GetBytes(wire, "input.0.content.0.text").String())
				assert.Equal(t, "function_call", gjson.GetBytes(wire, "input.1.type").String())
			} else {
				assert.JSONEq(t, input, gjson.GetBytes(wire, "input").Raw)
			}
		})
	}
}

// finalizedEgressPlugin rejects a body whose first input item is reasoning,
// which only the DeepSeek finalizer adds to the test request.
const finalizedEgressPlugin = `export const meta = {apiVersion: 1, key: "rp-finalized-egress", name: "Finalized egress", version: "1.0.0", author: {name: "Test"}};
export function egress(ctx, req) {
  const input = req.body && req.body.input;
  if (Array.isArray(input) && input.length && input[0].type === "reasoning") {
    return {action: "reject", code: "finalized.seen", message: "Egress saw the finalized body"};
  }
  return {action: "continue"};
}`

func TestPrepareResponsesRequestEgressReadsTheFinalizedBody(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	previous := settings.PassThroughRequestEnabled
	t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })
	settings.PassThroughRequestEnabled = false
	require.NoError(t, i18n.Init())
	plugin, err := jsplugin.DefaultRegistry.Register(finalizedEgressPlugin, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: `[{"id":"fe","name":"Finalized","plugin":"rp-finalized-egress","enabled":true,"global":true}]`}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"}))
	})

	raw := `{"model":"deepseek-flash","reasoning":{"effort":"high"},"input":[{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"}]}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-flash")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeDeepSeek)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://api.deepseek.com")
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{})
	_, _, apiErr := requestplugin.Ingress(c, types.RelayFormatOpenAIResponses)
	require.Nil(t, apiErr)
	var req dto.OpenAIResponsesRequest
	require.NoError(t, common.Unmarshal([]byte(raw), &req))
	info := relaycommon.GenRelayInfoResponses(c, &req)
	_, _, closer, apiErr := PrepareResponsesRequest(c, info, &req)
	if closer != nil {
		t.Cleanup(func() { _ = closer.Close() })
	}
	require.NotNil(t, apiErr, "egress must read the reasoning item the finalizer added")
	assert.Equal(t, types.ErrorCodeRequestRejected, apiErr.GetErrorCode())
}

func TestPassthroughModelPerAttempt(t *testing.T) {
	const latest = "deepseek-v4.1-flash"
	const dated = "deepseek-v4.1-flash-1214"
	const mapping = `{"deepseek-v4.1-flash":"a/latest","deepseek-v4.1-flash-1214":"deepseek-ai/deepseek-v4.1-flash-1214"}`
	for _, tc := range []struct{ public, first, second, third string }{
		{latest, "a/latest", "b/latest", latest},
		{dated, "deepseek-ai/deepseek-v4.1-flash-1214", dated, "deepseek/deepseek-v4.1-flash-1214"},
	} {
		t.Run(tc.public, func(t *testing.T) {
			const tail = `, "input":"deepseek-v4.1-flash", "temperature":0.00, "stream":false, "vendor":{"model":"nested","big":9007199254740993,"flag":null} }`
			raw := `{ "model" : "` + tc.public + `"` + tail
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.public)
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: true})
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(raw, &req))
			info := relaycommon.GenRelayInfoResponses(c, &req)
			for _, attempt := range []struct{ mapping, want string }{
				{mapping, tc.first},
				{`{"deepseek-v4.1-flash":"b/latest"}`, tc.second},
				{`{"deepseek-v4.1-flash-1214":"deepseek/deepseek-v4.1-flash-1214"}`, tc.third},
				{"", tc.public},
			} {
				common.SetContextKey(c, constant.ContextKeyChannelModelMapping, attempt.mapping)
				_, body, closer, apiErr := PrepareResponsesRequest(c, info, &req)
				require.Nil(t, apiErr)
				wire, err := io.ReadAll(body)
				require.NoError(t, err)
				assert.Equal(t, `{ "model" : "`+attempt.want+`"`+tail, string(wire))
				assert.Equal(t, int64(len(wire)), body.Size())
				replay, err := body.NewReader()
				require.NoError(t, err)
				again, err := io.ReadAll(replay)
				require.NoError(t, err)
				assert.Equal(t, wire, again)
				require.NoError(t, replay.Close())
				require.NoError(t, closer.Close())
				assert.Equal(t, tc.public, req.Model)
				assert.Equal(t, tc.public, info.OriginModelName)
			}
		})
	}
}

func TestMappedPassthroughBodyFormats(t *testing.T) {
	const file = "--form\r\nContent-Disposition: form-data; name=\"image\"; filename=\"client.png\"\r\nContent-Type: image/png\r\n\r\n\x00client\xff\r\n"
	const field = "--form\r\nContent-Disposition: form-data; name=\"model\"\r\n\r\n"
	const end = "\r\n--form--\r\n"
	const gemini = `{ "contents":[{"parts":[{"text":"client"}]}], "unknown":true }`
	for _, tc := range []struct {
		format                 types.RelayFormat
		contentType, raw, want string
	}{
		{types.RelayFormatOpenAIImage, "multipart/form-data; boundary=form", file + field + "client" + end, file + field + "upstream" + end},
		{types.RelayFormatGemini, "application/json", gemini, gemini},
		{types.RelayFormatClaude, "application/json", `{"model":"client","metadata":{"model":"client"},"model":"stale"}`, `{"metadata":{"model":"client"},"model":"upstream"}`},
	} {
		t.Run(string(tc.format), func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.raw))
			c.Request.Header.Set("Content-Type", tc.contentType)
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			info := &relaycommon.RelayInfo{RelayFormat: tc.format, OriginModelName: "client", ChannelMeta: &relaycommon.ChannelMeta{IsModelMapped: true, UpstreamModelName: "upstream"}}
			storage, closer, apiErr := passthroughStorage(c, info)
			require.Nil(t, apiErr)
			got, err := storage.Bytes()
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
			require.NoError(t, closer.Close())
			source, err := common.GetBodyStorage(c)
			require.NoError(t, err)
			original, err := source.Bytes()
			require.NoError(t, err)
			assert.Equal(t, tc.raw, string(original))
		})
	}
}

func TestResponsesClientToolsCompatibility(t *testing.T) {
	const input = `[{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"files","tools":[{"type":"custom","name":"patch","format":{"type":"text"}}]}]},{"type":"message","role":"user","content":"hi"}]`
	for _, tc := range []struct {
		name    string
		channel int
		chat    bool
	}{
		{"claude-sonnet-5-5", constant.ChannelTypeAnthropic, false},
		{"gemini-4-neon", constant.ChannelTypeGemini, false},
		{"gemma-4-31b-it", constant.ChannelTypeAIand, true},
		{"kimi-k3", constant.ChannelTypeAIand, false},
		{"minimax-m2.5", constant.ChannelTypeOpenAI, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"model":"` + tc.name + `","stream":true,"tools":[{"type":"function","name":"search","strict":false}],"input":` + input + `}`
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.name)
			common.SetContextKey(c, constant.ContextKeyChannelType, tc.channel)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://upstream.example")
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.channel == constant.ChannelTypeAIand})
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal([]byte(raw), &req))
			info := relaycommon.GenRelayInfoResponses(c, &req)
			a, body, closer, e := PrepareResponsesRequest(c, info, &req)
			require.Nil(t, e)
			defer closer.Close()
			wire, err := io.ReadAll(body)
			require.NoError(t, err)
			assert.JSONEq(t, input, string(req.Input))
			v := gjson.ParseBytes(wire)
			url, err := a.GetRequestURL(info)
			require.NoError(t, err)
			if tc.channel == constant.ChannelTypeGemini {
				assert.Contains(t, url, ":streamGenerateContent?alt=sse")
				assert.Equal(t, "user", v.Get("contents.0.role").Str)
				assert.Equal(t, "files__patch", v.Get("tools.0.functionDeclarations.1.name").Str)
				return
			}
			assert.Len(t, v.Get("tools").Array(), 2)
			if tc.channel == constant.ChannelTypeAnthropic {
				assert.Contains(t, url, "/v1/messages")
				assert.Equal(t, "user", v.Get("messages.0.role").Str)
				assert.Equal(t, "files__patch", v.Get("tools.1.name").Str)
				return
			}
			if tc.chat {
				assert.Equal(t, "https://upstream.example/v1/chat/completions", url)
				assert.True(t, v.Get("stream_options.include_usage").Bool())
				assert.Equal(t, "files__patch", v.Get("tools.1.function.name").Str)
				assert.False(t, v.Get("input").Exists())
				assert.Equal(t, "user", v.Get("messages.0.role").Str)
			} else {
				assert.Equal(t, "files", v.Get("tools.1.name").Str)
				assert.Equal(t, "custom", v.Get("tools.1.tools.0.type").Str)
				assert.Equal(t, "message", v.Get("input.0.type").Str)
				assert.Equal(t, "false", v.Get("tools.0.strict").Raw)
			}
		})
	}
}

func TestNewAPIGeminiNativeResponses(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, RequestURLPath: "/v1/responses", IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeNewAPI, ApiType: constant.APITypeNewAPI, ChannelBaseUrl: "https://upstream.example", UpstreamModelName: "gemini-4-neon"}}
	for _, format := range []types.RelayFormat{"", types.RelayFormatGemini} {
		a := GetAdaptor(nativeTextAPIType(info, format))
		require.NotNil(t, a)
		a.Init(info)
		url, err := a.GetRequestURL(info)
		require.NoError(t, err)
		if format == "" {
			assert.Equal(t, "https://upstream.example/v1/responses", url)
			continue
		}
		assert.Contains(t, url, "/models/gemini-4-neon:streamGenerateContent?alt=sse")
		req, err := a.ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{Model: "gemini-4-neon", Input: []byte(`"hello"`)})
		require.NoError(t, err)
		assert.IsType(t, &dto.GeminiChatRequest{}, req)
		assert.Equal(t, constant.ChannelTypeNewAPI, info.ChannelType)
	}
}
