package controller

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
)

const amount = `([0-9]+(?:\.[0-9]+)?)`

var (
	glmDomestic           = regexp.MustCompile(` (GLM-5\.3(?:-Flash)?) 1M ` + amount + ` ` + amount + ` 限时免费 ` + amount + ` `)
	qwenDomestic          = regexp.MustCompile(`华北 2（北京） 计费项 价格（元） 单位 输入 ` + amount + ` 每百万 tokens 输出 ` + amount + ` 每百万 tokens 输入（缓存命中） ` + amount + ` 每百万 tokens `)
	ergoGlobal            = regexp.MustCompile(`on-demand prices per 1 million tokens. Inference option Input Output Cache read Cache write \(TTL 30 mins\) Global CRIS \(Standard tier\) ` + usdPair + ` ` + usdPair + ` `)
	kimiCacheRates        = regexp.MustCompile("children:`(kimi-k3(?:\\.1-pro)?)`[}][)]," + strings.Repeat("`¥"+amount+" / MTok`,", 4) + "`¥" + amount + " / MTok`[]]")
	geminiPromotion       = regexp.MustCompile(`Paid Tier, per 1M tokens in USD Input price Free of charge ` + promoPair + ` Output price \(including thinking tokens\) Free of charge ` + promoPair + ` Context caching price Free of charge ` + promoPair)
	kimiDomestic          = regexp.MustCompile(`输入 ¥` + amount + ` / MTok 输出 ¥` + amount + ` / MTok 缓存写入 ¥` + amount + ` / MTok 缓存命中 ¥` + amount + ` / MTok`)
	kimiInternational     = regexp.MustCompile(`Input \$` + amount + ` / MTok Output \$` + amount + ` / MTok Cache Write \$` + amount + ` / MTok Cache Hit \$` + amount + ` / MTok`)
	deepseekVersion       = regexp.MustCompile(`(?:MODEL VERSION|模型版本) (DeepSeek-[\w.-]+) (DeepSeek-[\w.-]+) (?:THINKING MODE|思考模式)`)
	deepseekDomestic      = regexp.MustCompile(`百万tokens输入 （缓存命中） 空闲时段 ` + cnyPair + ` 高峰时段 ` + cnyPair + ` 百万tokens输入 （缓存未命中） 空闲时段 ` + cnyPair + ` 高峰时段 ` + cnyPair + ` 百万tokens输出 空闲时段 ` + cnyPair + ` 高峰时段 ` + cnyPair)
	deepseekInternational = regexp.MustCompile(`1M INPUT TOKENS \(CACHE HIT\) OFF-PEAK ` + usdPair + ` PEAK ` + usdPair + ` 1M INPUT TOKENS \(CACHE MISS\) OFF-PEAK ` + usdPair + ` PEAK ` + usdPair + ` 1M OUTPUT TOKENS OFF-PEAK ` + usdPair + ` PEAK ` + usdPair)
	glmRow                = regexp.MustCompile(` (GLM-5\.3(?:-Flash)?) \$` + amount + ` \$` + amount + ` Limited-time Free \$` + amount + `\b`)
	qwenRow               = regexp.MustCompile(` qwen3\.8-27b Context cache enjoys discounts International Non-thinking and thinking modes 0<Token≤1M ` + usdPair + ` `)
	grokTable             = regexp.MustCompile(`< 200k prompt tokens \(per 1M tokens\) \| ≥ 200k prompt tokens \(per 1M tokens\) \| \| --- \| --- \| --- \| \| Input \| ` + usdColumns + ` \| \| Cached input \| ` + usdColumns + ` \| \| Output \| ` + usdColumns + ` \|`)
	claudeModel           = regexp.MustCompile(`^Claude (Opus|Sonnet|Haiku|Fable|Mythos) ([0-9]+(?:\.[0-9]+)?)$`)
	claudeCell            = regexp.MustCompile(`^\$` + amount + ` / MTok(?:<sup>[0-9]+</sup>)?$`)
	geminiTable           = regexp.MustCompile(`Paid Tier, per 1M tokens in USD Input price (?:Not available|Free of charge) \$` + amount + ` Output price \(including thinking tokens\) (?:Not available|Free of charge) \$` + amount + ` Context caching price (?:Not available|Free of charge) \$` + amount + ` Implicit caching only`)
)

const (
	promoPair  = `\$` + amount + ` through December 31, 2026\. \$` + amount + ` starting January 1, 2027\.`
	cnyPair    = amount + `元 ` + amount + `元`
	usdPair    = `\$` + amount + ` \$` + amount
	usdColumns = `\$` + amount + ` \| \$` + amount
)

