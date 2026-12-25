package relay

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAIandTranscription(t *testing.T) {
	service.InitHttpClient()
	batch, logConsume := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = batch, logConsume })
	const expr = `has(header("Content-Type"), "multipart/form-data") && c == 0 ? tier("transcription", p * 1.8) : tier("chat", p * 1.5625 + c * 1.25)`
	const path = "/v1/audio/transcriptions"
	const model = "nvidia-nemotron-3.5-transcribe-30b-a4b"
	const upstreamModel = "nvidia/NVIDIA-Nemotron-3.5-Transcribe-30B-A4B"
	// A half-second mono WAV, billed locally as one second (17 tokens).
	wav := append([]byte("RIFF\x64\x1f\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x40\x1f\x00\x00"), make([]byte, 8000)...)
	for _, tc := range []struct {
		name, format, response string
		passthrough            bool
		quota                  int
	}{
		{"mapped passthrough", "json", `{"text":"hello","usage":{"type":"duration","seconds":7}}`, true, 105},
		{"rebuilt form", "json", `{"text":"hello","usage":{"type":"duration","seconds":3}}`, false, 45},
		{"invalid duration", "json", `{"text":"hello","usage":{"type":"duration","seconds":3601}}`, true, 15},
		{"plain transcript resembling usage", "text", `{"usage":{"type":"duration","seconds":3600}}`, true, 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, path, r.URL.Path)
				if !assert.NoError(t, r.ParseMultipartForm(1<<20)) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				assert.Equal(t, upstreamModel, r.PostForm.Get("model"))
				assert.Equal(t, tc.format, r.PostForm.Get("response_format"))
				file, _, err := r.FormFile("file")
				if !assert.NoError(t, err) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				defer file.Close()
				got, err := io.ReadAll(file)
				assert.NoError(t, err)
				assert.Equal(t, wav, got)
				w.Header().Set("Content-Type", "application/json")
				if tc.format == "text" {
					w.Header().Set("Content-Type", "text/plain")
				}
				_, _ = io.WriteString(w, tc.response)
			}))
			t.Cleanup(upstream.Close)
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			require.NoError(t, writer.WriteField("model", model))
			require.NoError(t, writer.WriteField("response_format", tc.format))
			part, err := writer.CreateFormFile("file", "sample.wav")
			require.NoError(t, err)
			_, err = part.Write(wav)
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, path, &body)
			c.Request.Header.Set("Content-Type", writer.FormDataContentType())
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			c.Set("model_mapping", `{"`+model+`":"`+upstreamModel+`"}`)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, model)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAIand)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough})
			req, err := helper.GetAndValidateRequest(c, types.RelayFormatOpenAIAudio)
			require.NoError(t, err)
			info := relaycommon.GenRelayInfoOpenAIAudio(c, req)
			estimate, err := service.CountRequestToken(c, req.GetTokenCountMeta(), info)
			require.NoError(t, err)
			require.Equal(t, 17, estimate)
			info.SetEstimatePromptTokens(estimate)
			input, err := helper.ResolveIncomingBillingExprRequestInput(c, info, false)
			require.NoError(t, err)
			info.BillingRequestInput = &input
			info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), GroupRatio: 1, QuotaPerUnit: 500000}
			settlement := &recordedSettlement{}
			info.Billing = settlement
			require.Nil(t, AudioHelper(c, info))
			assert.Equal(t, []int{tc.quota}, settlement.settled)
			assert.Equal(t, tc.response, recorder.Body.String())
		})
	}
}
