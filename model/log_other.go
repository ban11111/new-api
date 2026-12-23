package model

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
)

const (
	logOtherAdminInfoKey    = "admin_info"
	logOtherRootInfoKey     = "root_info"
	logOtherAuditInfoKey    = "audit_info"
	logOtherContentPartsKey = "content_parts"
)

// legacySensitiveLogOtherKeys are historical top-level fields that must never
// be written via SetPublic and must be stripped from user-visible projections.
var legacySensitiveLogOtherKeys = []string{
	"channel_id",
	"channel_name",
	"channel_type",
	"reject_reason",
}

type logOtherVisibility int

const (
	logOtherVisibilityUser logOtherVisibility = iota
	logOtherVisibilityAdmin
	logOtherVisibilityRoot
)

// LogOther separates usage-log metadata by the audience allowed to see it.
// Its maps stay private so callers cannot accidentally place privileged fields
// in the user-visible top level.
type LogOther struct {
	public    map[string]any
	adminInfo map[string]any
	rootInfo  map[string]any
	auditInfo map[string]any
}

func NewLogOther() *LogOther {
	return &LogOther{}
}

func isReservedLogOtherKey(key string) bool {
	switch key {
	case logOtherAdminInfoKey, logOtherRootInfoKey, logOtherAuditInfoKey:
		return true
	default:
		return slices.Contains(legacySensitiveLogOtherKeys, key)
	}
}

// SetPublic records metadata that log owners may receive from self/token log APIs.
// It rejects role-scoped and legacy-sensitive keys so new writers cannot recreate
// the historical channel/reject-reason leak.
func (o *LogOther) SetPublic(key string, value any) bool {
	if o == nil || key == "" || isReservedLogOtherKey(key) {
		return false
	}
	if o.public == nil {
		o.public = make(map[string]any)
	}
	o.public[key] = value
	return true
}

func (o *LogOther) MergePublic(values map[string]any) {
	for key, value := range values {
		o.SetPublic(key, value)
	}
}

// setContent stores structured content under content_parts, which the web
// console renders in the viewer's language, and returns the English text kept
// in the content column for exports and API callers.
func (o *LogOther) setContent(parts []*common.Message) string {
	if len(parts) == 0 {
		return ""
	}
	o.SetPublic(logOtherContentPartsKey, parts)
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		texts = append(texts, part.Error())
	}
	return strings.Join(texts, ", ")
}

func (o *LogOther) SetAdmin(key string, value any) bool {
	if o == nil || key == "" {
		return false
	}
	if o.adminInfo == nil {
		o.adminInfo = make(map[string]any)
	}
	o.adminInfo[key] = value
	return true
}

func (o *LogOther) MergeAdmin(values map[string]any) {
	for key, value := range values {
		o.SetAdmin(key, value)
	}
}

func (o *LogOther) SetRoot(key string, value any) bool {
	if o == nil || key == "" {
		return false
	}
	if o.rootInfo == nil {
		o.rootInfo = make(map[string]any)
	}
	o.rootInfo[key] = value
	return true
}

func (o *LogOther) MergeRoot(values map[string]any) {
	for key, value := range values {
		o.SetRoot(key, value)
	}
}

func (o *LogOther) SetAudit(key string, value any) bool {
	if o == nil || key == "" {
		return false
	}
	if o.auditInfo == nil {
		o.auditInfo = make(map[string]any)
	}
	o.auditInfo[key] = value
	return true
}

func (o *LogOther) MergeAudit(values map[string]any) {
	for key, value := range values {
		o.SetAudit(key, value)
	}
}

func copyLogOtherMap(values map[string]any) map[string]any {
	if len(values) == 0 {
		return nil
	}
	copyValues := make(map[string]any, len(values))
	maps.Copy(copyValues, values)
	return copyValues
}

