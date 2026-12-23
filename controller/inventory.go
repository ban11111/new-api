package controller

import (
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type inventoryView struct {
	Platform model.InventoryPlatform
	Policy   model.InventoryPolicy
	State    model.InventoryState
}

func InventoryOverview(c *gin.Context) {
	db := model.DB.WithContext(c.Request.Context())
	var platforms []model.InventoryPlatform
	var states []model.InventoryState
	configs, err := model.InventoryPolicies(db)
	if err != nil || db.Order("id").Find(&platforms).Error != nil || db.Find(&states).Error != nil {
		common.ApiErrorT(c, "Operation failed")
		return
	}
	byID := map[int]model.InventoryState{}
	for _, s := range states {
		byID[s.Platform] = s
	}
	rows := make([]inventoryView, 0, len(platforms))
	for _, p := range platforms {
		rows = append(rows, inventoryView{p, model.EffectiveInventoryPolicy(configs, p.ID), byID[p.ID]})
	}
	common.ApiSuccess(c, gin.H{"defaults": configs[0], "rows": rows})
}
func InventoryPolicy(c *gin.Context) {
	id := 0
	var err error
	if c.Param("scope") != "global" {
		id, err = strconv.Atoi(c.Param("scope"))
		if err != nil || id <= 0 {
			common.ApiError(c, model.ErrInventoryPolicy)
			return
		}
	}
	db := model.DB.WithContext(c.Request.Context())
	if c.Request.Method == "PUT" {
		var in model.InventoryPolicy
		if c.ShouldBindJSON(&in) != nil || in.Revision < 0 {
			common.ApiError(c, model.ErrInventoryPolicy)
			return
		}
		if err = model.SaveInventoryPolicy(db, id, c.GetInt("id"), in); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	configs, err := model.InventoryPolicies(db)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if id == 0 {
		common.ApiSuccess(c, configs[0])
		return
	}
	common.ApiSuccess(c, model.EffectiveInventoryPolicy(configs, id))
}
func InventoryHistory(c *gin.Context) {
	db := model.DB.WithContext(c.Request.Context())
	id, e1 := strconv.Atoi(c.DefaultQuery("platform", "0"))
	before, e2 := strconv.ParseInt(c.DefaultQuery("before", "0"), 10, 64)
	end, e3 := strconv.ParseInt(c.DefaultQuery("end", strconv.FormatInt(time.Now().Unix()+1, 10)), 10, 64)
	start, e4 := strconv.ParseInt(c.DefaultQuery("start", strconv.FormatInt(end-30*86400, 10)), 10, 64)
	if errors.Join(e1, e2, e3, e4) != nil || id < 0 || before < 0 || start < 0 || start >= end {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if id > 0 {
		db = db.Where("platform = ?", id)
	}
	var data any
	switch c.Param("kind") {
	case "history":
		span := c.DefaultQuery("span", "day")
		if id == 0 || !(span == "hour" || span == "day" || span == "minute") {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		if start < time.Now().Unix()-365*86400 {
			span = "day"
		} else if span == "minute" && start < time.Now().Unix()-30*86400 {
			span = "hour"
		}
		if span == "minute" {
			db = db.Where("at >= ? AND at < ?", start, end).Order("at DESC")
			data = &[]model.InventorySample{}
		} else {
			db = db.Where("span = ? AND start >= ? AND start < ?", span, service.InventoryBucket(start, span), end).Order("start DESC")
			data = &[]model.InventoryRollup{}
		}
		if before > 0 {
			if span == "minute" {
				db = db.Where("at < ?", before)
			} else {
				db = db.Where("start < ?", before)
			}
		}
		if err := db.Limit(500).Find(data).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		common.ApiSuccess(c, gin.H{"span": span, "rows": data})
		return
	case "events", "refills":
		db = db.Where("at >= ? AND at < ?", start, end)
		if before > 0 {
			db = db.Where("id < ?", before)
		}
		if c.Param("kind") == "events" {
			if status := c.Query("status"); status != "" {
				db = db.Where("status = ?", status)
			}
			if kind := c.Query("reason"); kind != "" {
				db = db.Where("kind = ?", kind)
			}
			data = &[]model.InventoryEvent{}
		} else {
			data = &[]model.InventoryRefill{}
		}
	default:
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := db.Order("id DESC").Limit(50).Find(data).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, data)
}
func ResolveInventory(c *gin.Context) {
	var in struct {
		Delivered *bool
		Attempts  int
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 || c.ShouldBindJSON(&in) != nil || in.Delivered == nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	db := model.DB.WithContext(c.Request.Context())
	var e model.InventoryEvent
	if err = db.First(&e, id).Error; err != nil || e.Attempts != in.Attempts || e.Status != "unknown" && e.Status != "failed" {
		common.ApiError(c, model.ErrInventoryConflict)
		return
	}
	from := e.Status
	e.Status = "pending"
	e.Due = time.Now().Unix()
	e.Operator = c.GetInt("id")
	if *in.Delivered {
		e.Status = "sent"
	}
	if err = service.FinishInventoryDelivery(db, e, from, e.Due); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}
