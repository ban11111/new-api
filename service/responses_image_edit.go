package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const editInputKey = "responses.image.sources"
const maxEditBytes = 16 << 20

type editInput struct {
	images []string
	mask   string
}

func imageCacheKey(c *gin.Context, id string) string {
	user, token := common.GetContextKeyInt(c, constant.ContextKeyUserId), common.GetContextKeyInt(c, constant.ContextKeyTokenId)
	if user <= 0 || token <= 0 || len(id) > 200 || !(strings.HasPrefix(id, "ig_") || strings.HasPrefix(id, "resp_")) {
		return ""
	}
	return fmt.Sprintf("responses:image:%d:%d:%s", user, token, id)
}

// Only explicit store:true requests opt into short-lived cross-node follow-ups.
// Store one copy of the image, with a small response ID alias.
func (b *ResponsesImageTool) remember(c *gin.Context, id, value string) {
	if !b.store || common.RDB == nil || len(value) > maxEditBytes || (strings.HasPrefix(value, "ig_") && !strings.HasPrefix(id, "resp_")) {
		return
	}
	if key := imageCacheKey(c, id); key != "" {
		ctx, cancel := context.WithTimeout(c.Request.Context(), time.Second)
		defer cancel()
		_ = common.RDB.Set(ctx, key, value, 10*time.Minute).Err()
	}
}

// Split the reference pixels before text channel selection, metering and
// passthrough. Text-only models receive a marker, never the attachment.
func SplitImageEdit(c *gin.Context, model string) (bool, error) {
	c.Set(editInputKey, nil)
	group := textCatalog[common.GetContextKeyString(c, constant.ContextKeyUsingGroup)]
	if group.ImageGeneration == nil || len(group.Models[model]) == 0 || !strings.HasPrefix(model, "gpt-") {
		return false, nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return false, err
	}
	raw, err := storage.Bytes()
	if err != nil {
		return false, err
	}
	if !bytes.Contains(raw, []byte("image_generation")) || !gjson.ValidBytes(raw) {
		return false, nil
	}
	root := gjson.ParseBytes(raw)
	tools := root.Get("tools").Array()
	index := slices.IndexFunc(tools, func(t gjson.Result) bool { return t.Get("type").Str == dto.BuildInToolImageGeneration })
	if index < 0 {
		return false, nil
	}
	tool := tools[index]
	action := tool.Get("action").Str
	var edit editInput
	mask := tool.Get("input_image_mask")
	if mask.Exists() && mask.Type != gjson.Null {
		edit.mask = mask.Get("image_url").Str
		if edit.mask == "" || action == "generate" {
			return false, errors.New("edit mask requires image_url and edit input")
		}
		raw, err = sjson.DeleteBytes(raw, fmt.Sprintf("tools.%d.input_image_mask", index))
		if err != nil {
			return false, err
		}
	}
	if action == "generate" {
		return false, nil
	}
	const marker = `{"type":"input_text","text":"[Reference image attached to the image tool. Use it to edit the original as requested.]"}`
	const message = `{"role":"user","content":[` + marker + `]}`
	var history string
	attachments := 0
	histories := 0
	input := root.Get("input")
	if input.IsArray() {
		for i, msg := range input.Array() {
			path := fmt.Sprintf("input.%d", i)
			kind := msg.Get("type").Str
			if kind == "image_generation_call" || kind == "item_reference" && strings.HasPrefix(msg.Get("id").Str, "ig_") {
				histories++
				if histories > 16 {
					return false, errors.New("too many prior images")
				}
				edit.images = nil
				history = msg.Get("id").Str
				if result := msg.Get("result").Str; result != "" {
					history = "data:image/png;base64," + result
				}
				if !strings.HasPrefix(history, "ig_") && !strings.HasPrefix(history, "data:image/") {
					return false, errors.New("missing image reference")
				}
				raw, err = sjson.SetRawBytes(raw, path, []byte(message))
				if err != nil {
					return false, err
				}
				continue
			}
			if msg.Get("role").Str != "user" || !msg.Get("content").IsArray() {
				continue
			}
			for j, part := range msg.Get("content").Array() {
				if part.Get("type").Str != "input_image" {
					continue
				}
				attachments++
				src := part.Get("image_url").Str
				if src == "" || attachments > 4 {
					return false, errors.New("supply one to four input images using image_url")
				}
				edit.images = append(edit.images, src)
				raw, err = sjson.SetRawBytes(raw, fmt.Sprintf("%s.content.%d", path, j), []byte(marker))
				if err != nil {
					return false, err
				}
			}
		}
	}
	if len(edit.images) == 0 && history != "" {
		edit.images = []string{history}
	}
	if prev := root.Get("previous_response_id").Str; prev != "" {
		if !strings.HasPrefix(prev, "resp_") {
			return false, errors.New("invalid image response reference")
		}
		if len(edit.images) == 0 {
			edit.images = []string{prev}
		}
		raw, err = sjson.DeleteBytes(raw, "previous_response_id")
		if err != nil {
			return false, err
		}
	}
	if len(edit.images) == 0 {
		if action == "edit" || edit.mask != "" {
			return false, errors.New("image edit requires a reference image")
		}
		return false, nil
	}
	for i, src := range edit.images {
		if strings.HasPrefix(src, "ig_") || strings.HasPrefix(src, "resp_") {
			for range 2 {
				key := imageCacheKey(c, src)
				if key == "" || common.RDB == nil {
					break
				}
				src, err = common.RDB.Get(c.Request.Context(), key).Result()
				if err != nil || strings.HasPrefix(src, "data:") {
					break
				}
			}
			if !strings.HasPrefix(src, "data:") {
				return false, errors.New("image reference unavailable, resend the image")
			}
			edit.images[i] = src
		}
	}
	replacement, err := common.CreateBodyStorage(raw)
	if err != nil {
		return false, err
	}
	common.CleanupBodyStorage(c)
	c.Set(common.KeyBodyStorage, replacement)
	c.Set(common.KeyRequestBody, nil)
	c.Request.Body = io.NopCloser(replacement)
	c.Request.ContentLength = int64(len(raw))
	c.Set(editInputKey, &edit)
	return true, nil
}