func (o *LogOther) toMap() map[string]any {
	result := make(map[string]any)
	if o == nil {
		return result
	}

	maps.Copy(result, o.public)
	if adminInfo := copyLogOtherMap(o.adminInfo); len(adminInfo) > 0 {
		result[logOtherAdminInfoKey] = adminInfo
	}
	if auditInfo := copyLogOtherMap(o.auditInfo); len(auditInfo) > 0 {
		result[logOtherAuditInfoKey] = auditInfo
	}
	if rootInfo := copyLogOtherMap(o.rootInfo); len(rootInfo) > 0 {
		result[logOtherRootInfoKey] = rootInfo
	}
	return result
}

func (o *LogOther) jsonString() string {
	if o == nil {
		return ""
	}
	data, err := common.Marshal(o.toMap())
	if err != nil {
		common.SysError(common.LogText("failed to marshal log other: %s", err.Error()))
		return ""
	}
	return string(data)
}

// JSONString returns the complete stored representation, including all
// privileged scopes. API projections must use the role-specific formatter.
func (o *LogOther) JSONString() string {
	return o.jsonString()
}

// Snapshot returns a detached top-level view for tests and read-only
// inspection. Mutating it cannot add or replace fields in LogOther.
func (o *LogOther) Snapshot() map[string]any {
	if o == nil {
		return nil
	}
	return o.toMap()
}

func (o *LogOther) MarshalJSON() ([]byte, error) {
	return common.Marshal(o.toMap())
}

func normalizeLegacyRejectReason(values map[string]json.RawMessage) bool {
	rejectReason, ok := values["reject_reason"]
	if !ok {
		return false
	}

	adminInfo := make(map[string]json.RawMessage)
	if rawAdminInfo, exists := values[logOtherAdminInfoKey]; exists {
		_ = common.Unmarshal(rawAdminInfo, &adminInfo)
	}
	if adminInfo == nil {
		adminInfo = make(map[string]json.RawMessage)
	}
	if _, exists := adminInfo["reject_reason"]; !exists {
		adminInfo["reject_reason"] = rejectReason
	}
	encodedAdminInfo, err := common.Marshal(adminInfo)
	if err != nil {
		return false
	}
	values[logOtherAdminInfoKey] = encodedAdminInfo
	delete(values, "reject_reason")
	return true
}

// formatLogOtherJSON applies the role projection while keeping untouched JSON
// values as RawMessage. This preserves integers larger than JavaScript's safe
// range instead of round-tripping them through float64.
func formatLogOtherJSON(value string, visibility logOtherVisibility, log *Log) string {
	if value == "" {
		return ""
	}

	var values map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(value, &values); err != nil {
		if visibility == logOtherVisibilityRoot {
			return value
		}
		return "{}"
	}

	changed := false
	if visibility == logOtherVisibilityUser {
		var receipt map[string]any
		if log.Type == LogTypeConsume {
			receipt = personalReceipt(values, log.Quota)
		}
		// Project known customer fields. Newly added relay diagnostics must never
		// reach the self, token or export APIs by default.
		for key := range values {
			switch key {
			case "tool_surcharges":
				var tools []struct {
					Name  string  `json:"name"`
					Count int     `json:"count"`
					Price float64 `json:"price"`
				}
				if common.Unmarshal(values[key], &tools) == nil {
					if raw, err := common.Marshal(tools); err == nil {
						values[key] = raw
						changed = true
						continue
					}
				}
			case "op":
				var operation struct {
					Action string `json:"action"`
				}
				if common.Unmarshal(values[key], &operation) == nil {
					switch operation.Action {
					case "user.quota_add", "user.quota_subtract", "user.quota_override":
						continue
					}
				}
			case "public_id", "request_path", "original_request_id", "task_id", "task_sync", "is_task", "result_discarded",
				"login_method", "user_agent", "payment_method", "callback_payment_method",
				"status_code", "frt", "ws", "reasoning_effort", "reasoning_tokens", "visible_output_tokens", "input_tokens_total",
				"model_price", "model_ratio", "group_ratio", "user_group_ratio", "completion_ratio", "custom_line_price",
				"billing_mode", "billing_source", "billing_preference", "billing_tokens", "billing_unit", "fixed_price",
				"actual_quota", "original_quota", "adjusted_quota", "reconciled_quota", "pre_consumed_quota",
				"wallet_quota_deducted", "fractional_debit", "fractional_quota",
				"subscription_id", "subscription_plan_id", "subscription_plan_title", "subscription_pre_consumed",
				"subscription_post_delta", "subscription_total", "subscription_used", "subscription_remain", "subscription_consumed",
				"cache_tokens", "cache_write_tokens", "cache_ratio", "cache_creation_tokens", "cache_creation_ratio",
				"cache_creation_ratio_5m", "cache_creation_ratio_1h", "cache_creation_ratio_12h",
				"cache_creation_tokens_5m", "cache_creation_tokens_1h", "cache_creation_tokens_12h",
				"image", "image_count", "image_cache_tokens", "image_output", "image_ratio",
				"text_input", "text_output", "audio", "audio_input", "audio_output", "audio_ratio", "audio_completion_ratio",
				"audio_input_price", "audio_input_seperate_price", "audio_input_token_count",
				"usage_semantic", "claude":
				// Scalar fields cannot carry arbitrary nested relay metadata.
				if raw := values[key]; len(raw) > 0 && raw[0] != '{' && raw[0] != '[' {
					continue
				}
			}
			delete(values, key)
			changed = true
		}
		for k, v := range receipt {
			if raw, err := common.Marshal(v); err == nil {
				values[k] = raw
				changed = true
			}
		}

	} else {
		changed = normalizeLegacyRejectReason(values)
		if visibility == logOtherVisibilityAdmin {
			if _, exists := values[logOtherRootInfoKey]; exists {
				delete(values, logOtherRootInfoKey)
				changed = true
			}
		}
	}

	if !changed {
		return value
	}
	formatted, err := common.Marshal(values)
	if err != nil {
		if visibility == logOtherVisibilityRoot {
			return value
		}
		return "{}"
	}
	return string(formatted)
}

