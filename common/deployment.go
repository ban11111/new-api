package common

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const DeploymentPin = "STARLACE_CATALOG_SHA256"
const deploymentSettings = ` EMAIL_AUTH_FROM EMAIL_AUTH_BREVO_FROM TEXT_BILLING_INDEPENDENT_CHAT_MODELS TEXT_BILLING_INDEPENDENT_MODELS TEXT_BILLING_NATIVE_MODELS
 YUNQU_PRICING_GROUP YUNQU_PRICING_CHANNEL_ID FDE_MAX_TOPUP_CNY FDE_STRIPE_LIVE ORDINARY_REFERRALS_ENABLED TEXT_ALERT_ENABLED`
const deploymentDir = "/run/starlace-email"

// Persisted wallet ciphertext and verified email claims must remain readable
// across rotations of the transient signing key.
var storageKey string

func StorageKey() string {
	if storageKey != "" {
		return storageKey
	}
	return CryptoSecret
}

var ErrDeployment = errors.New("invalid deployment configuration")

func ManagedSixoner() bool {
	return os.Getenv(DeploymentPin) != "" && os.Getenv("SIXONER_USAGE_WORKER") == "true"
}

// The launcher supplies only the approved digest and node-local settings.
// Never accept arbitrary environment overrides from a credential file.
func LoadDeploymentEnvironment() error {
	if os.Getenv(DeploymentPin) == "" {
		return nil
	}
	if os.Getenv("EMAIL_AUTH_DIR") != deploymentDir {
		return ErrDeployment
	}
	if !ManagedSixoner() {
		key, err := os.ReadFile(deploymentDir + "/storage.key")
		if err != nil || len(key) == 0 {
			return ErrDeployment
		}
		storageKey = string(key)
	}
	raw, err := os.ReadFile(deploymentDir + "/environment.json")
	if err != nil {
		return ErrDeployment
	}
	var env map[string]string
	if Unmarshal(raw, &env) != nil {
		return ErrDeployment
	}
	names := strings.Fields(`SQL_DSN REDIS_CONN_STRING FDE_REPORT_DSN SESSION_SECRET CRYPTO_SECRET
 FDE_STRIPE_SECRET_KEY FDE_STRIPE_WEBHOOK_SECRET IMAGE_R2_ACCESS_KEY IMAGE_R2_ACCOUNT IMAGE_R2_SECRET_KEY YUNQU_PRICING_TOKEN
` + deploymentSettings)
	if ManagedSixoner() {
		if os.Getenv("NODE_TYPE") != "slave" || os.Getenv("SIXONER_READ_KEY_FILE") != deploymentDir+"/sixoner-read-key" || env["SIXONER_USAGE_MODE"] != "apply" {
			return ErrDeployment
		}
		names = strings.Fields("SQL_DSN REDIS_CONN_STRING CRYPTO_SECRET SIXONER_API_KEY_ID SIXONER_USAGE_FROM SIXONER_USAGE_MODE TEXT_ALERT_ENABLED")
	}
	if len(env) != len(names) {
		return ErrDeployment
	}
	for _, k := range names {
		if _, ok := os.LookupEnv(k); ok || env[k] == "" || strings.ContainsAny(env[k], "\x00\r\n") {
			return ErrDeployment
		}
	}
	for _, k := range names {
		if os.Setenv(k, env[k]) != nil {
			return ErrDeployment
		}
	}
	return nil
}

// Catalogs are installed once, before jobs and request handling. A release
// never mutates these bytes, including while old streams finish draining.
var deploymentFiles map[string]string

func InstallCatalog(body, pin string) error {
	if fmt.Sprintf("%x", sha256.Sum256([]byte(body))) != pin {
		return ErrDeployment
	}
	var bundle struct {
		Sixoner  map[string]string
		Files    map[string]string `json:"files"`
		Settings map[string]string `json:"settings"`
		Open     []string          `json:"open"`
	}
	if UnmarshalJsonStr(body, &bundle) != nil || len(bundle.Files) != 5 || len(bundle.Settings) != 11 {
		return ErrDeployment
	}
	if ManagedSixoner() {
		if len(bundle.Sixoner) != 3 || bundle.Settings["TEXT_ALERT_ENABLED"] != os.Getenv("TEXT_ALERT_ENABLED") {
			return ErrDeployment
		}
		for _, k := range []string{"SIXONER_API_KEY_ID", "SIXONER_USAGE_FROM", "SIXONER_USAGE_MODE"} {
			if bundle.Sixoner[k] == "" || bundle.Sixoner[k] != os.Getenv(k) {
				return ErrDeployment
			}
		}
		var rules map[int]RawMessage
		if UnmarshalJsonStr(bundle.Files["procurement.json"], &rules) != nil || rules[26] == nil || rules[48] == nil {
			return ErrDeployment
		}
		deploymentFiles = map[string]string{"procurement.json": bundle.Files["procurement.json"]}
		return nil
	}
	for _, k := range strings.Fields(deploymentSettings) {
		v := bundle.Settings[k]
		if v == "" || os.Getenv(k) != v {
			return ErrDeployment
		}
	}
	for _, name := range []string{"routes.json", "purchase.json", "extra-input.json", "procurement.json", "upstream-history.json"} {
		var m map[string]RawMessage
		if UnmarshalJsonStr(bundle.Files[name], &m) != nil || len(m) == 0 {
			return ErrDeployment
		}
	}
	var costs map[string]string
	if UnmarshalJsonStr(bundle.Files["purchase.json"], &costs) != nil {
		return ErrDeployment
	}
	for _, name := range []string{"registration", "oidc", "github", "microsoft", "telegram-login"} {
		_, err := os.Stat(filepath.Join(deploymentDir, name+".open"))
		if err != nil && !os.IsNotExist(err) {
			return ErrDeployment
		}
		enabled := slices.Contains(bundle.Open, name)
		if enabled != (err == nil) {
			return ErrDeployment
		}
	}
	deploymentFiles = bundle.Files
	return nil
}

func CatalogFile(dir, name string) ([]byte, error) {
	if deploymentFiles == nil {
		if os.Getenv(DeploymentPin) != "" {
			return nil, ErrDeployment
		}
		return os.ReadFile(filepath.Join(dir, name))
	}
	if strings.HasPrefix(name, "routes-") {
		name = "routes.json"
	}
	data, ok := deploymentFiles[name]
	if !ok {
		return nil, ErrDeployment
	}
	return []byte(data), nil
}
