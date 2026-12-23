package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	hostdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// A managed group opts into a specific supplier. The caller cannot select the
// image channel, its credentials, the purchase model or the number of images.
type imageToolRoute struct {
	Channel              int
	Group, Model, Origin string
	Alternate            *imageToolRoute
}

// The catalog pins both destinations. Enabling another channel in the same
// group must never grant it access to reference images from a text API key.
func (r imageToolRoute) channels(used []string, filters []hostdto.ChannelFilter) []*model.Channel {
	var pool []*model.Channel
	for _, target := range []*imageToolRoute{&r, r.Alternate} {
		if target == nil || slices.Contains(used, strconv.Itoa(target.Channel)) || !model.IsChannelEnabledForGroupModel(r.Group, r.Model, target.Channel) {
			continue
		}
		ch, err := model.CacheGetChannel(target.Channel)
		if err != nil || ch == nil || ch.Status != common.ChannelStatusEnabled || ch.Type != constant.ChannelTypeOpenAI || strings.TrimRight(ch.GetBaseURL(), "/") != target.Origin {
			continue
		}
		if ok, _ := model.ChannelSatisfiesFilters(ch, r.Model, filters); ok {
			pool = append(pool, ch)
		}
	}
	if len(pool) == 2 {
		a, b := pool[0], pool[1]
		chooseB := b.GetPriority() > a.GetPriority()
		if b.GetPriority() == a.GetPriority() {
			wa, wb := float64(a.GetWeight()), float64(b.GetWeight())
			chooseB = rand.Float64()*(wa+wb) < wb
		}
		if chooseB {
			pool[0], pool[1] = b, a
		}
	}
	return pool
}

func managedImagePair(group, name string) *imageToolRoute {
	if strings.HasPrefix(name, "gpt-image-") {
		for _, g := range textCatalog {
			if r := g.ImageGeneration; r != nil && r.Alternate != nil && r.Group == group && r.Model == name {
				return r
			}
		}
	}
	return nil
}

func retryImageStatus(status int) bool {
	return (status == 401 || status == 402 || status == 429 || status >= 500 && status < 600) && operation_setting.ShouldRetryByStatusCode(status)
}

const imageFunction = "starlace_generate_image"
const imageBridgeKey = "responses.image.bridge"
const imageSchema = `{"type":"function","name":"starlace_generate_image","description":"Generate one image when the user requests artwork or a picture. Provide a self-contained visual prompt with the requested details. The server returns the finished image.","strict":true,"parameters":{"type":"object","properties":{"prompt":{"type":"string"}},"required":["prompt"],"additionalProperties":false}}`

type ResponsesImageTool struct {
	route                 imageToolRoute
	attempts              []int
	edit                  *editInput
	store                 bool
	chooseAction          bool
	pricePerThousand      float64
	imageQuota            int
	imageHold, shortfall  int
	imageTier             string
	imageTokens           billingexpr.TokenParams
	reportedOutput        int
	imageRatio            float64
	tools, choice         []byte
	size, quality, format string
	index                 int
	itemID                string
	result                []byte
	failure               string
	imageOnlyCompleted    bool
}

// ResponsesImageBridge is scoped to a single attempt, including on a reused socket.
func ResponsesImageBridge(c *gin.Context) *ResponsesImageTool {
	v, _ := c.Get(imageBridgeKey)
	b, _ := v.(*ResponsesImageTool)
	return b
}

