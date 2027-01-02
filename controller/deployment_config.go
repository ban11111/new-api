package controller

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

const deploymentTable = "starlace_config.commands"

var protectedFields = strings.Fields(`SQL_DSN REDIS_CONN_STRING FDE_REPORT_DSN SESSION_SECRET CRYPTO_SECRET
FDE_STRIPE_SECRET_KEY FDE_STRIPE_WEBHOOK_SECRET IMAGE_R2_ACCESS_KEY IMAGE_R2_ACCOUNT IMAGE_R2_SECRET_KEY YUNQU_PRICING_TOKEN
resend-key brevo-key github.client oidc.client microsoft.client telegram-login.client ses.json maintenance.json inventory-alert.json text-alert.json sixoner-read-key`)

type deploymentCommand struct {
	ID       string
	Actor    int
	Base     string
	Action   string
	Field    string
	Envelope string `json:"-"`
}
type deploymentEvent struct {
	Actor                               int
	Base, Action, Field, Status, Target string
	CreatedAt                           time.Time
}
type deploymentRequest struct {
	Base   string
	Action string
	Field  string
	Value  string
}

func deploymentSession(c *gin.Context) bool {
	id, ok := middleware.GetSessionAuthIdentity(c)
	if !ok || id.UserID != c.GetInt("id") || c.GetInt("role") != common.RoleRootUser || os.Getenv(common.DeploymentPin) == "" {
		c.AbortWithStatus(http.StatusForbidden)
		return false
	}
	return true
}

// Explicit projection: never serialize the vault, command envelopes or responses.
func DeploymentOverview(c *gin.Context) {
	if !deploymentSession(c) {
		return
	}
	pin := os.Getenv(common.DeploymentPin)
	db := model.DB.WithContext(c.Request.Context())
	var events []deploymentEvent
	if db.Table(deploymentTable).Select("actor,base,action,field,status,target,created_at").Order("created_at DESC").Limit(50).Find(&events).Error != nil {
		common.ApiErrorT(c, "Runtime configuration unavailable")
		return
	}
	selected := c.DefaultQuery("revision", pin)
	if selected != pin && !slices.ContainsFunc(events, func(e deploymentEvent) bool {
		return e.Status == "applied" && (selected == e.Base || selected == e.Target)
	}) {
		c.AbortWithStatus(400)
		return
	}
	var row struct{ Body string }
	var data struct {
		Files    map[string]string
		Settings map[string]string
		Open     []string
		Sixoner  map[string]string
		SESHosts []string `json:"ses_hosts"`
	}
	if db.Table("starlace_config.catalogs").Select("body").Where("digest = ?", selected).Take(&row).Error != nil ||
		fmt.Sprintf("%x", sha256.Sum256([]byte(row.Body))) != selected || common.UnmarshalJsonStr(row.Body, &data) != nil {
		common.ApiErrorT(c, "Runtime configuration unavailable")
		return
	}
	fields := data.Files
	if fields == nil {
		c.AbortWithStatus(503)
		return
	}
	settings, _ := common.Marshal(data.Settings)
	flags, _ := common.Marshal(data.Open)
	ses, _ := common.Marshal(data.SESHosts)
	if data.Sixoner != nil {
		raw, _ := common.Marshal(data.Sixoner)
		fields["Sixoner"] = string(raw)
	}
	fields["settings"] = string(settings)
	fields["open"] = string(flags)
	fields["ses_hosts"] = string(ses)
	common.ApiSuccess(c, gin.H{"pin": pin, "fields": fields, "protected": protectedFields, "events": events})
}

func validDeploymentEdit(r deploymentRequest) bool {
	secret := slices.Contains(protectedFields, r.Field)
	if r.Action == "reveal" {
		return secret && r.Value == ""
	}
	if r.Action != "replace" || strings.TrimSpace(r.Value) == "" || strings.ContainsRune(r.Value, 0) {
		return false
	}
	if r.Field == "sixoner-read-key" {
		return len(r.Value) > 4 && len(r.Value) <= 4096 && strings.HasPrefix(r.Value, "uak_") && !strings.ContainsAny(r.Value, " \r\n\t")
	}
	if secret {
		return len(r.Value) <= 16384
	}
	var objects map[string]common.RawMessage
	switch r.Field {
	case "open", "ses_hosts":
		var names []string
		return common.GetJsonType([]byte(r.Value)) == "array" && common.UnmarshalJsonStr(r.Value, &names) == nil
	case "Sixoner":
		var cfg map[string]string
		if common.UnmarshalJsonStr(r.Value, &cfg) != nil || len(cfg) != 3 || cfg["SIXONER_USAGE_MODE"] != "apply" {
			return false
		}
		id, err := strconv.ParseInt(cfg["SIXONER_API_KEY_ID"], 10, 64)
		since, dateErr := time.Parse(time.RFC3339, cfg["SIXONER_USAGE_FROM"])
		return err == nil && id > 0 && dateErr == nil && since.Unix() > 0 && !since.After(time.Now())
	case "settings":
		var settings map[string]string
		return common.UnmarshalJsonStr(r.Value, &settings) == nil && len(settings) == 11
	case "routes.json":
		return service.ValidateTextCatalog([]byte(r.Value), nil) == nil
	case "purchase.json":
		var prices map[string]string
		if common.UnmarshalJsonStr(r.Value, &prices) != nil || len(prices) == 0 {
			return false
		}
		for k, v := range prices {
			if k == "" || v == "" || billing_setting.SmokeTestExpr(v) != nil {
				return false
			}
		}
		return true
	case "procurement.json":
		var rules map[int]procurementRule
		if common.UnmarshalJsonStr(r.Value, &rules) != nil || len(rules) == 0 {
			return false
		}
		for id, v := range rules {
			if id < 1 || v.Name == "" || !strings.HasPrefix(v.Origin, "https://") || v.Unit <= 0 {
				return false
			}
		}
		return true
	case "extra-input.json", "upstream-history.json":
		if common.UnmarshalJsonStr(r.Value, &objects) != nil || len(objects) == 0 {
			return false
		}
		for k, v := range objects {
			if k == "" || common.GetJsonType(v) != "object" {
				return false
			}
		}
		return true
	}
	return false
}

