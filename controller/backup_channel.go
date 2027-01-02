package controller

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"gorm.io/gorm"
)

// The coordinator binds the machine signature to the exact plan before
// submission. The existing deployment ledger requires an active root sponsor.
const backupSponsor = 1

type backupPlan struct {
	Base, Fingerprint, Name, Origin, Group, External, Pool string
	Channel                                                int
	Models                                                 map[string]struct {
		Template, Target int
		Price            string
		Paths            []string
	}
}

var backupEndpoints = map[string]constant.EndpointType{
	"gemini":               constant.EndpointTypeGemini,
	"/v1/chat/completions": constant.EndpointTypeOpenAI,
	"/v1/messages":         constant.EndpointTypeAnthropic,
	"/v1/responses":        constant.EndpointTypeOpenAIResponse,
}

func (p backupPlan) validate(db *gorm.DB, ch *model.Channel) string {
	if ch.Id != p.Channel || ch.Status != common.ChannelStatusManuallyDisabled || ch.GetPriority() >= 0 || ch.GetWeight() <= 0 ||
		ch.BalanceWalletID <= 0 || ch.Key == "" || ch.PlatformOrigin() == "" || ch.PlatformOrigin() != p.Origin || ch.Name != p.Name ||
		ch.Group != p.Pool || strings.Contains(ch.Group, ",") || len(p.Models) == 0 || len(p.Models) > 8 || len(ch.GetModels()) != len(p.Models) {
		return ""
	}
	switch ch.Type {
	case constant.ChannelTypeGemini, constant.ChannelTypeOpenAI, constant.ChannelTypeAnthropic:
	default:
		return ""
	}
	identity := "name:" + p.Group
	if p.External != "" {
		identity = "id:" + p.External
	}
	for name, m := range p.Models {
		var t model.CandidateModel
		var g model.UpstreamCandidate
		var b model.CandidateBinding
		var template model.Channel
		var first model.Ability
		if m.Target <= 0 || m.Template <= 0 || name == "" || len(m.Paths) == 0 || m.Price == "" || billing_setting.SmokeTestExpr(m.Price) != nil ||
			db.First(&t, m.Target).Error != nil || db.First(&g, t.CandidateID).Error != nil || g.Archived || g.ParentID != 0 ||
			g.Origin != p.Origin || g.Name != p.Group || g.Identity != identity ||
			db.Where("target_id = ?", t.ID).Last(&b).Error != nil || b.ChannelID != p.Channel || b.LocalModel != name || !bindingMatches(*ch, p.Origin, name, t.Model) ||
			db.First(&template, m.Template).Error != nil || template.Type != ch.Type || template.Status != common.ChannelStatusEnabled ||
			db.Where(map[string]any{"group": p.Pool, "model": name, "enabled": true}).Order("priority asc").Take(&first).Error != nil ||
			first.Priority == nil || *first.Priority <= ch.GetPriority() {
			return ""
		}
		for _, path := range m.Paths {
			if _, ok := backupEndpoints[path]; !ok {
				return ""
			}
		}
	}
	// Runtime accounting and diagnostics can change during a channel test.
	snapshot := *ch
	snapshot.Balance, snapshot.BalanceUpdatedTime, snapshot.TestTime, snapshot.ResponseTime, snapshot.UsedQuota = 0, 0, 0, 0, 0
	raw, err := common.Marshal([]any{snapshot, ch.BalanceWalletID})
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// BackupChannel is registered only on the admission socket, never on the API router.
func BackupChannel(w http.ResponseWriter, r *http.Request) {
	backupOperation(w, r, testChannel)
}

func backupOperation(w http.ResponseWriter, r *http.Request, probeChannel func(context.Context, *model.Channel, int, string, string, bool) testResult) {
	var req struct{ Action, Payload string }
	var p backupPlan
	pin := os.Getenv(common.DeploymentPin)
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if err != nil || pin == "" || common.Unmarshal(raw, &req) != nil || common.UnmarshalJsonStr(req.Payload, &p) != nil || (p.Channel <= 0 && req.Action != "status") ||
		(req.Action != "finish" && pin != p.Base) {
		w.WriteHeader(400)
		return
	}
	db := model.DB.WithContext(r.Context())
	var ch model.Channel
	var sponsor model.User
	if db.Select("id").Where("role = ? AND status = ?", common.RoleRootUser, common.UserStatusEnabled).First(&sponsor, backupSponsor).Error != nil {
		w.WriteHeader(403)
		return
	}
	if req.Action == "status" {
		_, _ = io.WriteString(w, pin)
		return
	}
	if db.First(&ch, p.Channel).Error != nil {
		w.WriteHeader(409)
		return
	}
	fingerprint := p.validate(db, &ch)
	if fingerprint == "" {
		w.WriteHeader(409)
		return
	}
	if req.Action == "check" {
		_, _ = io.WriteString(w, fingerprint)
		return
	}
	if fingerprint != p.Fingerprint {
		w.WriteHeader(409)
		return
	}
	cmd := deploymentCommand{ID: fmt.Sprintf("%x", sha256.Sum256([]byte(req.Payload))), Actor: backupSponsor, Base: p.Base, Action: "replace", Field: fmt.Sprintf("backup.%d", p.Channel)}
	switch req.Action {
	case "apply":
		if cmd.seal(req.Payload) == nil || db.Table(deploymentTable).Create(&cmd).Error != nil {
			w.WriteHeader(409)
			return
		}
	case "finish":
		var count int64
		if pin == p.Base || db.Table(deploymentTable).Where(&cmd).Where("status = ? AND target = ? AND created_at > ?", "applied", pin, time.Now().Add(-time.Hour)).Count(&count).Error != nil || count != 1 {
			w.WriteHeader(409)
			return
		}
		for name, m := range p.Models {
			for _, path := range m.Paths {
				probe := ch
				result := probeChannel(r.Context(), &probe, backupSponsor, name, string(backupEndpoints[path]), false)
				if result.localErr != nil || result.newAPIError != nil {
					w.WriteHeader(502)
					return
				}
			}
		}
		if model.ActivateBackup(db, p.Channel, func(tx *gorm.DB, current *model.Channel) bool { return p.validate(tx, current) == fingerprint }) != nil {
			w.WriteHeader(409)
			return
		}
		model.InitChannelCache()
		var enabled int64
		if db.Model(&model.Ability{}).Where("channel_id = ? AND enabled = ?", p.Channel, true).Count(&enabled).Error != nil ||
			enabled != int64(len(p.Models)) || db.Select("status").First(&ch, p.Channel).Error != nil || ch.Status != common.ChannelStatusEnabled {
			w.WriteHeader(503)
			return
		}
	default:
		w.WriteHeader(400)
		return
	}
	_, _ = io.WriteString(w, cmd.ID)
}
