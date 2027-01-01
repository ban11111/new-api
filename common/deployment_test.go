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

func TestDeploymentStorageSurvivesSigningRotation(t *testing.T) {
	oldKey, oldSecret := storageKey, CryptoSecret
	t.Cleanup(func() { storageKey, CryptoSecret = oldKey, oldSecret })
	storageKey, CryptoSecret = "", "previous"
	before := GenerateHMAC("verified-email:user@example.org")
	storageKey, CryptoSecret = CryptoSecret, "next"
	assert.Equal(t, before, GenerateHMACWithKey([]byte(StorageKey()), "verified-email:user@example.org"))
	assert.NotEqual(t, before, GenerateHMAC("verified-email:user@example.org"))
}
