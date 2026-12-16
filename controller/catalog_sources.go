package controller

import (
	"bytes"
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"golang.org/x/net/html"
)

// Only reviewed identities may cross namespaces. Never strip a provider,
// snapshot suffix or speed variant from an arbitrary channel model.
var catalogAliases = map[string]string{
	"openai/gpt-oss-120b":                           "gpt-oss-120b",
	"moonshotai/kimi-k2.8":                          "kimi-k2.8",
	"nvidia/nvidia-nemotron-3.5-transcribe-30b-a4b": "nvidia-nemotron-3.5-transcribe-30b-a4b",
	"motif-technologies/motif-3":                    "motif-3",
	"meta/muse-spark-open":                          "muse-spark-open",
	"amazon-fmr/ergo":                               "ergo",
	"deepseek-ai/deepseek-v4-pro-0813":              "deepseek-v4-pro-0813",
	"deepseek-ai/deepseek-v4.1-flash-1017":          "deepseek-v4.1-flash-1017",
	"deepseek-ai/deepseek-v4.1-flash-1214":          "deepseek-v4.1-flash-1214",
	"google/gemma-4-31b-it":                         "gemma-4-31b-it",
	"moonshotai/kimi-k3":                            "kimi-k3",
	"moonshotai/kimi-k3.1-pro":                      "kimi-k3.1-pro",
	"qwen/qwen3.8-27b":                              "qwen3.8-27b",
	"zai-org/glm-5.3":                               "glm-5.3",
	"zai-org/glm-5.3-flash":                         "glm-5.3-flash",
}

var modelCards = map[string]struct{ repo, vendor, icon, description, tags string }{
	"ergo":                                   {"Amazon-FMR/Ergo", "Amazon", "Aws.Color", "Amazon FMR 发布的 Ergo 开放权重语言模型，支持代码生成和对话。", "开源权重,编程"},
	"muse-spark-open":                        {"meta-models/Muse-Spark-Open-816B-A42B", "Meta", "Meta.Color", "Meta 的多模态混合专家模型，支持文本、图片、音频和视频输入。", "开源权重,多模态,1M"},
	"motif-3":                                {"Motif-Technologies/Motif-3", "Motif Technologies", "", "Motif Technologies 的多语言混合专家模型，支持英语、韩语和代码任务。", "开源权重,多语言,262K"},
	"nvidia-nemotron-3.5-transcribe-30b-a4b": {"nvidia/NVIDIA-Nemotron-3.5-Transcribe-30B-A4B", "NVIDIA", "Nvidia.Color", "NVIDIA Nemotron 3.5 系列的多语言语音转写模型。", "开源权重,语音识别"},
}

const (
	kimiTable    = "https://platform.kimi.com/docs/pricing/chat"
	glmCN        = "https://docs.bigmodel.cn/cn/guide/start/pricing"
	qwenCN       = "https://help.aliyun.com/zh/model-studio/qwen3-8-27b"
	ergoTable    = "https://docs.aws.amazon.com/bedrock/latest/userguide/model-card-amazon-ergo-1-0.html"
	kimiCN       = "https://platform.kimi.com/"
	kimiUS       = "https://platform.kimi.ai/"
	dsCN         = "https://api-docs.deepseek.com/zh-cn/quick_start/pricing/"
	dsUS         = "https://api-docs.deepseek.com/quick_start/pricing/"
	glmPrices    = "https://docs.z.ai/guides/overview/pricing"
	qwenPrices   = "https://www.alibabacloud.com/help/en/model-studio/model-pricing"
	grokPrices   = "https://docs.grok.com/developers/models/grok-4.7.md"
	gptPrices    = "https://developers.openai.com/api/docs/pricing.md"
	claudePrices = "https://platform.claude.com/docs/en/about-claude/pricing.md"
	geminiPrices = "https://aistudio.google.com/docs/pricing"
)

func pricePages(name string) []string {
	switch {
	case name == "kimi-k3" || name == "kimi-k3.1-pro":
		return []string{kimiTable, kimiCN, kimiUS}
	case name == "deepseek-v4.1-flash-1017" || name == "deepseek-v4.1-flash-1214" || name == "deepseek-v4-pro-0813":
		return []string{dsCN, dsUS}
	case name == "glm-5.3" || name == "glm-5.3-flash":
		return []string{glmCN, glmPrices}
	case name == "qwen3.8-27b":
		return []string{qwenCN, qwenPrices}
	case name == "ergo" || name == "amazon-fmr/ergo":
		return []string{ergoTable}
	case name == "grok-4.7":
		return []string{grokPrices}
	case strings.HasPrefix(name, "gpt-"):
		return []string{gptPrices}
	case strings.HasPrefix(name, "claude-"):
		return []string{claudePrices}
	case strings.HasPrefix(name, "gemini-"):
		return []string{geminiPrices}
	}
	return nil
}

