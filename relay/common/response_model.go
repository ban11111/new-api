package common

import (
	"bytes"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

type publicModel struct {
	name   string
	format types.RelayFormat
}

// PublicResponseBody rewrites only protocol model declarations, on a copy.
// Accounting and model observation keep the original upstream data.
// Never create missing fields on deltas, or rewrite tool payloads or metadata.
func PublicResponseBody(c *gin.Context, data []byte) []byte {
	model, ok := common.GetContextKeyType[publicModel](c, constant.ContextKeyPublicResponseModel)
	if !ok || model.name == "" || !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return data
	}
	path := "model"
	switch model.format {
	case types.RelayFormatOpenAI, types.RelayFormatEmbedding, types.RelayFormatRerank,
		types.RelayFormatOpenAIImage, types.RelayFormatOpenAIAudio:
		// These protocols declare the model at the top level.
	case types.RelayFormatGemini:
		path = "modelVersion"
	case types.RelayFormatClaude:
		if ojson.GetBytesNoCopy(data, "type").Str == "message_start" {
			path = "message.model"
		}
	case types.RelayFormatOpenAIResponses, types.RelayFormatOpenAIResponsesCompaction:
		if strings.HasPrefix(ojson.GetBytesNoCopy(data, "type").Str, "response.") {
			path = "response.model"
		}
	default:
		return data
	}
	current := ojson.GetBytesNoCopy(data, path)
	if current.Type != ojson.String || current.Str == model.name {
		return data
	}
	patched, err := ojson.SetBytes(data, path, model.name)
	if err != nil {
		return data
	}
	return patched
}

// ResponseModel records upstream declarations before response conversion. It is
// diagnostic only: it must never change routing, pricing, or downstream output.
// Only the three names are stored; whether they disagree is computed on demand
// so every consumer applies the current comparison rule to old rows as well.
type ResponseModel struct {
	RequestedModel string `json:"requested_model"`
	UpstreamModel  string `json:"upstream_model"`
	ReturnedModel  string `json:"returned_model"`
}

// matches reports whether an upstream declaration is compatible with the
// requested or upstream model: equal ignoring case, a dated or variant name
// that extends it, or the same name behind a provider path such as
// "deepseek/deepseek-v4.1-flash".
func (r *ResponseModel) matches(model string) bool {
	returned := strings.ToLower(model)
	for _, expected := range []string{r.RequestedModel, r.UpstreamModel} {
		expected = strings.ToLower(expected)
		// DeepSeek Flash snapshots are separate public products. A date
		// after the rolling ID must not suppress the mismatch warning.
		base := expected[strings.LastIndexByte(expected, '/')+1:]
		if strings.HasPrefix(base, "deepseek-") && strings.HasSuffix(base, "-flash") {
			if suffix, ok := strings.CutPrefix(returned, expected+"-"); ok && len(suffix) > 0 && suffix[0] >= '0' && suffix[0] <= '9' {
				continue
			}
		}
		if expected != "" && (strings.HasPrefix(returned, expected) || strings.HasSuffix(returned, expected)) {
			return true
		}
	}
	return false
}

// Mismatch reports whether the retained upstream declaration disagrees with
// both the requested and upstream models.
func (r *ResponseModel) Mismatch() bool {
	return r != nil && r.ReturnedModel != "" && !r.matches(r.ReturnedModel)
}

// ObserveResponseModel retains the first differing model for inspection, with
// mismatches taking priority over provider-path, prefix, or case-only
// differences. A later matching or empty event cannot erase it. Only observe
// upstream declarations, never models synthesized by a response converter.
func (info *RelayInfo) ObserveResponseModel(model string) {
	if info == nil || strings.TrimSpace(model) == "" {
		return
	}
	if info.ResponseModel == nil {
		info.ResponseModel = &ResponseModel{
			RequestedModel: info.OriginModelName,
			UpstreamModel:  info.GetUpstreamModelName(),
		}
	}
	observation := info.ResponseModel
	if observation.Mismatch() {
		return
	}
	if observation.matches(model) && observation.ReturnedModel != "" &&
		observation.ReturnedModel != observation.RequestedModel && observation.ReturnedModel != observation.UpstreamModel {
		return
	}
	observation.ReturnedModel = model
}
