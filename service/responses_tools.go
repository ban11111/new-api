package service

import (
	"encoding/json"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/tidwall/gjson"
)

// NormalizeResponsesTools promotes inline client declarations for converters
// and providers which accept tools only at the top level. Call on a request
// copy so that retries on native Responses channels keep the original input.
func NormalizeResponsesTools(req *dto.OpenAIResponsesRequest) (bool, error) {
	input := gjson.ParseBytes(req.Input)
	if !input.IsArray() || !input.Get(`#(type=="additional_tools")`).Exists() {
		return false, nil
	}
	var tools []json.RawMessage
	if len(req.Tools) > 0 {
		if err := common.Unmarshal(req.Tools, &tools); err != nil {
			return false, err
		}
	}
	items := make([]json.RawMessage, 0)
	for _, item := range input.Array() {
		if item.Get("type").Str != "additional_tools" {
			items = append(items, json.RawMessage(item.Raw))
			continue
		}
		extra := item.Get("tools")
		if !validAdditionalTools(extra, true) {
			return false, errors.New("invalid additional_tools client declaration")
		}
		for _, tool := range extra.Array() {
			tools = append(tools, json.RawMessage(tool.Raw))
		}
	}
	body, err := common.Marshal(items)
	if err != nil {
		return false, err
	}
	declarations, err := common.Marshal(tools)
	if err != nil {
		return false, err
	}
	req.Input, req.Tools = body, declarations
	return true, nil
}
