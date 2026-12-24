package controller

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Group by evidence as well as cause. Never apply one model's rate to another.
type catalogNotice struct {
	reason, external string
	rate             float64
}

// Different IDs can legitimately share a display name.
func quoteByGroupID(quotes []publicQuote, external string) *publicQuote {
	if external == "" {
		return nil
	}
	var match *publicQuote
	for i := range quotes {
		if quotes[i].GroupID != external {
			continue
		}
		if match != nil {
			return nil
		}
		match = &quotes[i]
	}
	if match == nil || match.Group == "" {
		return nil
	}
	return match
}

func catalogAlerts(ch *model.Channel, rule procurementRule, ids []string, prices publicBook, delta *upstreamChanges) []string {
	if len(delta.Risk) == 0 && len(delta.PendingQuotes) == 0 {
		return nil
	}
	var mapping map[string]string
	_ = common.UnmarshalJsonStr(ch.GetModelMapping(), &mapping)
	grouped := make(map[catalogNotice][]string)
	pending := make(map[string]string)
	var recovered []string
	listed := make(map[string]bool, len(ids))
	for _, id := range ids {
		listed[id] = true
	}
	inCatalog := make(map[string]bool)
	ready := true
	for _, name := range ch.GetModels() {
		if !upstreamID.MatchString(name) {
			continue
		}
		id := mapping[name]
		if id == "" {
			id = name
		}
		inCatalog[name] = listed[id]
		if delta.Risk[id] != "removed" && rule.invoiceCovers(name, id, prices[id]) {
			continue
		}
		external, waiting := delta.PendingQuotes[id]
		if waiting {
			pending[id] = external
			q := rule.quoteCheck(id).quote(prices[id])
			if q == nil || q.Multiplier <= 0 || !listed[id] || (external != "" && quoteByGroupID(prices[id], external) != q) {
				ready = false
			}
			recovered = append(recovered, name)
		}
		n := catalogNotice{reason: delta.Risk[id]}
		switch n.reason {
		case "removed":
		case "price":
			if q := rule.quoteCheck(id).quote(prices[id]); q != nil {
				n.rate = q.Multiplier
			}
		case "unavailable":
			n.external = external
		default:
			continue
		}
		grouped[n] = append(grouped[n], name)
	}
	delta.PendingQuotes = pending
	if ready && len(recovered) > 0 {
		grouped[catalogNotice{reason: "recovered"}] = recovered
		delta.PendingQuotes = nil
	}
	if len(grouped) == 0 {
		return nil
	}
	site, err := url.Parse(ch.GetBaseURL())
	source := fmt.Sprintf("#%d", ch.Id)
	if err == nil && site.Hostname() != "" {
		source += " " + site.Hostname()
	}
	var messages []string
	for n, names := range grouped {
		messages = append(messages, n.message(source, rule.Group, names, inCatalog))
	}
	slices.Sort(messages)
	return messages
}

func (n catalogNotice) message(source, group string, names []string, inCatalog map[string]bool) string {
	slices.Sort(names)
	names = slices.Compact(names)
	title, detail, action := "采购分组报价无法核实", fmt.Sprintf("配置分组 %q", group), "核对密钥绑定的分组和报价"
	icon := "🟠"
	switch n.reason {
	case "price":
		title, action = "采购分组报价变化", "核对采购价"
	case "removed":
		title, detail, action = "上游目录已移除模型", "", "核对渠道可用模型"
	case "recovered":
		icon, title, action = "🟢", "采购分组报价已恢复", ""
	}
	if n.rate > 0 {
		detail += fmt.Sprintf("\n当前倍率 %g×", n.rate)
	}
	if n.reason == "unavailable" {
		if upstreamID.MatchString(n.external) {
			detail += fmt.Sprintf("\n分组 ID %s", n.external)
		}
		detail += "\n已复查 2 次"
		state := "目录已收录"
		for _, name := range names {
			if !inCatalog[name] {
				state = "目录待核实"
				break
			}
		}
		detail += "\n" + state
	}
	lines := []string{icon + " " + source + " · " + title}
	if detail != "" {
		lines = append(lines, detail)
	}
	// Bound Telegram payloads even for channels with hundreds of aliases.
	models := strings.Join(names[:min(6, len(names))], "、")
	if len(names) > 6 {
		models += " 等"
	}
	lines = append(lines, fmt.Sprintf("%d 个模型 · %s", len(names), models))
	if action != "" {
		lines = append(lines, action)
	}
	return strings.Join(lines, "\n")
}