func (cmd deploymentCommand) aad() []byte {
	return []byte(fmt.Sprintf("%s|%d|%s|%s|%s", cmd.ID, cmd.Actor, cmd.Base, cmd.Action, cmd.Field))
}

func (r deploymentRequest) sessionEdit() bool {
	if r.Action != "replace" || slices.Contains(protectedFields, r.Field) {
		return false
	}
	switch r.Field {
	case "routes.json", "purchase.json", "procurement.json", "extra-input.json", "upstream-history.json", "settings", "open", "ses_hosts", "Sixoner":
		return true
	}
	return false
}

func DeploymentAction(c *gin.Context) {
	if !deploymentSession(c) {
		return
	}
	origin, err := url.Parse(c.GetHeader("Origin"))
	if err != nil || origin.Scheme != "https" || !strings.EqualFold(origin.Host, c.Request.Host) || c.ContentType() != "application/json" {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10))
	var r deploymentRequest
	if err != nil || common.Unmarshal(body, &r) != nil || r.Base != os.Getenv(common.DeploymentPin) {
		common.ApiErrorT(c, "Could not save configuration. Reload and check the revision.")
		return
	}
	// Only known non-secret documents accept a current browser session.
	// Older clients that supply a proof must still consume it.
	if r.sessionEdit() && c.GetHeader("X-Security-Proof") == "" {
		identity, _ := middleware.GetSessionAuthIdentity(c)
		_, user, sessionErr := service.ValidateLoginSession(identity)
		if sessionErr != nil || user.Role != common.RoleRootUser {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
	} else {
		ctx, _ := common.Marshal(map[string]string{"digest": fmt.Sprintf("%x", sha256.Sum256(body))})
		if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeDeployment, Context: ctx}) == nil {
			return
		}
	}
	if !validDeploymentEdit(r) {
		common.ApiErrorT(c, "Invalid deployment configuration")
		return
	}
	cmd := deploymentCommand{ID: rand.Text(), Actor: c.GetInt("id"), Base: r.Base, Action: r.Action, Field: r.Field}
	reply := cmd.seal(r.Value)
	if reply == nil {
		c.AbortWithStatus(503)
		return
	}
	db := model.DB.WithContext(c.Request.Context())
	if db.Table(deploymentTable).Create(&cmd).Error != nil {
		common.ApiErrorT(c, "Could not save configuration. Reload and check the revision.")
		return
	}
	if cmd.Action != "reveal" {
		common.ApiSuccess(c, cmd.ID)
		return
	}
	// The response uses a per-request key, never a process-wide reveal cache.
	responseBlock, _ := aes.NewCipher(reply)
	responseBox, err := cipher.NewGCMWithRandomNonce(responseBlock)
	if err != nil {
		c.AbortWithStatus(503)
		return
	}
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(12 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-deadline.C:
			common.ApiErrorT(c, "Runtime configuration unavailable")
			return
		case <-tick.C:
			var result struct{ Status, Answer string }
			if db.Table(deploymentTable).Select("status,answer").Where("id = ? AND actor = ?", cmd.ID, cmd.Actor).Take(&result).Error != nil {
				c.AbortWithStatus(503)
				return
			}
			if result.Status == "pending" {
				continue
			}
			ciphertext, err := base64.StdEncoding.DecodeString(result.Answer)
			if result.Status != "revealed" || err != nil || len(ciphertext) < responseBox.Overhead() {
				c.AbortWithStatus(503)
				return
			}
			raw, err := responseBox.Open(nil, nil, ciphertext, cmd.aad())
			if err != nil {
				c.AbortWithStatus(503)
				return
			}
			common.ApiSuccess(c, gin.H{"value": string(raw)})
			return
		}
	}
}

func (cmd *deploymentCommand) seal(value string) []byte {
	key, err := os.ReadFile("/run/starlace-email/console.key")
	if err != nil {
		return nil
	}
	secret, err := hex.DecodeString(string(key))
	if err != nil || len(secret) != 32 {
		return nil
	}
	block, _ := aes.NewCipher(secret)
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil
	}
	reply := make([]byte, 32)
	rand.Read(reply)
	cmd.Envelope = base64.StdEncoding.EncodeToString(box.Seal(nil, nil, append(reply, []byte(value)...), cmd.aad()))
	return reply
}
