package common

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeploymentCatalog(t *testing.T) {
	old := deploymentFiles
	t.Cleanup(func() { deploymentFiles = old })
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "purchase.json"), []byte("legacy"), 0600))
	files := map[string]string{"routes.json": `{"group":{}}`, "purchase.json": `{"model":"1"}`, "procurement.json": `{"1":{}}`, "extra-input.json": `{"model":{}}`, "upstream-history.json": `{"origin":{}}`}
	settings := map[string]string{}
	for _, k := range strings.Fields(deploymentSettings) {
		t.Setenv(k, "test")
		settings[k] = "test"
	}
	body, err := Marshal(map[string]any{"files": files, "settings": settings})
	require.NoError(t, err)
	pin := fmt.Sprintf("%x", sha256.Sum256(body))
	t.Setenv(DeploymentPin, pin)
	_, err = CatalogFile(dir, "purchase.json")
	require.ErrorIs(t, err, ErrDeployment)
	require.ErrorIs(t, InstallCatalog(string(body)+" ", pin), ErrDeployment)
	t.Setenv("EMAIL_AUTH_FROM", "wrong")
	require.ErrorIs(t, InstallCatalog(string(body), pin), ErrDeployment)
	t.Setenv("EMAIL_AUTH_FROM", "test")
	require.NoError(t, InstallCatalog(string(body), pin))
	for name, expected := range files {
		if name == "routes.json" {
			name = "routes-abc.json"
		}
		value, err := CatalogFile(dir, name)
		require.NoError(t, err)
		assert.Equal(t, expected, string(value))
	}
	_, err = CatalogFile(dir, "unexpected")
	assert.ErrorIs(t, err, ErrDeployment)
}

func TestDeploymentSixonerIsolation(t *testing.T) {
	old := deploymentFiles
	t.Cleanup(func() { deploymentFiles = old })
	cfg := map[string]string{"SIXONER_USAGE_MODE": "apply", "SIXONER_API_KEY_ID": "10", "SIXONER_USAGE_FROM": "2026-01-02T00:00:00Z"}
	for k, v := range cfg {
		t.Setenv(k, v)
	}
	settings := make(map[string]string)
	for _, name := range strings.Fields(deploymentSettings) {
		settings[name] = "true"
	}
	t.Setenv("TEXT_ALERT_ENABLED", "true")
	t.Setenv("SIXONER_USAGE_WORKER", "true")
	rules := "{\"26\":{},\"48\":{}}"
	body, err := Marshal(map[string]any{"settings": settings, "sixoner": cfg, "files": map[string]string{"purchase.json": "{}", "procurement.json": rules, "extra-input.json": "{}", "routes.json": "{}", "upstream-history.json": "{}"}})
	require.NoError(t, err)
	pin := fmt.Sprintf("%x", sha256.Sum256(body))
	t.Setenv(DeploymentPin, pin)
	require.NoError(t, InstallCatalog(string(body), pin))
	raw, err := CatalogFile("/missing", "procurement.json")
	require.NoError(t, err)
	assert.Equal(t, rules, string(raw))
	_, err = CatalogFile("/missing", "purchase.json")
	assert.ErrorIs(t, err, ErrDeployment)
	t.Setenv("SIXONER_API_KEY_ID", "11")
	require.ErrorIs(t, InstallCatalog(string(body), pin), ErrDeployment)
}

func TestDeploymentStorageSurvivesSigningRotation(t *testing.T) {
	oldKey, oldSecret := storageKey, CryptoSecret
	t.Cleanup(func() { storageKey, CryptoSecret = oldKey, oldSecret })
	storageKey, CryptoSecret = "", "previous"
	before := GenerateHMAC("verified-email:user@example.org")
	storageKey, CryptoSecret = CryptoSecret, "next"
	assert.Equal(t, before, GenerateHMACWithKey([]byte(StorageKey()), "verified-email:user@example.org"))
	assert.NotEqual(t, before, GenerateHMAC("verified-email:user@example.org"))
}
