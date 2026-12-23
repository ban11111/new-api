package service

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
)

func CloseResponseBodyGracefully(httpResponse *http.Response) {
	if httpResponse == nil || httpResponse.Body == nil {
		return
	}
	err := httpResponse.Body.Close()
	if err != nil {
		common.SysError(common.LogText("failed to close response body: %s", err.Error()))
	}
}

// CaptureUpstreamRequestID keeps the provider reference separate from the
// gateway request ID and retry index. A returned ID is not proof of delivery.
func CaptureUpstreamRequestID(c *gin.Context, headers http.Header) {
	c.Set(common.UpstreamRequestIdKey, "")
	names := []string{common.RequestIdKey, "X-Request-Id", "Request-Id", "X-Amzn-Requestid", "X-Ms-Request-Id", "X-Goog-Request-Id"}
candidate:
	for _, name := range names {
		values := headers.Values(name)
		if len(values) != 1 {
			continue
		}
		id := values[0]
		if id == "" || len(id) > 128 || strings.HasPrefix(strings.ToLower(id), "sk-") || id == c.GetString(common.RequestIdKey) {
			continue
		}
		if c.Request != nil {
			for _, key := range names {
				if slices.Contains(c.Request.Header.Values(key), id) {
					continue candidate
				}
			}
			if slices.Contains(c.Request.Header.Values("X-Client-Request-Id"), id) {
				continue
			}
		}
		if strings.IndexFunc(id, func(r rune) bool {
			return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || strings.ContainsRune("-_.:", r))
		}) >= 0 {
			continue
		}
		c.Set(common.UpstreamRequestIdKey, id)
		value, _ := c.Get(shadowKey)
		if meter, ok := value.(*TextShadow); ok && meter != nil && len(meter.bundle.Attempts) > 0 {
			attempt := &meter.bundle.Attempts[len(meter.bundle.Attempts)-1]
			attempt.UpstreamRequestID = id
			attempt.RequestIDHeader = name
		}
		return
	}
}

// CopyPublicHeaders preserves the gateway identity and captures the provider
// reference internally. Do not mutate headers used by diagnostics.
func CopyPublicHeaders(c *gin.Context, h http.Header, stream bool) {
	if c.GetString(common.UpstreamRequestIdKey) == "" {
		CaptureUpstreamRequestID(c, h)
	}
	if v := h.Values("X-Reasoning-Included"); len(v) == 1 && (v[0] == "true" || v[0] == "false") {
		c.Header("X-Reasoning-Included", v[0])
	}
	if stream {
		return
	}
	media, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil {
		return
	}
	switch media {
	case "application/json", "application/octet-stream", "text/event-stream", "text/plain", "text/vtt", "application/x-subrip", "audio/mpeg", "audio/mp3", "audio/wav", "audio/x-wav", "audio/ogg", "audio/opus", "audio/flac", "audio/aac", "audio/pcm", "audio/mp4", "audio/webm", "image/jpeg", "image/png", "image/webp", "video/mp4":
		if media == "text/plain" && strings.EqualFold(params["charset"], "utf-8") {
			media += "; charset=utf-8"
		}
		c.Header("Content-Type", media)
	}
}

func IOCopyBytesGracefully(c *gin.Context, src *http.Response, data []byte) {
	if c.Writer == nil {
		return
	}

	data = relaycommon.PublicResponseBody(c, data)
	body := io.NopCloser(bytes.NewBuffer(data))

	// We shouldn't set the header before we parse the response body, because the parse part may fail.
	// And then we will have to send an error response, but in this case, the header has already been set.
	// So the httpClient will be confused by the response.
	// For example, Postman will report error, and we cannot check the response at all.
	if src != nil {
		CopyPublicHeaders(c, src.Header, false)
	}

	// set Content-Length header manually BEFORE calling WriteHeader
	c.Writer.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))

	// Write header with status code (this sends the headers)
	if src != nil {
		c.Writer.WriteHeader(src.StatusCode)
	} else {
		c.Writer.WriteHeader(http.StatusOK)
	}

	_, err := io.Copy(c.Writer, body)
	if err != nil {
		logger.LogError(c, common.LogText("failed to copy response body: %s", err.Error()))
	}
	c.Writer.Flush()
}
