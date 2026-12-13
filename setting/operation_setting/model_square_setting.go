package operation_setting

import (
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/config"
)

const (
	ModelSquareSortManual = "manual"
	ModelSquareSortUsage  = "usage"
	ModelSquareSortMixed  = "mixed"

	ModelSquareMetricRequests = "requests"
	ModelSquareMetricTokens   = "tokens"

	ModelSquareMetadataOption = "model_square_setting.model_metadata"
)

// ModelCatalogMetadata holds verified facts for one exact gateway model ID.
// A missing boolean is unknown, even when another capability is documented.
type ModelCatalogMetadata struct {
	PreferredEndpointType types.EndpointType `json:"preferred_endpoint_type,omitempty"`
	ContextLength         *int64             `json:"context_length,omitempty"`
	MaxInputTokens        *int64             `json:"max_input_tokens,omitempty"`
	MaxOutputTokens       *int64             `json:"max_output_tokens,omitempty"`
	ToolCalling           *bool              `json:"tool_calling,omitempty"`
	ImageInput            *bool              `json:"image_input,omitempty"`
	InputModalities       []string           `json:"input_modalities,omitempty"`
	OutputModalities      []string           `json:"output_modalities,omitempty"`
	Capabilities          []string           `json:"capabilities,omitempty"`
	// After this review, omitted tool and image flags carry an explicit unknown result.
	CapabilitiesCheckedAt *string `json:"capabilities_checked_at,omitempty"`
}

type ModelCatalogRecord struct {
	ModelCatalogMetadata
	// Kept with the administrator option; it is not part of the public response.
	SourceURL string `json:"source_url,omitempty"`
}

type ModelSquareSetting struct {
	SortMode      string                         `json:"sort_mode"`   // manual, usage or mixed
	SortMetric    string                         `json:"sort_metric"` // usage metric: requests or tokens
	SortDays      int                            `json:"sort_days"`   // usage period in days: 1, 7 or 30
	SortModels    []string                       `json:"sort_models"` // manual order, or the pinned models in mixed mode
	ModelMetadata map[string]*ModelCatalogRecord `json:"model_metadata"`
}

// An empty manual list keeps the model square in name order.
var modelSquareSetting = ModelSquareSetting{
	SortMode:      ModelSquareSortManual,
	SortMetric:    ModelSquareMetricTokens,
	SortDays:      7,
	SortModels:    []string{},
	ModelMetadata: map[string]*ModelCatalogRecord{},
}

func init() {
	config.GlobalConfig.Register("model_square_setting", &modelSquareSetting)
}

func GetModelSquareSetting() *ModelSquareSetting {
	return &modelSquareSetting
}

// ModelSquareMetadata returns a read-only snapshot. The configuration loader
// replaces the entire map under OptionMapRWMutex on every option update.
func ModelSquareMetadata() map[string]*ModelCatalogRecord {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return modelSquareSetting.ModelMetadata
}

// ValidateModelSquareOption rejects model square settings that cannot be used.
func ValidateModelSquareOption(key, value string) error {
	setting, ok := strings.CutPrefix(key, "model_square_setting.")
	if !ok {
		return nil
	}
	valid := false
	switch setting {
	case "sort_mode":
		valid = slices.Contains([]string{ModelSquareSortManual, ModelSquareSortUsage, ModelSquareSortMixed}, value)
	case "sort_metric":
		valid = value == ModelSquareMetricRequests || value == ModelSquareMetricTokens
	case "sort_days":
		valid = slices.Contains([]string{"1", "7", "30"}, value)
	case "sort_models":
		var names []string
		valid = common.UnmarshalJsonStr(value, &names) == nil
	case "model_metadata":
		return validateModelCatalogMetadata(value)
	}
	if !valid {
		return common.NewMessage("Invalid model square order setting")
	}
	return nil
}

func validateModelCatalogMetadata(value string) error {
	invalid := common.NewMessage("Invalid JSON format or values out of allowed range")
	var records map[string]*ModelCatalogRecord
	if common.UnmarshalJsonStr(value, &records) != nil || records == nil {
		return invalid
	}
	for name, record := range records {
		if name == "" || strings.TrimSpace(name) != name || record == nil {
			return invalid
		}
		if record.CapabilitiesCheckedAt != nil {
			if _, err := time.Parse(time.DateOnly, *record.CapabilitiesCheckedAt); err != nil {
				return invalid
			}
		}
		switch record.PreferredEndpointType {
		case "", types.EndpointTypeOpenAI, types.EndpointTypeOpenAIResponse, types.EndpointTypeAnthropic:
		default:
			return invalid
		}
		for _, limit := range []*int64{record.ContextLength, record.MaxInputTokens, record.MaxOutputTokens} {
			if limit != nil && (*limit <= 0 || *limit > 1<<53-1) {
				return invalid
			}
		}
		if ctx := record.ContextLength; ctx != nil && (*ctx < 2 ||
			(record.MaxInputTokens != nil && *record.MaxInputTokens > *ctx) ||
			(record.MaxOutputTokens != nil && *record.MaxOutputTokens > *ctx)) {
			return invalid
		}
		for _, modalities := range [][]string{record.InputModalities, record.OutputModalities} {
			for _, item := range modalities {
				switch item {
				case "text", "image", "audio", "video", "file":
				default:
					return invalid
				}
			}
		}
		for _, item := range record.Capabilities {
			switch item {
			case "function_calling", "streaming", "vision", "json_mode", "structured_output", "reasoning", "tools", "system_prompt", "web_search", "code_interpreter", "caching", "embeddings":
			default:
				return invalid
			}
		}
		if record.SourceURL != "" {
			source, err := url.Parse(record.SourceURL)
			if err != nil || source.Scheme != "https" || source.Hostname() == "" || source.User != nil {
				return invalid
			}
		}
	}
	return nil
}
