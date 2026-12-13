package ratio_setting

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/types"
)

var defaultGroupRatio = map[string]float64{
	"default": 1,
	"vip":     1,
	"svip":    1,
}

var groupRatioMap = types.NewRWMap[string, float64]()

var defaultGroupGroupRatio = map[string]map[string]float64{
	"vip": {
		"edit_this": 0.9,
	},
}

var groupGroupRatioMap = types.NewRWMap[string, map[string]float64]()

var defaultGroupSpecialUsableGroup = map[string]map[string]string{}

const GroupDisplayNamesOption = "group_ratio_setting.display_names"

type GroupRatioSetting struct {
	GroupRatio              *types.RWMap[string, float64]            `json:"group_ratio"`
	GroupGroupRatio         *types.RWMap[string, map[string]float64] `json:"group_group_ratio"`
	GroupSpecialUsableGroup *types.RWMap[string, map[string]string]  `json:"group_special_usable_group"`
	GroupColors             *types.RWMap[string, string]             `json:"group_colors"`
	DefaultModels           *types.RWMap[string, string]             `json:"default_models"`
	DisplayNames            *types.RWMap[string, string]             `json:"display_names"`
}

var groupRatioSetting GroupRatioSetting

func init() {
	groupSpecialUsableGroup := types.NewRWMap[string, map[string]string]()
	groupSpecialUsableGroup.AddAll(defaultGroupSpecialUsableGroup)

	groupRatioMap.AddAll(defaultGroupRatio)
	groupGroupRatioMap.AddAll(defaultGroupGroupRatio)

	groupRatioSetting = GroupRatioSetting{
		GroupSpecialUsableGroup: groupSpecialUsableGroup,
		GroupRatio:              groupRatioMap,
		GroupGroupRatio:         groupGroupRatioMap,
		GroupColors:             types.NewRWMap[string, string](),
		DefaultModels:           types.NewRWMap[string, string](),
		DisplayNames:            types.NewRWMap[string, string](),
	}

	config.GlobalConfig.Register("group_ratio_setting", &groupRatioSetting)
}

func ValidateGroupDisplayOption(key, value string, isRoutingGroup func(string) bool) error {
	if key != "group_ratio_setting.group_colors" && key != "group_ratio_setting.default_models" && key != GroupDisplayNamesOption {
		return nil
	}
	var entries map[string]string
	if err := common.UnmarshalJsonStr(value, &entries); err != nil || entries == nil {
		return common.NewMessage("Invalid JSON format or values out of allowed range")
	}
	seen := make(map[string]bool)
	for group, entry := range entries {
		if strings.TrimSpace(group) == "" || entry == "" || strings.TrimSpace(entry) != entry {
			return common.NewMessage("Invalid JSON format or values out of allowed range")
		}
		if key == GroupDisplayNamesOption {
			if seen[entry] || (entry != group && (entry == "auto" || entry == "default" || entries[entry] != "" || isRoutingGroup(entry))) {
				return common.NewMessage("Group name already exists")
			}
			seen[entry] = true
		}
		if key == "group_ratio_setting.group_colors" && !slices.Contains([]string{"blue", "teal", "green", "amber", "red", "purple", "pink", "grey"}, entry) {
			return common.NewMessage("Invalid JSON format or values out of allowed range")
		}
	}
	return nil
}

func GetGroupRatioSetting() *GroupRatioSetting {
	if groupRatioSetting.GroupSpecialUsableGroup == nil {
		groupRatioSetting.GroupSpecialUsableGroup = types.NewRWMap[string, map[string]string]()
		groupRatioSetting.GroupSpecialUsableGroup.AddAll(defaultGroupSpecialUsableGroup)
	}
	return &groupRatioSetting
}

func GetGroupRatioCopy() map[string]float64 {
	return groupRatioMap.ReadAll()
}

func ContainsGroupRatio(name string) bool {
	_, ok := groupRatioMap.Get(name)
	return ok
}

func GroupRatio2JSONString() string {
	return groupRatioMap.MarshalJSONString()
}

func UpdateGroupRatioByJSONString(jsonStr string) error {
	return types.LoadFromJsonString(groupRatioMap, jsonStr)
}

func GetGroupRatio(name string) float64 {
	if common.CurrentLinePricing().CustomLine(name) {
		return 1
	}
	ratio, ok := groupRatioMap.Get(name)
	if !ok {
		common.SysLog(common.LogText("group ratio not found: %s", name))
		return 1
	}
	return ratio
}

func GetGroupGroupRatio(userGroup, usingGroup string) (float64, bool) {
	if common.CurrentLinePricing().Enabled {
		return -1, false
	}
	gp, ok := groupGroupRatioMap.Get(userGroup)
	if !ok {
		return -1, false
	}
	ratio, ok := gp[usingGroup]
	if !ok {
		return -1, false
	}
	return ratio, true
}

func GroupGroupRatio2JSONString() string {
	return groupGroupRatioMap.MarshalJSONString()
}

func UpdateGroupGroupRatioByJSONString(jsonStr string) error {
	return types.LoadFromJsonString(groupGroupRatioMap, jsonStr)
}

func CheckGroupRatio(jsonStr string) error {
	checkGroupRatio := make(map[string]float64)
	err := json.Unmarshal([]byte(jsonStr), &checkGroupRatio)
	if err != nil {
		return err
	}
	for name, ratio := range checkGroupRatio {
		if ratio < 0 {
			return errors.New("group ratio must be not less than 0: " + name)
		}
	}
	return nil
}
