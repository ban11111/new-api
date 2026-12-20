package controller

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func RequireLegacyTopUp(c *gin.Context) {
	if model.CommerceEnabled() {
		paymentError(c, common.NewMessage("Unsupported payment channel"))
		c.Abort()
	}
}

func InvitationCheck(c *gin.Context) {
	code := c.Query("code")
	valid := false
	if len(code) >= 4 && len(code) <= 32 && model.OrdinaryReferralsEnabled() {
		var count int64
		if err := model.DB.Model(&model.User{}).Where("aff_code = ? AND status = ?", code, common.UserStatusEnabled).Count(&count).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		valid = count == 1
	}
	common.ApiSuccess(c, gin.H{"valid": valid})
}

func CommerceAdmin(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 || !model.CommerceEnabled() {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	user, err := model.GetUserById(id, false)
	if err != nil || user == nil || !canManageTargetRole(c.GetInt("role"), user.Role) {
		common.ApiErrorT(c, "No permission to access users of same or higher level")
		return
	}
	if c.Request.Method == http.MethodPost {
		var body struct {
			Action      string `json:"action"`
			InviterID   int    `json:"inviter_id"`
			Retroactive bool   `json:"retroactive"`
			AmountFen   int64  `json:"amount_fen"`
			Reference   string `json:"reference"`
		}
		if c.ContentType() != "application/json" || c.ShouldBindJSON(&body) != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		a := model.CommerceAction{UserID: id, Actor: c.GetInt("id"), Action: body.Action}
		switch a.Action {
		case "bind":
			a.InviterID = body.InviterID
			a.Retroactive = body.Retroactive
		case "settle":
			a.AmountFen = body.AmountFen
			ref := strings.TrimSpace(body.Reference)
			a.Reference = &ref
		}
		if err := model.ApplyCommerceAction(a); err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	info, err := model.GetCommerceInfo(id)
	if err != nil {
		common.ApiErrorT(c, "User does not exist")
		return
	}
	common.ApiSuccess(c, info)
}
