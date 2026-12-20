package controller

import (
	"context"
	"errors"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var fdeOrderPrefix = regexp.MustCompile(`^[0-9a-f]{0,32}$`)

// Opening the pool is lazy and does not ping FDE on wallet startup.
var fdeReports = sync.OnceValues(func() (*gorm.DB, error) {
	return model.OpenFDEReports(os.Getenv("FDE_REPORT_DSN"))
})

func parseFDEFilters(c *gin.Context) (model.FDEOrderFilter, bool) {
	f := model.FDEOrderFilter{
		Currency: strings.ToLower(c.Query("currency")),
		Status:   c.Query("status"),
		Prefix:   strings.ToLower(strings.TrimSpace(c.Query("order_id"))),
	}
	f.Page, _ = strconv.Atoi(c.DefaultQuery("p", "1"))
	f.PageSize, _ = strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if f.Page < 1 || f.Page > 1_000_000 || f.PageSize < 1 || f.PageSize > 100 ||
		!slices.Contains([]string{"", "cny", "sgd"}, f.Currency) ||
		!slices.Contains([]string{"", "pending", "processing", "failed", "expired", "paid"}, f.Status) ||
		!fdeOrderPrefix.MatchString(f.Prefix) {
		return f, false
	}
	for _, field := range []string{"from", "to"} {
		raw := c.Query(field)
		if raw == "" {
			continue
		}
		day, err := time.ParseInLocation(time.DateOnly, raw, model.FDETimeZone)
		if err != nil || day.Year() < 1970 {
			return f, false
		}
		if field == "from" {
			f.From = day.Unix()
		} else {
			f.Until = day.AddDate(0, 0, 1).Unix()
		}
	}
	return f, f.Until == 0 || f.From < f.Until
}

func FDEOrders(c *gin.Context) {
	id := c.Param("id")
	f, valid := parseFDEFilters(c)
	if !valid || id != "" && (len(id) != 32 || !fdeOrderPrefix.MatchString(id)) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	db, err := fdeReports()
	var result any
	if err == nil {
		if id == "" {
			result, err = model.ReadFDEOrders(ctx, db, f, time.Now())
		} else {
			result, err = model.ReadFDEOrder(ctx, db, id)
		}
	}
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("No data available"))
	case err != nil:
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Failed to load billing history"))
	default:
		common.ApiSuccess(c, result)
	}
}