func PrepareImageTool(c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesRequest) error {
	c.Set(imageBridgeKey, nil)
	group := textCatalog[info.UsingGroup]
	route := group.ImageGeneration
	if route == nil || len(group.Models[info.OriginModelName]) == 0 || !strings.HasPrefix(info.OriginModelName, "gpt-") || len(req.Tools) == 0 {
		return nil
	}
	tools := gjson.ParseBytes(req.Tools).Array()
	index := -1
	for i, t := range tools {
		if t.Get("type").Str == dto.BuildInToolImageGeneration {
			if index >= 0 {
				return errors.New("only one image_generation tool is supported")
			}
			index = i
		}
	}
	if index < 0 {
		return nil
	}
	for _, t := range tools {
		if t.Get("name").Str == imageFunction {
			return errors.New("reserved image tool name")
		}
	}
	tool := tools[index]
	size, quality, format := tool.Get("size").Str, tool.Get("quality").Str, tool.Get("output_format").Str
	if !slices.Contains([]string{"", "auto", "2048x2048", "4096x4096", "1024x1024", "1024x1536", "1536x1024"}, size) ||
		!slices.Contains([]string{"", "auto", "low", "medium", "high"}, quality) ||
		!slices.Contains([]string{"", "png", "jpeg", "webp"}, format) ||
		!slices.Contains([]string{"", "auto", "generate", "edit"}, tool.Get("action").Str) ||
		tool.Get("n").Exists() || tool.Get("input_image_mask").Type != gjson.Null {
		return errors.New("unsupported image_generation options")
	}
	if size == "" || size == "auto" {
		size = "1024x1024"
	}
	if format == "" {
		format = "png"
	}
	b := &ResponsesImageTool{route: *route, tools: req.Tools, choice: req.ToolChoice, size: size, quality: quality, format: format, index: -1}
	b.store = gjson.ParseBytes(req.Store).Type == gjson.True
	value, _ := c.Get(editInputKey)
	b.edit, _ = value.(*editInput)
	schema := []byte(imageSchema)
	if b.edit != nil && c.Request.URL.Path == "/pg/responses" && tool.Get("action").Str == "auto" {
		b.chooseAction = true
		schema = []byte(`{"type":"function","name":"starlace_generate_image","description":"Create one new image (generate), or modify the supplied latest image (edit). Use generate unless the user wants to preserve or change the reference. Give a standalone visual description for a new image or specify changes for an edit.","strict":true,"parameters":{"type":"object","properties":{"action":{"type":"string","enum":["generate","edit"]},"prompt":{"type":"string"}},"required":["action","prompt"],"additionalProperties":false}}`)
	} else if b.edit != nil {
		schema, _ = sjson.SetBytes(schema, "description", "Edit the supplied reference image(s) according to the user's instructions. Describe the requested changes and preserve all other details. The server supplies the originals and returns the edited image.")
	} else if tool.Get("action").Str == "edit" {
		return errors.New("image edit requires a reference image")
	}
	var err error
	req.Tools, err = sjson.SetRawBytes(req.Tools, strconv.Itoa(index), schema)
	if err != nil {
		return err
	}
	choice := gjson.ParseBytes(req.ToolChoice)
	if choice.Get("type").Str == dto.BuildInToolImageGeneration {
		req.ToolChoice = []byte(`{"type":"function","name":"starlace_generate_image"}`)
	} else if choice.Str == "none" || choice.IsObject() {
		// Never execute an internal call when the client selected another tool.
		b.failure = "image tool not selected"
	}
	c.Set(imageBridgeKey, b)
	return nil
}

