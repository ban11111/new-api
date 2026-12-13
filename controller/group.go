package controller

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func GetGroups(c *gin.Context) {
	names := ratio_setting.GetGroupRatioSetting().DisplayNames
	displayNames := make(map[string]string)
	groupNames := make([]string, 0)
	for groupName := range ratio_setting.GetGroupRatioCopy() {
		groupNames = append(groupNames, groupName)
		if label, ok := names.Get(groupName); ok {
			displayNames[groupName] = label
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success":             true,
		"message":             "",
		"data":                groupNames,
		"group_display_names": displayNames,
	})
}

func GetUserGroups(c *gin.Context) {
	usableGroups := make(map[string]map[string]any)
	userGroup := ""
	// /api/user/groups is public, so anonymous requests have no user id and use the public groups
	if userId := c.GetInt("id"); userId > 0 {
		userGroup, _ = model.GetUserGroup(userId, false)
	}
	userUsableGroups := service.GetUserUsableGroups(userGroup)
	for groupName, _ := range ratio_setting.GetGroupRatioCopy() {
		// UserUsableGroups contains the groups that the user can use
		if desc, ok := userUsableGroups[groupName]; ok {
			usableGroups[groupName] = map[string]any{
				"ratio": service.GetUserGroupRatio(userGroup, groupName),
				"desc":  desc,
			}
		}
	}
	if _, ok := userUsableGroups["auto"]; ok {
		usableGroups["auto"] = map[string]any{
			"ratio": "auto",
			"desc":  setting.GetUsableGroupDescription("auto"),
		}
	}
	settings := ratio_setting.GetGroupRatioSetting()
	for group, row := range usableGroups {
		if common.CurrentLinePricing().CustomLine(group) {
			row["custom_line"] = true
		}
		if label, ok := settings.DisplayNames.Get(group); ok {
			row["display_name"] = label
		}
		if color, ok := settings.GroupColors.Get(group); ok {
			row["color"] = color
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    usableGroups,
	})
}

func SavePricingGroup(c *gin.Context) {
	var change struct {
		Before json.RawMessage       `json:"before"`
		After  model.PricingGroupRow `json:"after"`
	}
	if err := common.DecodeJson(c.Request.Body, &change); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	var before *model.PricingGroupRow
	if len(change.Before) == 0 || common.Unmarshal(change.Before, &before) != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	saved, err := model.SavePricingGroup(before, change.After)
	if err != nil {
		switch {
		case errors.Is(err, model.ErrPricingGroupConflict), errors.Is(err, model.ErrPricingGroupExists):
			common.ApiErrorStatus(c, http.StatusConflict, err)
		case errors.Is(err, model.ErrInvalidPricingGroup):
			common.ApiErrorStatus(c, http.StatusBadRequest, err)
		default:
			common.ApiError(c, err)
		}
		return
	}
	recordManageAudit(c, "option.update", map[string]any{"key": "GroupRatio", "group": saved.Name})
	common.ApiSuccess(c, saved)
}

func GetLinePricing(c *gin.Context) {
	common.ApiSuccess(c, common.CurrentLinePricing())
}

func SaveLinePricing(c *gin.Context) {
	var policy common.LinePricing
	if common.DecodeJson(c.Request.Body, &policy) != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	apply := c.Request.Method == http.MethodPatch
	preview, err := model.PreviewLinePricing(&policy, apply)
	if errors.Is(err, model.ErrModelPricingConflict) {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Please refresh and try again"))
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if apply {
		recordManageAudit(c, "option.update", map[string]any{"key": model.LinePricingOption, "version": policy.Version, "enabled": policy.Enabled})
	}
	common.ApiSuccess(c, gin.H{"policy": policy, "preview": preview, "discounts": operation_setting.GetPaymentSetting().AmountDiscount, "topup_ratios": common.TopupGroupRatio2JSONString(), "ratios": ratio_setting.GetGroupRatioCopy()})
}
