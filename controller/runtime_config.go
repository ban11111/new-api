package controller

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var invalidRuntime = errors.New("invalid runtime configuration")

func validateRuntime(db *gorm.DB, cfg model.RuntimeConfig) error {
	if cfg.Commerce == nil || cfg.Inventory == nil || len(cfg.Sources) == 0 || cfg.InventoryTopic == cfg.TextTopic {
		return invalidRuntime
	}
	for _, topic := range []model.AlertDestination{cfg.InventoryTopic, cfg.TextTopic} {
		if topic.ChatID >= 0 || topic.ChatID < -9007199254740991 || topic.ThreadID <= 0 || topic.ThreadID > 9007199254740991 {
			return invalidRuntime
		}
	}
	ids := make([]int, 0, len(cfg.Sources))
	accounts := map[string]bool{}
	for _, s := range cfg.Sources {
		if s.Channel <= 0 || strings.TrimSpace(s.Account) == "" || accounts[s.Account] || strings.TrimSpace(s.Unit) == "" || s.MinSeconds < 0 || s.MinSeconds > 86400 || (s.Mode != "live" && s.Mode != "shadow") {
			return invalidRuntime
		}
		ids = append(ids, s.Channel)
		accounts[s.Account] = true
	}
	var channels []model.Channel
	if err := db.Select("id", "type", "base_url", "channel_info", "status").Where("id IN ?", ids).Find(&channels).Error; err != nil {
		return err
	}
	if len(channels) != len(ids) {
		return invalidRuntime
	}
	for i := range channels {
		ch := &channels[i]
		origin := inventoryOrigin(ch)
		if origin == "" || cfg.Sources[origin].Channel != ch.Id || ch.Status != common.ChannelStatusEnabled {
			return invalidRuntime
		}
	}
	var live []model.InventoryPlatform
	if err := db.Where("mode = ?", "live").Find(&live).Error; err != nil {
		return err
	}
	for _, p := range live {
		s := cfg.Sources[p.Origin]
		if s.Mode != "live" || s.Channel != p.Source || s.Account+"/"+s.Unit != p.Epoch {
			return invalidRuntime
		}
	}
	return nil
}

func LoadRuntime(ctx context.Context) error {
	db := model.DB.WithContext(ctx)
	var r model.RuntimeRevision
	if db.Last(&r).Error != nil || r.Revision < 1 {
		return invalidRuntime
	}
	cfg, err := r.Decode()
	if err != nil || validateRuntime(db, cfg) != nil {
		return invalidRuntime
	}
	if old := model.ActiveRuntime.Load(); old != nil && r.Revision < old.Revision {
		return invalidRuntime
	}
	// Only an applied revision may be advertised to the rollout controller.
	dir := os.Getenv("GENERATION_CONTROL_DIR")
	if os.Getenv("NODE_TYPE") == "worker" {
		dir = "/run/background"
	}
	if dir != "" {
		path := filepath.Join(dir, "runtime-revision")
		if os.WriteFile(path+".tmp", []byte(strconv.FormatInt(r.Revision, 10)), 0600) != nil || os.Rename(path+".tmp", path) != nil {
			return invalidRuntime
		}
	}
	model.ActiveRuntime.Store(&model.RuntimeSnapshot{Revision: r.Revision, Config: cfg})
	return nil
}

func RuntimeHistory(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var rows []model.RuntimeRevision
	if model.ActiveRuntime.Load() == nil || model.DB.Order("revision desc").Limit(30).Find(&rows).Error != nil || len(rows) == 0 {
		common.ApiErrorT(c, "Runtime configuration unavailable")
		return
	}
	common.ApiSuccess(c, rows)
}

func UpdateRuntime(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var input model.RuntimeSnapshot
	if model.ActiveRuntime.Load() == nil || common.DecodeJsonBody(c.Request.Body, &input) != nil || validateRuntime(model.DB, input.Config) != nil {
		common.ApiErrorT(c, "Check switches, inventory bindings and alert topics")
		return
	}
	if model.SaveRuntimeConfig(model.DB, input.Revision, c.GetInt("id"), input.Config) != nil {
		common.ApiErrorT(c, "Could not save configuration. Reload and check the revision.")
		return
	}
	common.ApiSuccess(c, input.Revision+1)
}
