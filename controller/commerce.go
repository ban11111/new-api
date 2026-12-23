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
	c.Header("Cache-Control", "no-store")
	preview, err := model.PreviewInvitation(c.Query("code"), fdeWalletMode() == "live")
	if err != nil {
		common.ApiErrorT(c, "Database error, please contact the administrator")
		return
	}
	common.ApiSuccess(c, preview)
}

func CommerceAdmin(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 || !model.CommerceEnabled() {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	user, err := model.GetUserById(id, false)
	if err != nil || user == nil || !user.CanBeManagedBy(c.GetInt("role")) {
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