// Only project settled customer charges. Never copy an admin object or
// expression wholesale, even if the log was written by an older release.
func personalReceipt(values map[string]json.RawMessage, total int) map[string]any {
	out := make(map[string]any)
	var encoded, matched string
	if common.Unmarshal(values["expr_b64"], &encoded) == nil && len(encoded) <= 65536 {
		if raw, err := base64.StdEncoding.DecodeString(encoded); err == nil {
			_ = common.Unmarshal(values["matched_tier"], &matched)
			tiers, label := billingexpr.SaleTiers(string(raw), matched)
			if len(tiers) > 0 {
				out["sale_tiers"] = tiers
			}
			if label != "" {
				out["matched_tier"] = label
			}
		}
	}
	var tokens map[string]float64
	if common.Unmarshal(values["billing_tokens"], &tokens) == nil {
		counts := map[string]float64{}
		for _, key := range []string{"p", "c", "cr", "cc", "cc1h", "cc12h", "img", "img_cr", "img_o", "ai", "ao"} {
			if tokens[key] > 0 {
				counts[key] = tokens[key]
			}
		}
		if len(counts) > 0 {
			out["billing_tokens"] = counts
		}
	}
	var rules []billingexpr.RequestRuleTrace
	if common.Unmarshal(values["request_rules"], &rules) == nil {
		factor := 1.0
		for _, rule := range rules {
			if rule.Matched && rule.Multiplier >= 0 {
				factor *= rule.Multiplier
			}
		}
		if factor != 1 {
			out["request_multiplier"] = factor
		}
	}
	var admin struct {
		Image *struct {
			Quota     *int   `json:"quota"`
			Failure   string `json:"failure"`
			Shortfall int    `json:"invoice_shortfall"`
			Edit      bool   `json:"edit"`
		} `json:"image_generation"`
	}
	if common.Unmarshal(values["admin_info"], &admin) == nil {
		if img := admin.Image; img != nil && img.Quota != nil && *img.Quota >= 0 && *img.Quota <= total && img.Failure == "" && img.Shortfall == 0 {
			out["image_quota"] = *img.Quota
			out["image_edit"] = img.Edit
		}
	}
	return out
}
