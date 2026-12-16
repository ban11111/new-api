package relay

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

// Each attempt starts from the immutable client body. Only the mapped copy
// belongs to the attempt. Egress policy must see the bytes we actually send.
func passthroughStorage(c *gin.Context, info *relaycommon.RelayInfo) (common.BodyStorage, io.Closer, *types.NewAPIError) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, nil, types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	closer := io.NopCloser(storage)
	if original := c.GetString("_original_multipart_ct"); original != "" {
		// A previous attempt may have rebuilt the form with a new boundary.
		c.Request.Header.Set("Content-Type", original)
	}
	// Gemini identifies the model in the URL. Never inject it into contents.
	if info.IsModelMapped && info.RelayFormat != types.RelayFormatGemini {
		raw, err := storage.Bytes()
		if err != nil {
			return nil, nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		var mapped []byte
		if c.ContentType() == "multipart/form-data" {
			mapped, err = mapMultipartModel(raw, c.GetHeader("Content-Type"), info.UpstreamModelName)
		} else {
			mapped, err = mappedJSONBody(raw, info.OriginModelName, info.UpstreamModelName)
		}
		if err != nil {
			return nil, nil, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		storage, err = common.CreateBodyStorage(mapped)
		if err != nil {
			return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		closer = storage
	}
	if apiErr := requestplugin.PassThrough(c, info, storage); apiErr != nil {
		_ = closer.Close()
		return nil, nil, apiErr
	}
	return storage, closer, nil
}

// Keep the original multipart boundaries, headers and file bytes. Locate
// each part by its raw length, never by searching for the model in file data.
func mapMultipartModel(raw []byte, contentType, model string) ([]byte, error) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" || strings.ContainsAny(model, "\r\n") {
		return nil, errors.New("invalid multipart model or boundary")
	}
	boundary := params["boundary"]
	reader := multipart.NewReader(bytes.NewReader(raw), boundary)
	delimiter := []byte("--" + boundary)
	var out bytes.Buffer
	offset, copied := 0, 0
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		size, err := io.Copy(io.Discard, part)
		if err != nil {
			return nil, err
		}
		if offset != 0 {
			offset += len("\r\n")
		}
		if offset >= len(raw) || !bytes.HasPrefix(raw[offset:], delimiter) {
			return nil, errors.New("invalid multipart boundary")
		}
		offset += len(delimiter)
		headerEnd := bytes.Index(raw[offset:], []byte("\r\n\r\n"))
		if headerEnd < 0 || headerEnd+4+int(size) > len(raw)-offset {
			return nil, errors.New("invalid multipart headers")
		}
		value := offset + headerEnd + 4
		offset = value + int(size)
		if !bytes.HasPrefix(raw[offset:], []byte("\r\n--"+boundary)) {
			return nil, errors.New("invalid multipart framing")
		}
		if part.FormName() != "model" || part.FileName() != "" {
			continue
		}
		out.Write(raw[copied:value])
		out.WriteString(model)
		copied = offset
	}
	if copied == 0 {
		return nil, errors.New("missing multipart model")
	}
	out.Write(raw[copied:])
	return out.Bytes(), nil
}

// mappedJSONBody returns RawBody unchanged unless the model was
// mapped, in which case only the "model" field is rewritten so unknown fields
// are preserved.
func mappedJSONBody(rawBody []byte, originModel, upstreamModel string) ([]byte, error) {
	if len(rawBody) == 0 {
		return nil, errors.New("empty request body")
	}
	if upstreamModel == "" || upstreamModel == originModel {
		return rawBody, nil
	}
	if !ojson.ValidBytes(rawBody) || !ojson.GetBytesNoCopy(rawBody, "@this").IsObject() {
		return nil, errors.New("request body must be a JSON object")
	}
	body := ojson.NewDoc(rawBody)
	if err := relaycommon.SetJSONMember(body, "", "model", upstreamModel); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

// Alpha Search and DeepSeek tools share a raw JSON transport. Passthrough
// skips parameter overrides and outbound edits just as it does for chat.
func prepareSearchBody(c *gin.Context, info *relaycommon.RelayInfo, raw []byte) (common.ReplayableBody, io.Closer, *types.NewAPIError) {
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		storage, closer, apiErr := passthroughStorage(c, info)
		if apiErr != nil {
			return nil, nil, apiErr
		}
		return common.NewReplayableBodyReader(storage), closer, nil
	}
	var apiErr *types.NewAPIError
	jsonData, err := mappedJSONBody(raw, info.OriginModelName, info.UpstreamModelName)
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}

	if jsonData, apiErr = requestplugin.Outbound(c, info, jsonData); apiErr != nil {
		return nil, nil, apiErr
	}
	if len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			return nil, nil, newAPIErrorFromParamOverride(err)
		}
	}
	if apiErr = requestplugin.Egress(c, info, jsonData); apiErr != nil {
		return nil, nil, apiErr
	}

	logger.LogDebug(c, "requestBody: %s", jsonData)
	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return body, closer, nil
}
