package service

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Estimate only the hold. The 2K/4K workers scale default and low
// output by pixel count (4224/16896 and 1088/4352). References and the
// prompt are shared by the batch. Actual usage prices the final invoice.
func imageReservationTokens(model, size, quality, prompt string, refs, count int) (billingexpr.TokenParams, error) {
	if refs < 0 || refs > dto.MaxImageN || count < 1 || count > dto.MaxImageN {
		return billingexpr.TokenParams{}, errors.New("invalid image quantity")
	}
	scale := 1.0
	if size != "" && size != "auto" {
		width, height, ok := strings.Cut(size, "x")
		w, ew := strconv.Atoi(width)
		h, eh := strconv.Atoi(height)
		if !ok || ew != nil || eh != nil || w < 1 || h < 1 || w > 4096 || h > 4096 {
			return billingexpr.TokenParams{}, errors.New("invalid GPT image dimensions")
		}
		scale = max(1.0, float64(w*h)/(1024*1024))
	}
	output := 1056 * scale
	switch quality {
	case "low":
		output = 272 * scale
	case "high", "hd", "xhigh", "max":
		output = 4224 * scale
	}
	t := billingexpr.TokenParams{P: float64(len(prompt)), Img: 4096 * float64(refs), C: output * float64(count)}
	t.Len = t.P + t.Img
	estimated := t
	estimateImageOutput(&estimated, model, "estimated", size, quality, count)
	t.C = max(t.C, estimated.C)
	t.ImgO = t.C
	return t, nil
}

func imageReferenceCount(c *gin.Context, req *dto.ImageRequest) int {
	refs := 0
	if c.Request != nil && c.Request.MultipartForm != nil {
		for name, files := range c.Request.MultipartForm.File {
			if name == "image" || name == "mask" || strings.HasPrefix(name, "image[") {
				refs += len(files)
			}
		}
	}
	for _, raw := range [][]byte{req.Image, req.Images, req.Mask} {
		v := gjson.ParseBytes(raw)
		if v.IsArray() {
			v.ForEach(func(_, _ gjson.Result) bool { refs++; return refs <= dto.MaxImageN })
		} else if v.Exists() && v.Type != gjson.Null {
			refs++
		}
	}
	return refs
}