// The original tool declaration is restored in responses. Function argument
// deltas are internal; only a completed call may start a paid generation.
func (b *ResponsesImageTool) Rewrite(c *gin.Context, info *relaycommon.RelayInfo, raw []byte, stream bool) []byte {
	if b == nil || !gjson.ValidBytes(raw) {
		return raw
	}
	root := gjson.ParseBytes(raw)
	prefix := ""
	if stream {
		kind := root.Get("type").Str
		index := int(root.Get("output_index").Int())
		switch kind {
		case "response.function_call_arguments.delta", "response.function_call_arguments.done":
			if b.index == index || root.Get("name").Str == imageFunction {
				return nil
			}
			return raw
		case "response.output_item.added", "response.output_item.done":
			item := root.Get("item")
			if item.Get("type").Str != "function_call" || item.Get("name").Str != imageFunction {
				return raw
			}
			if kind == "response.output_item.done" && b.result != nil && b.index == index {
				return nil
			}
			out := b.output(c, info, item, index, kind == "response.output_item.done")
			raw, _ = sjson.SetRawBytes(raw, "item", out)
			return raw
		}
		if !root.Get("response").IsObject() {
			return raw
		}
		prefix = "response."
	}
	if root.Get(prefix + "tools").Exists() {
		raw, _ = sjson.SetRawBytes(raw, prefix+"tools", b.tools)
	}
	if root.Get(prefix + "tool_choice").Exists() {
		choice := b.choice
		if len(choice) == 0 {
			choice = []byte(`"auto"`)
		}
		raw, _ = sjson.SetRawBytes(raw, prefix+"tool_choice", choice)
	}
	status := root.Get(prefix + "status").Str
	complete := (!stream || root.Get("type").Str == "response.completed" || root.Get("type").Str == "response.done") && (status == "" || status == "completed") && !root.Get(prefix+"error").IsObject()
	items := root.Get(prefix + "output").Array()
	imageOnly := complete
	imageCalls := 0
	for i, item := range items {
		if item.Get("type").Str == "reasoning" {
			continue
		}
		if item.Get("type").Str != "function_call" || item.Get("name").Str != imageFunction {
			imageOnly = false
			continue
		}
		out := b.output(c, info, item, i, complete)
		var err error
		raw, err = sjson.SetRawBytes(raw, prefix+"output."+strconv.Itoa(i), out)
		imageCalls++
		imageOnly = imageOnly && err == nil && i == b.index && len(out) > 0
	}
	if complete {
		b.imageOnlyCompleted = imageOnly && imageCalls == 1 && b.failure == "" && len(b.result) > 0
	}
	if complete && b.failure == "" && b.result != nil && b.store {
		b.remember(c, root.Get(prefix+"id").Str, b.itemID)
	}
	if complete && b.failure != "" && b.index >= 0 {
		raw, _ = sjson.SetBytes(raw, prefix+"status", "failed")
		raw, _ = sjson.SetBytes(raw, prefix+"error", gin.H{"code": "image_generation_failed", "message": b.failure})
		if stream {
			raw, _ = sjson.SetBytes(raw, "type", "response.failed")
		}
	}
	return raw
}

func (b *ResponsesImageTool) output(c *gin.Context, info *relaycommon.RelayInfo, item gjson.Result, index int, done bool) []byte {
	if b.index < 0 {
		b.index = index
		b.itemID = "ig_" + common.GetUUID()
	}
	out := gin.H{"type": dto.ResponsesOutputTypeImageGenerationCall, "id": b.itemID, "status": "in_progress"}
	if b.index != index {
		out["id"] = "ig_" + strconv.Itoa(index) + "_" + b.itemID
		out["status"] = "failed"
	} else if b.result != nil {
		return b.result
	} else if done {
		args := item.Get("arguments")
		prompt := strings.TrimSpace(gjson.Get(args.String(), "prompt").Str)
		if b.chooseAction {
			switch gjson.Get(args.String(), "action").Str {
			case "generate":
				b.edit = nil
			case "edit": // Keep the supplied reference.
			default:
				b.failure = "invalid image action"
			}
		}
		if len(prompt) == 0 || len(prompt) > 32000 || !gjson.Valid(args.String()) || !slices.Contains([]string{"", "completed"}, item.Get("status").Str) {
			b.failure = "invalid image generation prompt"
		}
		if b.failure == "" {
			data, err := b.generate(c, info, prompt)
			if err != nil {
				b.failure = err.Error()
			} else {
				out["status"] = "completed"
				out["result"] = data
				if b.store {
					b.remember(c, b.itemID, "data:image/"+b.format+";base64,"+data)
				}
				out["action"] = "generate"
				if b.edit != nil {
					out["action"] = "edit"
				}
				out["size"] = b.size
				out["output_format"] = b.format
				out["revised_prompt"] = prompt
			}
		}
		if b.failure != "" {
			out["status"] = "failed"
		}
		b.result, _ = common.Marshal(out)
		return b.result
	}
	data, _ := common.Marshal(out)
	return data
}

// Estimate only the hold. Supplier usage still determines the invoice.
// The square 2K/4K workers scale their default and low output by pixel
// count (4224/16896 and 1088/4352). Budget uncached references separately.
func (b *ResponsesImageTool) reservationTokens(prompt string) billingexpr.TokenParams {
	scale := 1.0
	switch b.size {
	case "1024x1536", "1536x1024":
		scale = 1.5
	case "2048x2048":
		scale = 4
	case "4096x4096":
		scale = 16
	}
	output := 1056 * scale
	switch b.quality {
	case "low":
		output = 272 * scale
	case "high":
		output = 4224 * scale
	}
	t := billingexpr.TokenParams{P: float64(len(prompt)), C: output, ImgO: output}
	if b.edit != nil {
		t.Img = 4096 * float64(len(b.edit.images))
		if b.edit.mask != "" {
			t.Img += 4096
		}
	}
	t.Len = t.P + t.Img
	// Some workers report estimated usage, priced by the existing calculator.
	estimated := t
	estimateImageOutput(&estimated, b.route.Model, "estimated", b.size, b.quality, 1)
	t.C = max(t.C, estimated.C)
	t.ImgO = t.C
	return t
}