func editImageBytes(ctx context.Context, src string, limit int) ([]byte, error) {
	invalid := errors.New("invalid or oversized edit image")
	if limit <= 0 {
		return nil, invalid
	}
	if strings.HasPrefix(src, "data:image/") {
		prefix, data, ok := strings.Cut(src, ",")
		if !ok || !strings.HasSuffix(prefix, ";base64") || len(data) > base64.StdEncoding.EncodedLen(limit) {
			return nil, invalid
		}
		raw, err := base64.StdEncoding.DecodeString(data)
		if err != nil || len(raw) > limit {
			return nil, invalid
		}
		return raw, nil
	}
	fetch := system_setting.GetFetchSetting()
	if fetch == nil || !fetch.EnableSSRFProtection || fetch.AllowPrivateIp || !strings.HasPrefix(src, "https://") || ValidateSSRFProtectedFetchURL(src) != nil {
		return nil, invalid
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil || req.URL.User != nil {
		return nil, invalid
	}
	client := *GetSSRFProtectedHTTPClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, invalid
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil || resp.StatusCode != http.StatusOK || len(data) > limit {
		return nil, invalid
	}
	return data, nil
}

func (e *editInput) multipart(ctx context.Context, fields gin.H) ([]byte, string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := w.WriteField(k, fmt.Sprint(v)); err != nil {
			return nil, "", err
		}
	}
	left := maxEditBytes
	var first image.Config
	sources := slices.Clone(e.images)
	if e.mask != "" {
		sources = append(sources, e.mask)
	}
	for i, src := range sources {
		data, err := editImageBytes(ctx, src, left)
		if err != nil {
			return nil, "", err
		}
		left -= len(data)
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || !slices.Contains([]string{"png", "jpeg", "webp"}, format) || cfg.Width > 4096 || cfg.Height > 4096 {
			return nil, "", errors.New("invalid reference image")
		}
		if i == 0 {
			first = cfg
		}
		field := "image"
		if i == len(e.images) {
			field = "mask"
			if format != "png" || cfg.Width != first.Width || cfg.Height != first.Height {
				return nil, "", errors.New("mask must be a PNG matching the first image size")
			}
		} else if len(e.images) > 1 {
			field = "image[]"
		}
		header := textproto.MIMEHeader{}
		header.Set("Content-Type", "image/"+format)
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="input%d.%s"`, field, i, format))
		part, err := w.CreatePart(header)
		if err != nil {
			return nil, "", err
		}
		if _, err = part.Write(data); err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), w.FormDataContentType(), nil
}