// Never send local model names or credentials upstream. Fetch each fixed
// document once, then assemble results in name order for reproducible previews.
func fetchCatalog(ctx context.Context) ([]string, model.CatalogFeed, error) {
	configured, err := model.GetConfiguredModelChannels()
	if err != nil {
		return nil, model.CatalogFeed{}, err
	}
	names := slices.Sorted(maps.Keys(configured))
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var feed model.CatalogFeed
	var wg sync.WaitGroup
	wg.Go(func() {
		_, metadata, vendors, err := fetchMetadataCatalog(ctx, "zh")
		if err != nil {
			feed.Failed = append(feed.Failed, "BaseLLM")
			metadata = map[string]model.MetadataValues{}
			vendors = map[string]model.Vendor{}
		}
		feed.Metadata, feed.Vendors = metadata, vendors
	})
	pages, failed := readCatalogPages(ctx, names, true)
	wg.Wait()
	if ctx.Err() != nil {
		return nil, feed, ctx.Err()
	}
	feed.Failed = append(feed.Failed, failed...)
	for _, name := range names {
		id := catalogName(name)
		if _, exists := feed.Metadata[name]; !exists {
			if up, ok := feed.Metadata[id]; ok {
				// Do not copy a moving alias description onto a pinned release.
				switch id {
				case "deepseek-v4.1-flash-1017":
					up.Description = "DeepSeek V4.1 Flash 的 1017 快照，支持视觉输入和工具调用。"
				case "deepseek-v4.1-flash-1214":
					up.Description = "DeepSeek V4.1 Flash 的 1214 快照，支持视觉输入、工具调用与长上下文推理。"
				}
				feed.Metadata[name] = up
			} else if card, ok := modelCards[id]; ok {
				var record struct {
					ID       string `json:"id"`
					Pipeline string `json:"pipeline_tag"`
				}
				if common.UnmarshalJsonStr(pages[hub+card.repo], &record) == nil && record.ID == card.repo && record.Pipeline != "" {
					feed.Metadata[name] = model.MetadataValues{Vendor: card.vendor, Icon: card.icon, Description: card.description, Tags: card.tags}
					if _, ok := feed.Vendors[card.vendor]; !ok {
						feed.Vendors[card.vendor] = model.Vendor{Name: card.vendor, Icon: card.icon}
					}
				}
			}
		}
		for _, url := range pricePages(id) {
			for _, r := range officialRates(url, id, pages[url]) {
				r.Model = name
				feed.References = append(feed.References, r)
			}
		}
	}
	return names, feed, nil
}

func catalogName(name string) string {
	if id, ok := catalogAliases[name]; ok {
		return id
	}
	return name
}

func pricePageText(raw []byte) string {
	// Google publishes the pricing Markdown inside an escaped fallback.
	if _, fallback, ok := bytes.Cut(raw, []byte("<noscript><pre>")); ok && bytes.Contains(fallback, []byte("aistudio.google.com/llms.txt")) {
		body, _, _ := bytes.Cut(fallback, []byte("</pre>"))
		return strings.Join(strings.Fields(html.UnescapeString(string(body))), " ")
	}
	z := html.NewTokenizer(bytes.NewReader(raw))
	var b strings.Builder
	skip := false
	for {
		token := z.Next()
		switch token {
		case html.ErrorToken:
			return strings.Join(strings.Fields(b.String()), " ")
		case html.StartTagToken, html.EndTagToken:
			tag, _ := z.TagName()
			switch string(tag) {
			case "script", "style":
				skip = token == html.StartTagToken
			case "h3":
				b.WriteString(" | ")
			}
		case html.TextToken:
			if !skip {
				b.Write(z.Text())
				b.WriteByte(' ')
			}
		}
	}
}

const hub = "https://huggingface.co/api/models/"

// The billing path only needs public pricing pages, never metadata or credentials.
func readCatalogPages(ctx context.Context, names []string, metadata bool) (map[string]string, []string) {
	pages := map[string]string{}
	for _, name := range names {
		if card, ok := modelCards[catalogName(name)]; metadata && ok {
			pages[hub+card.repo] = ""
		}
		for _, url := range pricePages(catalogName(name)) {
			pages[url] = ""
			if !metadata {
				break
			} // Other markets are for reference only.
		}
	}
	var wg sync.WaitGroup
	urls := slices.Sorted(maps.Keys(pages))
	var mu sync.Mutex
	for _, url := range urls {
		wg.Go(func() {
			raw, err := readPricePreset(ctx, url, 4<<20)
			if err != nil {
				return
			}
			text := string(raw)
			if url != kimiTable && !strings.HasPrefix(url, hub) && !strings.HasSuffix(url, ".md") {
				text = pricePageText(raw)
			}
			mu.Lock()
			pages[url] = text
			mu.Unlock()
		})
	}
	wg.Wait()
	var failed []string
	for _, url := range urls {
		if pages[url] == "" {
			failed = append(failed, url)
		}
	}
	return pages, failed
}