func (b *ResponsesImageTool) generate(c *gin.Context, info *relaycommon.RelayInfo, prompt string) (string, error) {
	r := b.route
	unavailable := errors.New("image channel unavailable")
	channels := r.channels(nil, nil)
	if c.Request.Context().Err() != nil || len(channels) == 0 {
		return "", unavailable
	}
	// Reserve the fixed leaf with zero usage. Re-evaluate this same snapshot
	// only after a valid image is available, independently of the text model.
	expr, ok := billing_setting.GetBillingExpr(r.Model)
	if !ok || billing_setting.GetBillingMode(r.Model) != billing_setting.BillingModeTieredExpr {
		return "", errors.New("image pricing unavailable")
	}
	params := gin.H{"model": r.Model, "size": b.size, "output_format": b.format, "n": 1}
	if b.quality != "" {
		params["quality"] = b.quality
	}
	scalar, err := common.Marshal(params)
	if err != nil {
		return "", unavailable
	}
	count := 1
	input := billingexpr.RequestInput{Body: scalar, ImageCount: &count}
	policy := common.CurrentLinePricing()
	// A discount specific to the parent text model does not price the image.
	b.imageRatio = info.PriceData.GroupRatioInfo.GroupRatio / policy.ModelMultiplier(info.UsingGroup, info.GetBillingModelName()) * policy.ModelMultiplier(info.UsingGroup, r.Model)
	snap := billingexpr.BillingSnapshot{ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), GroupRatio: b.imageRatio, QuotaPerUnit: common.QuotaPerUnit}
	cost, trace, err := billingexpr.RunExprByHashWithRequest(expr, snap.ExprHash, billingexpr.TokenParams{}, input)
	if err != nil || trace.BillingUnit != billingexpr.BillingUnitRequest || cost < 0 || math.IsInf(cost, 0) || math.IsNaN(cost) || snap.QuotaPerUnit <= 0 {
		return "", errors.New("invalid image generation price")
	}
	quota, err := common.QuotaRoundStrict(billingexpr.TokenQuotaBeforeGroup(cost, snap.QuotaPerUnit) * snap.GroupRatio)
	if err != nil {
		return "", errors.New("invalid image generation price")
	}
	snap.EstimatedTier = trace.MatchedTier
	hold, err := billingexpr.ComputeTieredQuotaWithRequest(&snap, b.reservationTokens(prompt), input)
	if err != nil || hold.Clamp != nil || hold.ActualQuotaBeforeGroup < 0 {
		noteQuotaClamp(info, hold.Clamp)
		return "", errors.New("invalid image reservation")
	}
	budget := max(quota, hold.ActualQuotaAfterGroup)
	if budget > 0 {
		info.ForcePreConsume = true
		reserved := 0
		if info.Billing != nil {
			reserved = info.Billing.GetPreConsumedQuota()
		}
		if reserved > common.MaxQuota-budget || PreConsumeBilling(c, reserved+budget, info) != nil {
			return "", errors.New("insufficient quota for image generation")
		}
		b.imageHold = budget
	}
	params["prompt"] = prompt
	ctx, cancel := context.WithTimeout(c.Request.Context(), 180*time.Second)
	defer cancel()
	path, contentType := "/v1/images/generations", "application/json"
	var data []byte
	if b.edit != nil {
		path = "/v1/images/edits"
		data, contentType, err = b.edit.multipart(ctx, params)
	} else {
		data, err = common.Marshal(params)
	}
	if err != nil {
		return "", errors.New("invalid image request or reference image")
	}
	// Both attempts share the same body, deadline and preauthorization. The
	// first valid image settles the tool exactly once, on the winning channel.
	for _, ch := range channels {
		if ctx.Err() != nil {
			return "", unavailable
		}
		b.route.Channel, b.route.Origin = ch.Id, strings.TrimRight(ch.GetBaseURL(), "/")
		b.attempts = append(b.attempts, ch.Id)
		var raw []byte
		var retry bool
		raw, retry, err = fetchToolImage(ctx, ch, path, contentType, data)
		if err != nil {
			if retry {
				continue
			}
			return "", err
		}
		for _, item := range gjson.GetBytes(raw, "data").Array() {
			if result := item.Get("b64_json").Str; result != "" {
				cfg, format, clean, err := DecodeBase64ImageData(result)
				if err == nil && cfg.Width <= 4096 && cfg.Height <= 4096 && slices.Contains([]string{"jpeg", "png", "webp"}, format) {
					if _, _, err := image.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(clean))); err != nil {
						continue
					}
					b.settleImage(info, &snap, input, quota, cost, raw)
					b.format = format
					b.size = fmt.Sprintf("%dx%d", cfg.Width, cfg.Height)
					return clean, nil
				}
			}
		}
		err = errors.New("image channel returned no valid image")
	}
	return "", err
}

