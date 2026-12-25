package relay

import (
	"fmt"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
)

// PrepareResponsesRequest applies the same model, conversion and channel rules
// for HTTP and WebSocket requests. The caller closes closer after the attempt;
// the original BodyStorage remains available to subsequent retries.
// The returned adaptor retains route/conversion state for DoRequest/DoResponse.
func PrepareResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesRequest) (relaychannel.Adaptor, common.ReplayableBody, io.Closer, *types.NewAPIError) {
	info.InitChannelMeta(c)
	if info.RelayMode == relayconstant.RelayModeResponsesCompact &&
		!common.SupportsResponsesCompact(info.ChannelType, info.ApiType) {
		return nil, nil, nil, types.NewErrorWithStatusCode(
			fmt.Errorf("unsupported endpoint %q for api type %d", "/v1/responses/compact", info.ApiType),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	request, err := common.DeepCopy(req)
	if err != nil {
		return nil, nil, nil, types.NewError(fmt.Errorf("failed to copy responses request: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	if err := helper.ModelMappedHelper(c, info, request); err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if err := helper.ApplyReasoningModelSuffix(c, info, request); err != nil {
		return nil, nil, nil, newConvertRequestFailedError(c, info, err)
	}

	var native types.RelayFormat
	if info.RelayMode == relayconstant.RelayModeResponses && c.Request.Method == http.MethodPost {
		_, native = service.ResponsesRoute(info.UsingGroup, info.OriginModelName)
	}
	apiType := nativeTextAPIType(info, native)
	adaptor := GetAdaptor(apiType)
	if adaptor == nil {
		return nil, nil, nil, types.NewError(fmt.Errorf("invalid api type: %d", apiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	passThrough := model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled
	normalized := false
	if info.RelayMode == relayconstant.RelayModeResponses && c.Request.Method == http.MethodPost {
		if native != "" && (passThrough ||
			native == types.RelayFormatClaude && info.ChannelType != constant.ChannelTypeAnthropic ||
			native == types.RelayFormatGemini && apiType != constant.APITypeGemini) {
			return nil, nil, nil, types.NewErrorWithStatusCode(fmt.Errorf("incompatible native responses channel"), types.ErrorCodeInvalidApiType, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
		}

		// These deployments have no Responses endpoint, or reject even
		// top-level Codex tools. Select Chat before sending a billable request.
		var chat, chatWithTools bool
		moveTools := native != ""
		switch info.ChannelType {
		case constant.ChannelTypeAnthropic, constant.ChannelTypeGemini:
			moveTools = !passThrough
		case constant.ChannelTypeOpenAI:
			chat = info.OriginModelName == "minimax-m2.5" || info.OriginModelName == "qwen3-coder-next"
		case constant.ChannelTypeAIand:
			switch info.OriginModelName {
			case "gemma-4-31b-it", "glm-5.3", "qwen3.8-27b":
				chatWithTools = true
			case "kimi-k3", "kimi-k3.1-pro", "muse-spark-open", "nvidia-nemotron-3.5-transcribe-30b-a4b":
				moveTools = true
			}
		}
		if chat || chatWithTools || moveTools {
			normalized, err = service.NormalizeResponsesTools(request)
			if err != nil {
				return nil, nil, nil, newConvertRequestFailedError(c, info, err)
			}
		}
		if chat || chatWithTools && normalized {
			adaptor = &responsesChatAdaptor{Adaptor: adaptor}
			passThrough = false
		}
	}
	adaptor.Init(info)
	if err := service.PrepareImageTool(c, info, request); err != nil {
		return nil, nil, nil, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if passThrough {
		storage, closer, apiErr := passthroughStorage(c, info)
		if apiErr != nil {
			return nil, nil, nil, apiErr
		}
		if !normalized && service.ResponsesImageBridge(c) == nil {
			return adaptor, common.NewReplayableBodyReader(storage), closer, nil
		}
		defer closer.Close()
		raw, err := storage.Bytes()
		if err == nil {
			raw, err = sjson.SetRawBytes(raw, "tools", request.Tools)
		}
		if err == nil && normalized {
			raw, err = sjson.SetRawBytes(raw, "input", request.Input)
		}
		if err == nil && service.ResponsesImageBridge(c) != nil && len(request.ToolChoice) > 0 {
			raw, err = sjson.SetRawBytes(raw, "tool_choice", request.ToolChoice)
		}
		if err != nil {
			return nil, nil, nil, newConvertRequestFailedError(c, info, err)
		}
		body, owner, err := relaycommon.NewOutboundJSONBody(raw)
		if err != nil {
			return nil, nil, nil, newConvertRequestFailedError(c, info, err)
		}
		return adaptor, body, owner, nil
	}

	convertedRequest, err := adaptor.ConvertOpenAIResponsesRequest(c, info, *request)
	if err != nil {
		return nil, nil, nil, newConvertRequestFailedError(c, info, err)
	}
	relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)
	jsonData, err := common.Marshal(convertedRequest)
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	jsonData, apiErr := requestplugin.Outbound(c, info, jsonData)
	if apiErr != nil {
		return nil, nil, nil, apiErr
	}
	if len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			return nil, nil, nil, newAPIErrorFromParamOverride(err)
		}
	}
	if finalizer, ok := adaptor.(relaychannel.ResponsesRequestFinalizer); ok {
		jsonData, err = finalizer.FinalizeResponsesRequest(info, jsonData)
		if err != nil {
			return nil, nil, nil, newConvertRequestFailedError(c, info, err)
		}
	}
	// egress reads the body as it is sent, after the channel finalized it.
	if apiErr = requestplugin.Egress(c, info, jsonData); apiErr != nil {
		return nil, nil, nil, apiErr
	}

	logger.LogDebug(c, "requestBody: %s", jsonData)
	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return adaptor, body, closer, nil
}