// PrepareImageBillingForRequest reserves the effective outbound image quantity
// before each attempt, including channel retries and parameter overrides. The
// client request body stays frozen; only the independent quantity is refreshed.
func PrepareImageBillingForRequest(c *gin.Context, info *relaycommon.RelayInfo, count int, outbound *dto.ImageRequest) *types.NewAPIError {
	if count < 1 || count > dto.MaxImageN {
		return types.NewErrorWithStatusCode(fmt.Errorf("image_count must be an integer between 1 and %d", dto.MaxImageN), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	info.ImageRequestCount = count
	gpt := outbound != nil && strings.HasPrefix(info.GetBillingModelName(), "gpt-image-")
	if gpt {
		if c.Request != nil && c.Request.MultipartForm != nil {
			for _, field := range []string{"n", "size", "quality", "prompt"} {
				if len(c.Request.MultipartForm.Value[field]) > 1 {
					return types.NewErrorWithStatusCode(fmt.Errorf("duplicate image field: %s", field), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
				}
			}
		}
		info.ForcePreConsume = true
	}
	var quota, imageHold int
	var err error
	if snap := info.TieredBillingSnapshot; snap != nil && snap.BillingMode == "tiered_expr" {
		// Token-only image expressions must not acquire a quantity multiplier.
		if snap.EstimatedImageCount == nil && !gpt {
			return nil
		}
		request := billingexpr.RequestInput{}
		if info.BillingRequestInput != nil {
			request = *info.BillingRequestInput
		}
		request.ImageCount = &count
		cost, trace, runErr := billingexpr.RunExprByHashWithRequest(snap.ExprString, snap.ExprHash, billingexpr.TokenParams{
			P: float64(snap.EstimatedPromptTokens), C: float64(snap.EstimatedCompletionTokens), Len: float64(snap.EstimatedPromptTokens),
		}, request)
		if runErr != nil {
			return types.NewErrorWithStatusCode(runErr, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		beforeGroup := billingexpr.TokenQuotaBeforeGroup(cost, snap.QuotaPerUnit)
		if trace.BillingUnit != billingexpr.BillingUnitRequest && snap.PreConsumeMultiplier != 0 {
			beforeGroup *= snap.PreConsumeMultiplier
		}
		quota, err = billingexpr.QuotaRoundStrict(beforeGroup * info.PriceData.GroupRatioInfo.GroupRatio)
		if err == nil && gpt {
			tokens, e := imageReservationTokens(info.GetBillingModelName(), outbound.Size, outbound.Quality, outbound.Prompt, imageReferenceCount(c, outbound), count)
			if e != nil {
				return types.NewErrorWithStatusCode(e, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			frozen := *snap
			frozen.GroupRatio = info.PriceData.GroupRatioInfo.GroupRatio
			hold, e := billingexpr.ComputeTieredQuotaWithRequest(&frozen, tokens, request)
			if e != nil || hold.Clamp != nil || hold.ActualQuotaBeforeGroup < 0 {
				noteQuotaClamp(info, hold.Clamp)
				return types.NewErrorWithStatusCode(errors.New("invalid image reservation"), types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			// Keep the frozen pricing estimate separate from the larger hold:
			// retries must not compound it or turn it into a fixed charge.
			imageHold = hold.ActualQuotaAfterGroup
		}
		if err == nil {
			snap.EstimatedImageCount = trace.ImageCount
			snap.EstimatedQuotaBeforeGroup = beforeGroup
			snap.EstimatedQuotaAfterGroup = quota
			snap.EstimatedTier = trace.MatchedTier
			snap.EstimatedBillingUnit = trace.BillingUnit
			snap.EstimatedFixedPrice = trace.FixedPrice
			snap.GroupRatio = info.PriceData.GroupRatioInfo.GroupRatio
		}
	} else {
		quantity := 1
		if info.PriceData.UsePrice {
			quantity = count
		}
		// Overwrite the per-attempt ratio so a failed attempt cannot leak its
		// quantity into another channel.
		info.PriceData.AddOtherRatio("n", float64(quantity))
		base := info.ImageQuotaBeforeGroup
		if info.PriceData.UsePrice {
			base = info.PriceData.ModelPrice * common.QuotaPerUnit
		}
		quota, err = common.QuotaFromFloatStrict(info.PriceData.ApplyOtherRatiosToFloat(base * info.PriceData.GroupRatioInfo.GroupRatio))
	}
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	quota = max(quota, imageHold)
	info.PriceData.QuotaToPreConsume = quota
	if quota == 0 && info.Billing == nil {
		return nil
	}
	info.PriceData.FreeModel = false
	if info.Billing == nil {
		return PreConsumeBilling(c, quota, info)
	}
	if err := info.Billing.Reserve(quota); err != nil {
		var apiErr *types.NewAPIError
		if errors.As(err, &apiErr) {
			return apiErr
		}
		return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	info.FinalPreConsumedQuota = info.Billing.GetPreConsumedQuota()
	return nil
}

// NormalizeOpenAIImageUsage maps the OpenAI Images usage shape (input_tokens /
// output_tokens / input_tokens_details / output_tokens_details) onto the
// canonical prompt/completion fields. It is used only on the OpenAI image
// relay paths (generations/edits, streaming and non-streaming): the image
// API never returns prompt_tokens / completion_tokens, so the overwrite (=)
// semantics here are equivalent to the previous additive (+=) behavior while
// avoiding any future double-counting if both field sets are ever populated.
// Do not reuse this on chat/embedding paths without revisiting the overwrite
// semantics.
func NormalizeOpenAIImageUsage(usage *dto.Usage) {
	if usage == nil {
		return
	}
	if usage.InputTokens != 0 {
		usage.PromptTokens = usage.InputTokens
	}
	if usage.OutputTokens != 0 {
		usage.CompletionTokens = usage.OutputTokens
	}
	if usage.InputTokensDetails != nil {
		usage.PromptTokensDetails = usage.InputTokensDetails.Clone()
	}
	if usage.OutputTokensDetails != nil {
		usage.CompletionTokenDetails = *usage.OutputTokensDetails
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
}

// Some image workers mark usage as estimated and report the same output
// for every quality. Match OpenAI's GPT Image 2.6 calculator for explicit
// supported settings only. Keep the provider usage intact for reconciliation.
// https://developers.openai.com/api/docs/guides/image-generation#calculating-costs
func estimateImageOutput(tokens *billingexpr.TokenParams, model, semantic, size, quality string, count int) {
	if semantic != "estimated" || model != "gpt-image-2.6-sunburst" || tokens.C <= 0 || count < 1 || count > dto.MaxImageN {
		return
	}
	width, height, ok := strings.Cut(size, "x")
	w, errW := strconv.Atoi(width)
	h, errH := strconv.Atoi(height)
	if !ok || errW != nil || errH != nil || w <= 0 || h <= 0 || w > 3840 || h > 3840 || w%16 != 0 || h%16 != 0 {
		return
	}
	if w*h < 655360 || w*h > 8294400 || max(w, h) > 3*min(w, h) {
		return
	}
	var grid float64
	multiplier := 1.0
	switch quality {
	case "low":
		grid, multiplier = 16, 4.2
	case "medium":
		grid, multiplier = 24, 3.3
	case "high":
		grid = 48
	case "xhigh":
		grid = 64
	case "max":
		grid = 96
	default:
		return
	}
	short := math.RoundToEven(grid / (float64(max(w, h)) / float64(min(w, h))))
	patches := math.Ceil(grid * short * (2e6 + float64(w*h)) / 4e6)
	output := math.Ceil(patches*multiplier) * float64(count)
	tokens.C, tokens.ImgO = output, output
}
