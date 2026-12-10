package model

import (
	"encoding/json"
	"maps"
	"regexp"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	groupPricingOptionMutex sync.Mutex
	pricingGroupIDPattern   = regexp.MustCompile("^grp_[0-9a-f]{12}$")
	ErrPricingGroupConflict = common.NewMessage("Refresh the list and try again.")
	ErrPricingGroupExists   = common.NewMessage("Group name already exists")
	ErrInvalidPricingGroup  = common.NewMessage("Invalid JSON format or values out of allowed range")
)

// Name is the stable routing key. DisplayName holds the caption, with Name as
// the fallback for legacy groups. A nil option is absent; an empty description
// denotes a selectable group.
type PricingGroupRow struct {
	Name         string   `json:"name"`
	DisplayName  *string  `json:"display_name"`
	Ratio        *float64 `json:"ratio"`
	TopupRatio   *float64 `json:"topup_ratio"`
	Description  *string  `json:"description"`
	Color        *string  `json:"color"`
	DefaultModel *string  `json:"default_model"`
}

// UnmarshalJSON requires explicit nulls to clear optional entries. Omitting a
// pricing field must never silently turn an incomplete form into a removal.
func (r *PricingGroupRow) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := common.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, key := range []string{"name", "ratio", "topup_ratio", "description", "color", "default_model"} {
		if _, ok := fields[key]; !ok {
			return ErrInvalidPricingGroup
		}
	}
	type row PricingGroupRow
	return common.Unmarshal(data, (*row)(r))
}

func (r *PricingGroupRow) optionValues() map[string]any {
	values := make(map[string]any)
	if r == nil {
		return values
	}
	if r.DisplayName != nil && *r.DisplayName != "" && *r.DisplayName != r.Name {
		values[ratio_setting.GroupDisplayNamesOption] = *r.DisplayName
	}
	if r.Ratio != nil {
		values["GroupRatio"] = *r.Ratio
	}
	if r.TopupRatio != nil {
		values["TopupGroupRatio"] = *r.TopupRatio
	}
	if r.Description != nil {
		values["UserUsableGroups"] = *r.Description
	}
	if r.Color != nil {
		values["group_ratio_setting.group_colors"] = *r.Color
	}
	if r.DefaultModel != nil {
		values["group_ratio_setting.default_models"] = *r.DefaultModel
	}
	return values
}

func isPricingGroupOption(key string) bool {
	switch key {
	case "GroupRatio", "TopupGroupRatio", "UserUsableGroups", "group_ratio_setting.group_colors", "group_ratio_setting.default_models", ratio_setting.GroupDisplayNamesOption:
		return true
	default:
		return false
	}
}

// New editors supply a draft ID shared by all their option maps. Older
// clients send the caption as name and need the server to allocate the ID.
func (r *PricingGroupRow) resolveCreateID(groups map[string]map[string]any) {
	label := r.Name
	if r.DisplayName != nil && *r.DisplayName != "" {
		label = *r.DisplayName
	}
	if pricingGroupIDPattern.MatchString(r.Name) && label != r.Name {
		return
	}

	used := make(map[string]bool)
	for _, entries := range groups {
		for id := range entries {
			used[id] = true
		}
	}
	if used[r.Name] {
		return // An old client may be retrying a create for a legacy key.
	}
	r.DisplayName = &label
	var retryID string
	for id, value := range groups[ratio_setting.GroupDisplayNamesOption] {
		existingLabel := value.(string)
		if existingLabel == r.Name && r.Name != label {
			return // Keep conflicting legacy names visible to duplicate validation.
		}
		if existingLabel == label && pricingGroupIDPattern.MatchString(id) {
			retryID = id
		}
		used[existingLabel] = true
	}
	if retryID != "" {
		r.Name = retryID // An unacknowledged create can be safely retried.
		return
	}
	used[label] = true
	for {
		r.Name = "grp_" + common.GetUUID()[:12]
		if !used[r.Name] {
			return
		}
	}
}

