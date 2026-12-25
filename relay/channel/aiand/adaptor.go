package aiand

import (
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/newapi"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// AIand serves Chat Completions, Responses and Messages in their native
// formats and lists the models available to each key at /v1/models.
type Adaptor struct {
	newapi.Adaptor
}

func (a *Adaptor) GetChannelName() string {
	return "aiand"
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	if info.RelayMode != relayconstant.RelayModeAudioTranscription {
		return a.Adaptor.ConvertAudioRequest(c, info, request)
	}
	return (&openai.Adaptor{}).ConvertAudioRequest(c, info, request)
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (any, error) {
	if info.RelayMode == relayconstant.RelayModeAudioTranscription {
		// Preserve the multipart boundary of the actual body, including passthrough.
		return channel.DoFormRequest(a, c, info, body)
	}
	return a.Adaptor.DoRequest(c, info, body)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	if info.RelayMode != relayconstant.RelayModeAudioTranscription {
		return a.Adaptor.DoResponse(c, resp, info)
	}
	defer service.CloseResponseBodyGracefully(resp)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}

	// AIand reports whole billed seconds for JSON, never for plain transcripts.
	// https://docs.aiand.com/api/audio-transcriptions/
	tokens := info.GetEstimatePromptTokens()
	local := true
	req, _ := info.Request.(*dto.AudioRequest)
	if req != nil && (req.ResponseFormat == "" || req.ResponseFormat == "json") {
		var result struct {
			Usage struct {
				Type    string `json:"type"`
				Seconds int    `json:"seconds"`
			} `json:"usage"`
		}
		if common.Unmarshal(body, &result) == nil && result.Usage.Type == "duration" && result.Usage.Seconds >= 1 && result.Usage.Seconds <= 3600 {
			tokens = service.TranscriptionTokens(float64(result.Usage.Seconds))
			local = false
		}
	}
	common.SetContextKey(c, constant.ContextKeyLocalCountTokens, local)
	service.IOCopyBytesGracefully(c, resp, body)
	return &dto.Usage{PromptTokens: tokens, TotalTokens: tokens}, nil
}
