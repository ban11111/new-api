package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func SupportTickets(staff bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := c.GetInt("id")
		if identity, ok := middleware.GetSessionAuthIdentity(c); !ok || identity.UserID != user || user <= 0 {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		id := 0
		var err error
		if c.Param("id") != "" {
			id, err = strconv.Atoi(c.Param("id"))
			if err != nil || id <= 0 {
				common.ApiErrorT(c, "Invalid request")
				return
			}
		}
		const dbError = "Database error, please contact the administrator"
		if c.Request.Method == http.MethodGet {
			q := model.TicketScope(model.DB, user, staff)
			if id == 0 {
				page, _ := strconv.Atoi(c.Query("page"))
				if page < 1 || page > 1000000 {
					page = 1
				}
				var paid, total int64
				if !staff {
					paid, err = model.NetPaidFen(user)
				}
				items := []model.SupportTicket{}
				if err != nil || q.Count(&total).Error != nil || q.Order("updated_at DESC,id DESC").Limit(20).Offset((page-1)*20).Find(&items).Error != nil {
					common.ApiErrorT(c, dbError)
					return
				}
				if !staff {
					for i := range items {
						items[i].UserID = 0
					}
				}
				common.ApiSuccess(c, gin.H{"eligible": paid >= 10000, "paid_cents": paid, "email": "support@starlace-ai.com", "items": items, "total": total, "page_size": 20})
				return
			}
			var ticket model.SupportTicket
			messages := []model.TicketMessage{}
			err = q.First(&ticket, id).Error
			if err == nil {
				if model.DB.Where("ticket_id = ?", ticket.ID).Order("id").Find(&messages).Error != nil {
					common.ApiErrorT(c, dbError)
					return
				}
				if !staff {
					ticket.UserID = 0
				}
				common.ApiSuccess(c, gin.H{"ticket": ticket, "messages": messages})
				return
			}
		} else {
			var input struct {
				Subject string `json:"subject"`
				Body    string `json:"body"`
			}
			if !strings.HasSuffix(c.FullPath(), "/close") {
				if c.ContentType() != "application/json" || c.ShouldBindJSON(&input) != nil {
					common.ApiErrorT(c, "Invalid request")
					return
				}
				input.Subject = strings.TrimSpace(input.Subject)
				input.Body = strings.TrimSpace(input.Body)
				if input.Body == "" || utf8.RuneCountInString(input.Body) > 4000 || strings.ContainsRune(input.Body, 0) || (id == 0 && (input.Subject == "" || utf8.RuneCountInString(input.Subject) > 100 || strings.ContainsRune(input.Subject, 0))) {
					common.ApiErrorT(c, "Invalid request")
					return
				}
			}
			var ticket model.SupportTicket
			ticket, err = model.WriteTicket(user, id, staff, input.Subject, input.Body)
			if err == nil {
				if !staff {
					ticket.UserID = 0
				}
				common.ApiSuccess(c, ticket)
				return
			}
		}
		if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, model.ErrTicketUnavailable) {
			common.ApiErrorT(c, "Invalid request")
			return
		}
		common.ApiErrorT(c, dbError)
	}
}
