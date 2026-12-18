package oauth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
)

func TestOIDCProvider_GetName(t *testing.T) {
	settings := system_setting.GetOIDCSettings()
	originalDisplayName := settings.DisplayName
	defer func() { settings.DisplayName = originalDisplayName }()

	p := &OIDCProvider{}

	settings.DisplayName = ""
	assert.Equal(t, "OIDC", p.GetName())

	settings.DisplayName = "  Acme SSO  "
	assert.Equal(t, "Acme SSO", p.GetName())
}
func TestHostedGoogleProof(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keys := &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&key.PublicKey}}
	now := time.Now()
	for _, tc := range []struct {
		name, email, hd   string
		verified, managed bool
	}{
		{"gmail", "user@gmail.com", "", true, true},
		{"workspace", "user@example.org", "example.org", true, true},
		{"non-hosted", "user@example.org", "", true, false},
		{"unverified Gmail", "user@gmail.com", "", false, false},
		{"domain mismatch", "user@sub.example.org", "example.org", true, false},
		{"suffix", "user@gmail.com.example.org", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := jwt.MapClaims{"iss": googleIssuer, "aud": "our-client", "sub": "stable", "email": tc.email, "email_verified": tc.verified, "hd": tc.hd, "iat": now.Unix(), "exp": now.Add(time.Minute).Unix(), "nonce": "expected"}
			token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
			require.NoError(t, err)
			got, err := googleIdentity(t.Context(), keys, "our-client", token, "expected")
			require.NoError(t, err)
			assert.Equal(t, HostedIdentity{Subject: "stable", Email: tc.email, Managed: tc.managed}, got)
		})
	}
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"iss", "https://other.invalid"}, {"aud", "wrong"}, {"azp", "wrong"}, {"nonce", "old"}, {"sub", ""}, {"exp", now.Add(-time.Minute).Unix()}, {"iat", now.Add(time.Hour).Unix()},
	} {
		t.Run("reject "+tc.name, func(t *testing.T) {
			claims := jwt.MapClaims{"iss": googleIssuer, "aud": "our-client", "sub": "stable", "iat": now.Unix(), "exp": now.Add(time.Minute).Unix(), "nonce": "expected"}
			claims[tc.name] = tc.value
			token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
			require.NoError(t, err)
			_, err = googleIdentity(t.Context(), keys, "our-client", token, "expected")
			require.Error(t, err)
		})
	}
}
