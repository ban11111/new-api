package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

// Only a redundant publisher namespace is interchangeable. Keep the full
// version (including dates), variant and case of the model itself.
func publicModelID(upstream string) string {
	if id, reviewed := catalogAliases[upstream]; reviewed {
		return id
	}
	vendor, name, ok := strings.Cut(upstream, "/")
	if !ok || strings.Contains(name, "/") {
		return upstream
	}
	switch strings.ToLower(vendor) {
	case "openai":
		family, _, _ := strings.Cut(name, "-")
		switch family {
		case "gpt", "o1", "o3", "o4":
			return name
		}
	case "anthropic":
		if strings.HasPrefix(name, "claude-") {
			return name
		}
	case "google":
		if strings.HasPrefix(name, "gemini-") {
			return name
		}
	case "deepseek", "deepseek-ai":
		if strings.HasPrefix(name, "deepseek-") {
			return name
		}
	}
	return upstream
}

// Publish the same IDs for discovery, token limits, billing and routing.
// Store a per-channel reverse mapping using the existing relay contract.
// A native ID wins over its prefixed spelling. Never change an explicit
// mapping, including a self-mapping used to keep a vendor-specific name.
func publishChannelModels(channel *model.Channel) error {
	switch channel.Type {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeCustom, constant.ChannelTypeOpenRouter,
		constant.ChannelTypeAIand, constant.ChannelTypeAnthropic,
		constant.ChannelTypeNewAPI, constant.ChannelTypeSub2API, constant.ChannelTypeAdvancedCustom:
	default:
		return nil
	}
	if !strings.Contains(channel.Models, "/") && channel.GetModelMapping() == "" {
		return nil
	}
	mapping := map[string]string{}
	if raw := strings.TrimSpace(channel.GetModelMapping()); raw != "" && raw != "null" {
		if err := common.UnmarshalJsonStr(raw, &mapping); err != nil {
			return common.NewMessage("Invalid model mapping format")
		}
	}
	names := normalizeModelNames(channel.GetModels())
	selected := make(map[string]bool, len(names))
	hidden := make(map[string]bool)
	candidates := make(map[string]int)
	for _, name := range names {
		selected[name] = true
		if target := mapping[name]; target != "" && target != name {
			hidden[target] = true
		}
		if id := publicModelID(name); id != name {
			candidates[id]++
		}
	}
	public := make([]string, 0, len(names))
	changed := false
	for _, name := range names {
		if _, explicit := mapping[name]; explicit {
			public = append(public, name)
			continue
		}
		if hidden[name] {
			continue
		}
		id := publicModelID(name)
		if id != name {
			if selected[id] {
				continue
			}
			// Never let upstream ordering decide between competing targets,
			// or turn an existing explicit redirect into a chain.
			if candidates[id] > 1 || hidden[id] || mapping[id] != "" {
				public = append(public, name)
				continue
			}
			mapping[id] = name
			changed = true
			if channel.TestModel != nil && *channel.TestModel == name {
				channel.TestModel = &id
			}
		}
		public = append(public, id)
	}
	if changed {
		raw, err := common.Marshal(mapping)
		if err != nil {
			return err
		}
		channel.ModelMapping = common.GetPointer(string(raw))
	}
	channel.Models = strings.Join(public, ",")
	return nil
}