func fetchToolImage(ctx context.Context, ch *model.Channel, path, contentType string, data []byte) ([]byte, bool, error) {
	unavailable := errors.New("image channel unavailable")
	key, _, keyErr := ch.GetNextEnabledKey()
	if keyErr != nil || key == "" {
		return nil, true, unavailable
	}
	settings := ch.GetSetting()
	client, err := GetHttpClientWithProxySettings(settings.Proxy, settings)
	if err != nil {
		return nil, true, unavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(ch.GetBaseURL(), "/")+path, bytes.NewReader(data))
	if err != nil {
		return nil, true, unavailable
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+key)
	isolated := *client
	isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := isolated.Do(req)
	if err != nil {
		return nil, ctx.Err() == nil && !errors.Is(err, context.DeadlineExceeded), unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, retryImageStatus(resp.StatusCode), fmt.Errorf("image generation returned HTTP %d", resp.StatusCode)
	}
	const maxBody = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(raw) > maxBody || !gjson.ValidBytes(raw) {
		return nil, true, errors.New("invalid image generation response")
	}
	if gjson.GetBytes(raw, "error").IsObject() {
		return nil, false, errors.New("image channel rejected request")
	}
	return raw, false, nil
}

// Image tokens belong to the image invoice only. Never merge them into the
// parent Responses usage, which has its own independent text settlement.
func (b *ResponsesImageTool) settleImage(info *relaycommon.RelayInfo, snap *billingexpr.BillingSnapshot, input billingexpr.RequestInput, reserved int, floor float64, raw []byte) {
	b.imageQuota = reserved
	b.imageTier = snap.EstimatedTier
	b.pricePerThousand = floor / 1000
	var usage dto.Usage
	data := gjson.GetBytes(raw, "usage")
	if !data.IsObject() || common.UnmarshalJsonStr(data.Raw, &usage) != nil {
		return
	}
	NormalizeOpenAIImageUsage(&usage)
	details := usage.PromptTokensDetails
	if usage.PromptTokens < 0 || usage.CompletionTokens < 0 || details.ImageTokens < 0 || details.ImageTokens > usage.PromptTokens || details.CachedTokens < 0 || details.CachedTokens > usage.PromptTokens {
		return
	}
	b.imageTokens = BuildTieredTokenParams(&usage, false, billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash))
	b.reportedOutput = usage.CompletionTokens
	estimateImageOutput(&b.imageTokens, b.route.Model, usage.UsageSemantic, b.size, b.quality, 1)
	result, err := billingexpr.ComputeTieredQuotaWithRequest(snap, b.imageTokens, input)
	if err != nil {
		return
	}
	noteQuotaClamp(info, result.Clamp)
	if result.ActualQuotaAfterGroup < reserved {
		return
	}
	b.imageQuota = result.ActualQuotaAfterGroup
	b.imageTier = result.MatchedTier
	b.pricePerThousand = decimal.NewFromFloat(result.ActualQuotaBeforeGroup).Mul(decimal.NewFromInt(1000)).Div(decimal.NewFromFloat(snap.QuotaPerUnit)).InexactFloat64()
}
