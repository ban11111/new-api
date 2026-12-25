package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/invoicepdf"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func attachInvoices(c *gin.Context, orders []*model.TopUp, items []walletOrder, admin bool) bool {
	if c.GetBool("use_access_token") {
		return true
	}
	infos, err := model.InvoiceSummaries(c.Request.Context(), orders)
	if err != nil {
		common.ApiErrorT(c, "Failed to load billing history")
		return false
	}
	for i, item := range items {
		if info, ok := infos[item.Id]; ok {
			if !admin {
				info.Payment = nil
			}
			items[i].Invoice = &info
		}
	}
	return true
}

func invoiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		common.ApiErrorStatus(c, 404, common.NewMessage("Order not found"))
	case errors.Is(err, model.ErrInvoiceInput):
		common.ApiErrorStatus(c, 400, common.NewMessage("Check the invoice details and supported characters"))
	case errors.Is(err, model.ErrInvoiceConflict):
		common.ApiErrorStatus(c, 409, common.NewMessage("Invoice changed. Refresh and try again."))
	default:
		common.ApiErrorStatus(c, 500, common.NewMessage("Could not process invoice"))
	}
}

func WalletInvoice(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil || id <= 0 || c.GetInt("id") <= 0 {
			invoiceError(c, model.ErrInvoiceInput)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		var input model.InvoiceAction
		if action != "download" {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
			if c.ContentType() != "application/json" || c.ShouldBindJSON(&input) != nil || !invoicepdf.Supports(input.Name) {
				invoiceError(c, model.ErrInvoiceInput)
				return
			}
		}
		if action == "adjust" {
			err = model.AdjustInvoice(c.Request.Context(), c.GetInt("id"), id, input)
			if err != nil {
				invoiceError(c, err)
				return
			}
			common.ApiSuccess(c, nil)
			return
		}
		if action == "review-name" || action == "review-verification" {
			err = model.ReviewInvoice(c.Request.Context(), c.GetInt("id"), id, action == "review-verification", input)
			if err != nil {
				invoiceError(c, err)
				return
			}
			common.ApiSuccess(c, nil)
			return
		}
		row, err := model.UserInvoice(c.Request.Context(), c.GetInt("id"), id, action, input.Name)
		if err != nil {
			invoiceError(c, err)
			return
		}
		if action != "download" {
			common.ApiSuccess(c, nil)
			return
		}
		data, err := invoicepdf.Render(row)
		if err != nil {
			invoiceError(c, err)
			return
		}
		c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("%s-Rev%d.pdf", row.Number, row.Version)))
		c.Data(http.StatusOK, "application/pdf", data)
	}
}

// Preserve the unconverted amount separately from the existing referral calculation.
func processorPayment(raw, code string, minor bool) model.ProcessorPayment {
	payment := model.ProcessorPayment{CNY: confirmedCNY(raw, code, minor), Currency: strings.ToUpper(code)}
	if len(raw) > 32 || strings.ContainsAny(raw, "eE") {
		return payment
	}
	amount, err := decimal.NewFromString(raw)
	if err != nil || !amount.IsPositive() {
		return payment
	}
	if minor {
		// Only automate minor-unit conversions supported by these adapters.
		if payment.Currency != "CNY" && payment.Currency != "USD" && payment.Currency != "SGD" && payment.Currency != "EUR" {
			return payment
		}
		amount = amount.Shift(-2)
	}
	payment.Paid = amount.String()
	return payment
}