// Parse only known units and table layouts. Missing columns are never
// synthesized from the selling price or a different publisher's rates.
func officialRates(url, id, text string) []model.OfficialRate {
	if text == "" || !slices.Contains(pricePages(id), url) {
		return nil
	}
	currency := "USD"
	if url == kimiCN || url == dsCN || url == kimiTable || url == glmCN || url == qwenCN {
		currency = "CNY"
	}
	var rows []model.OfficialRate
	add := func(tier, keys string, values ...string) {
		rates := map[string]float64{}
		for i, k := range strings.Fields(keys) {
			v, err := strconv.ParseFloat(values[i], 64)
			if err != nil || !(v > 0 && v <= 1000000) {
				return
			}
			rates[k] = v
		}
		rows = append(rows, model.OfficialRate{URL: url, Currency: currency, Tier: tier, Rates: rates})
	}
	switch url {
	case kimiTable:
		// The first-party page embeds the entire price table in its component payload.
		// Parse the literal rows only, including both cache lifetimes.
		_, table, ok := strings.Cut(text, "title:`输入`")
		if !ok {
			return nil
		}
		for _, col := range []string{"title:`输出`", "children:`缓存命中`", "children:`缓存写入（5min）`", "children:`缓存写入（1h）`", "rows:[["} {
			_, table, ok = strings.Cut(table, col)
			if !ok {
				return nil
			}
		}
		table, _, _ = strings.Cut(table, "]]})")
		for _, m := range kimiCacheRates.FindAllStringSubmatch(table+"]", -1) {
			if m[1] == id {
				add("", "p c cr cc cc1h", m[2:]...)
			}
		}
	case glmCN:
		_, table, ok := strings.Cut(text, "模型名称 上下文 输入单价（元/百万 Tokens） 输出单价（元/百万 Tokens） 缓存存储（元/百万 Tokens/小时） 缓存命中（元/百万 Tokens） 输入模态")
		if !ok {
			return nil
		}
		table, _, _ = strings.Cut(table, "模型推理 ")
		for _, m := range glmDomestic.FindAllStringSubmatch(table, -1) {
			if strings.EqualFold(m[1], id) {
				add("", "p c cr", m[2:]...)
			}
		}
	case qwenCN:
		if m := qwenDomestic.FindStringSubmatch(text); m != nil && strings.HasPrefix(text, "qwen3.8-27b 模型信息") {
			add("", "p c cr", m[1:]...)
		}
	case ergoTable:
		if m := ergoGlobal.FindStringSubmatch(text); m != nil && strings.Contains(text, "Amazon Ergo-1.0") {
			add("", "p c cr cc", m[1:]...)
		}
	case kimiCN, kimiUS:
		label := map[string]string{"kimi-k3": "K3", "kimi-k3.1-pro": "K3.1 Pro"}[id]
		_, rest, ok := strings.Cut(text, "| "+label+" |")
		if !ok {
			return nil
		}
		card, _, _ := strings.Cut(rest, " | ")
		pattern := kimiDomestic
		if url == kimiUS {
			pattern = kimiInternational
		}
		if m := pattern.FindStringSubmatch(card); m != nil {
			add("", "p c cc cr", m[1:]...)
		}
	case dsCN, dsUS:
		version := deepseekVersion.FindStringSubmatch(text)
		if version == nil {
			return nil
		}
		pattern := deepseekDomestic
		if url == dsUS {
			pattern = deepseekInternational
		}
		m := pattern.FindStringSubmatch(text)
		if m == nil {
			return nil
		}
		for i := 1; i <= 2; i++ {
			if strings.EqualFold(version[i], id) {
				add("off_peak", "p c cr", m[i+4], m[i+8], m[i])
				add("peak", "p c cr", m[i+6], m[i+10], m[i+2])
			}
		}
		if len(rows) != 2 {
			return nil
		}
	case glmPrices:
		_, table, ok := strings.Cut(text, "Prices per 1M tokens. Model Input Cached Input Cached Input Storage Output ")
		if !ok {
			return nil
		}
		for _, row := range glmRow.FindAllStringSubmatch(" "+table, -1) {
			if strings.EqualFold(row[1], id) {
				add("", "p cr c", row[2:]...)
				break
			}
		}
	case qwenPrices:
		if m := qwenRow.FindStringSubmatch(text); m != nil && strings.Contains(text, "Input unit price (per million tokens) Output unit price (per million tokens)") {
			add("international", "p c", m[1:]...)
		}
	case grokPrices:
		if !strings.Contains(text, "**Model name:** `"+id+"`") {
			return nil
		}
		if m := grokTable.FindStringSubmatch(strings.Join(strings.Fields(text), " ")); m != nil {
			add("<200K", "p cr c", m[1], m[3], m[5])
			add("≥200K", "p cr c", m[2], m[4], m[6])
		}
		if len(rows) != 2 {
			return nil
		}
	case geminiPrices:
		_, rest, ok := strings.Cut(text, "{#"+id+"}")
		if !ok {
			return nil
		}
		section, _, _ := strings.Cut(rest, "## ")
		table, _, _ := strings.Cut(section, "</table>")
		clean := strings.NewReplacer("<tr>", "", "</tr>", "", "<th>", "", "</th>", "", "<td>", "", "</td>", "", "</thead>", "", "<tbody>", "").Replace(table)
		clean = strings.Join(strings.Fields(clean), " ")
		if !strings.Contains(clean, "Standard <table>") {
			return nil
		}
		if m := geminiPromotion.FindStringSubmatch(clean); m != nil && id == "gemini-3.8-flash" {
			i := 1
			if time.Now().UTC().Year() >= 2027 {
				i = 2
			}
			add("", "p c cr", m[i], m[i+2], m[i+4])
		} else if m := geminiTable.FindStringSubmatch(clean); m != nil {
			add("", "p c cr", m[1:]...)
		}
	case claudePrices:
		if id == "claude-haiku-4-5-20251001" {
			id = "claude-haiku-4-5"
		}
		if id == "claude-opus-4-5-20251101" {
			id = "claude-opus-4-5"
		}
		_, rest, ok := strings.Cut(text, "| Model | Base input tokens | 5m cache writes | 1h cache writes | Cache hits and refreshes | Output tokens |")
		if !ok {
			return nil
		}
		table, _, _ := strings.Cut(rest, "\n\n")
		for line := range strings.SplitSeq(table, "\n") {
			cells := strings.Split(strings.Trim(line, " |"), " | ")
			if len(cells) != 6 {
				continue
			}
			tier := ""
			switch cells[0] {
			case "Claude Haiku 5.5 (for prompts up to 100,000 tokens)":
				cells[0], tier = "Claude Haiku 5.5", "≤100K"
			case "Claude Haiku 5.5 (for prompts over 100,000 tokens)":
				cells[0], tier = "Claude Haiku 5.5", ">100K"
			}
			if !claudeModel.MatchString(cells[0]) || strings.NewReplacer(" ", "-", ".", "-").Replace(strings.ToLower(cells[0])) != id {
				continue
			}
			var values []string
			for _, cell := range cells[1:] {
				match := claudeCell.FindStringSubmatch(cell)
				if match == nil {
					return nil
				}
				values = append(values, match[1])
			}
			add(tier, "p cc cc1h cr c", values...)
		}
		if id == "claude-haiku-5-5" && (len(rows) != 2 || rows[0].Tier != "≤100K" || rows[1].Tier != ">100K") {
			return nil
		}
	case gptPrices:
		_, standard, ok := strings.Cut(text, "### Standard pricing data")
		if !ok {
			return nil
		}
		standard, _, _ = strings.Cut(standard, "\n### ")
		if id == "gpt-image-2" {
			_, images, ok := strings.Cut(strings.Join(strings.Fields(text), " "), "Images Speed Standard ### Grouped Pricing Table data | Model | Modality | Input | Output | Cached input |")
			if !ok {
				return nil
			}
			images, _, _ = strings.Cut(images, "### ")
			m := imageRateRow.FindStringSubmatch(images)
			if m == nil {
				return nil
			}
			add("responses", "img img_o img_cr p cr", m[1:]...)
			add("images", "img img_o p", m[1], m[2], m[4])
			if len(rows) != 2 {
				return nil
			}
			break
		}
		var columns string
		for line := range strings.SplitSeq(standard, "\n") {
			if strings.HasPrefix(line, "| Model |") {
				columns = line
				continue
			}
			if !strings.HasPrefix(line, "| "+id+" | ") || !strings.HasSuffix(line, " |") {
				continue
			}
			cells := strings.Split(strings.Trim(line, " |"), " | ")[1:]
			for i, v := range cells {
				if !strings.HasPrefix(v, "$") {
					return nil
				}
				cells[i] = v[1:]
			}
			if len(cells) == 10 && strings.Contains(text, "Use **Short** for up to 272,000 input tokens.") && columns == "| Model | Short context input | Short context output | Short context cached input | Short context 30m write | Short context 12h write | Long context input | Long context output | Long context cached input | Long context 30m write | Long context 12h write |" {
				add("short", "p c cr cc cc12h", cells[:5]...)
				add("long", "p c cr cc cc12h", cells[5:]...)
				if len(rows) != 2 {
					return nil
				}
			} else if len(cells) == 3 && columns == "| Model | Input | Output | Cached input |" {
				add("", "p c cr", cells...)
			}
		}
	}
	return rows
}

var imageRateRow = regexp.MustCompile(`\| gpt-image-2 \| Image \| ` + usdColumns + ` \| \$` + amount + ` \| \| gpt-image-2 \| Text \| \$` + amount + ` \| - \| \$` + amount + ` \|`)
