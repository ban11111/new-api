package service

import (
	"bytes"
	"fmt"
	"io"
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

// ShouldCopyUpstreamHeader checks whether a given upstream response header
// should be copied to the client response. It returns false for Content-Length
// (managed separately) and X-Oneapi-Request-Id (to preserve the local instance
// ID). When the upstream header is X-Oneapi-Request-Id, the value is captured
// into the Gin context for later logging.
func ShouldCopyUpstreamHeader(c *gin.Context, k string, v []string) bool {
	if strings.EqualFold(k, "Content-Length") {
		return false
	}
	if strings.EqualFold(k, common.RequestIdKey) {
		if c != nil && c.GetString(common.UpstreamRequestIdKey) == "" {
			CaptureUpstreamRequestID(c, http.Header{common.RequestIdKey: v})
		}
		return false
	}
	return true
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
		for k, v := range src.Header {
			if !ShouldCopyUpstreamHeader(c, k, v) {
				continue
			}
			c.Writer.Header().Set(k, v[0])
		}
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