// SavePricingGroup applies only the fields edited on this row. Lock the same
// option rows in a stable order across nodes, including on an unconfigured DB.
func SavePricingGroup(before *PricingGroupRow, after PricingGroupRow) (*PricingGroupRow, error) {
	missingName := after.Name == "" && (before != nil || after.DisplayName == nil || *after.DisplayName == "")
	if missingName || after.Name != strings.TrimSpace(after.Name) ||
		(before != nil && (before.Name == "" || strings.TrimSpace(before.Name) != before.Name)) ||
		(after.Ratio != nil && *after.Ratio < 0) || (after.TopupRatio != nil && *after.TopupRatio < 0) {
		return nil, ErrInvalidPricingGroup
	}
	if before != nil && before.Name != after.Name {
		// Older clients sent the edited caption as a replacement for the
		// routing key. Keep existing keys, channels and accounts on this ID.
		label := after.Name
		after.Name = before.Name
		after.DisplayName = &label
	}
	if before != nil && pricingGroupIDPattern.MatchString(before.Name) && before.DisplayName != nil &&
		(after.DisplayName == nil || *after.DisplayName == "" || *after.DisplayName == after.Name) {
		return nil, ErrInvalidPricingGroup
	}
	prior := before.optionValues()
	if len(after.optionValues()) == 0 {
		return nil, ErrInvalidPricingGroup
	}
	groupPricingOptionMutex.Lock()
	defer groupPricingOptionMutex.Unlock()

	settings := ratio_setting.GetGroupRatioSetting()
	options := []Option{
		{Key: "GroupRatio", Value: ratio_setting.GroupRatio2JSONString()},
		{Key: "TopupGroupRatio", Value: common.TopupGroupRatio2JSONString()},
		{Key: "UserUsableGroups", Value: setting.UserUsableGroups2JSONString()},
		{Key: "group_ratio_setting.default_models", Value: settings.DefaultModels.MarshalJSONString()},
		{Key: "group_ratio_setting.group_colors", Value: settings.GroupColors.MarshalJSONString()},
		{Key: ratio_setting.GroupDisplayNamesOption, Value: settings.DisplayNames.MarshalJSONString()},
	}
	groups := make(map[string]map[string]any, len(options))
	err := DB.Transaction(func(tx *gorm.DB) error {
		// Start with a write so SQLite also serializes editors before they read.
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&options).Error; err != nil {
			return err
		}
		for i := range options {
			option := &options[i]
			if err := lockForUpdate(tx).Where(&Option{Key: option.Key}).First(option).Error; err != nil {
				return err
			}
			var entries map[string]any
			if err := common.UnmarshalJsonStr(option.Value, &entries); err != nil || entries == nil {
				return ErrInvalidPricingGroup
			}
			for _, entry := range entries {
				_, numeric := entry.(float64)
				_, textual := entry.(string)
				if option.Key == "GroupRatio" || option.Key == "TopupGroupRatio" {
					if !numeric {
						return ErrInvalidPricingGroup
					}
				} else if !textual {
					return ErrInvalidPricingGroup
				}
			}
			groups[option.Key] = entries
		}
		if before == nil {
			after.resolveCreateID(groups)
		}
		desired := after.optionValues()
		current := map[string]any{}
		for key, entries := range groups {
			if value, ok := entries[after.Name]; ok {
				current[key] = value
			}
		}

		if before == nil && len(current) != 0 {
			if maps.Equal(current, desired) {
				return nil // Retry after the original creation committed.
			}
			return ErrPricingGroupExists
		}
		if before != nil && len(current) == 0 {
			return ErrPricingGroupConflict
		}

		if before == nil || desired[ratio_setting.GroupDisplayNamesOption] != prior[ratio_setting.GroupDisplayNamesOption] {
			label, _ := desired[ratio_setting.GroupDisplayNamesOption].(string)
			for name, existingLabel := range groups[ratio_setting.GroupDisplayNamesOption] {
				if name != after.Name && (existingLabel == after.Name || existingLabel == label) {
					return ErrPricingGroupExists
				}
			}
			if label != "" {
				if label == "auto" || label == "default" {
					return ErrPricingGroupExists
				}
				for _, entries := range groups {
					if _, exists := entries[label]; exists {
						return ErrPricingGroupExists
					}
				}
			}
		}

		changed := false
		for i := range options {
			option := &options[i]
			key := option.Key
			value, present := desired[key]
			if before != nil {
				if prior[key] == value || current[key] == value {
					continue
				}
				if current[key] != prior[key] {
					return ErrPricingGroupConflict
				}
			}
			entries := groups[key]
			if present {
				entries[after.Name] = value
			} else {
				delete(entries, after.Name)
			}
			encoded, err := common.Marshal(entries)
			if err != nil {
				return err
			}
			option.Value = string(encoded)
			if err := ratio_setting.ValidateGroupDisplayOption(key, option.Value, func(name string) bool {
				_, exists := groups["GroupRatio"][name]
				return exists
			}); err != nil {
				return ErrInvalidPricingGroup
			}
			if err := tx.Model(option).Update("value", option.Value).Error; err != nil {
				return err
			}
			changed = true
		}
		if changed {
			return bumpSyncTopic(tx, SyncTopicOptions)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	for _, option := range options {
		if err := updateOptionMapLocked(option.Key, option.Value); err != nil {
			return nil, err
		}
	}
	return &PricingGroupRow{
		Name:         after.Name,
		DisplayName:  pricingGroupValue[string](groups[ratio_setting.GroupDisplayNamesOption][after.Name]),
		Ratio:        pricingGroupValue[float64](groups["GroupRatio"][after.Name]),
		TopupRatio:   pricingGroupValue[float64](groups["TopupGroupRatio"][after.Name]),
		Description:  pricingGroupValue[string](groups["UserUsableGroups"][after.Name]),
		Color:        pricingGroupValue[string](groups["group_ratio_setting.group_colors"][after.Name]),
		DefaultModel: pricingGroupValue[string](groups["group_ratio_setting.default_models"][after.Name]),
	}, nil
}

func pricingGroupValue[T string | float64](entry any) *T {
	v, ok := entry.(T)
	if !ok {
		return nil
	}
	return &v
}
