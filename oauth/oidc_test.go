package oauth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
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

func TestHostedTelegramStart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EMAIL_AUTH_DIR", dir)
	secure, origins, legacy := common.SessionCookieSecure, common.SessionCookieTrustedURLs, common.TelegramOAuthEnabled
	t.Cleanup(func() {
		common.SessionCookieSecure, common.SessionCookieTrustedURLs, common.TelegramOAuthEnabled = secure, origins, legacy
	})
	common.SessionCookieSecure, common.SessionCookieTrustedURLs, common.TelegramOAuthEnabled = true, []string{"https://app.example.org"}, false
	const slug = "telegram-login"
	client := filepath.Join(dir, slug+".client")
	require.NoError(t, os.WriteFile(client, []byte("123456\nexample-client-secret"), 0600))
	assert.Nil(t, HostedClient(slug))
	require.NoError(t, os.WriteFile(filepath.Join(dir, slug+".open"), nil, 0600))
	config := HostedClient(slug)
	require.NotNil(t, config)
	verifier := oauth2.GenerateVerifier()
	raw := HostedAuthorizationURL(config, slug, "state", verifier)
	u, err := url.Parse(raw)
	require.NoError(t, err)
	assert.Equal(t, "https://oauth.telegram.org/auth", u.Scheme+"://"+u.Host+u.Path)
	assert.Equal(t, url.Values{
		"client_id": {"123456"}, "response_type": {"code"}, "state": {"state"},
		"redirect_uri": {"https://app.example.org/oauth/telegram-login"}, "scope": {"openid"},
		"code_challenge_method": {"S256"}, "code_challenge": {oauth2.S256ChallengeFromVerifier(verifier)},
		"nonce": {common.GenerateHMAC("telegram-nonce:" + verifier)},
	}, u.Query())
	common.TelegramOAuthEnabled = true
	assert.Nil(t, HostedClient(slug))
	common.TelegramOAuthEnabled = false
	require.NoError(t, os.WriteFile(client, []byte("123456\n123456:not-a-client-secret"), 0600))
	assert.Nil(t, HostedClient(slug))
}

func TestHostedTelegramIdentity(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keys := &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&key.PublicKey}}
	now := time.Now()
	verify := func(client string, change jwt.MapClaims) (HostedIdentity, error) {
		claims := jwt.MapClaims{
			"iss": TelegramIssuer, "aud": client, "sub": "stable", "nonce": "expected",
			"iat": now.Unix(), "exp": now.Add(time.Minute).Unix(),
		}
		maps.Copy(claims, change)
		raw, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
		require.NoError(t, err)
		return telegramLoginIdentity(t.Context(), keys, client, raw, "expected")
	}
	first, err := verify("123456", nil)
	require.NoError(t, err)
	assert.Regexp(t, "^[0-9a-f]{64}$", first.Subject)
	extra, err := verify("123456", jwt.MapClaims{"id": 42, "email": "untrusted@gmail.com", "email_verified": true})
	require.NoError(t, err)
	assert.Equal(t, HostedIdentity{Subject: first.Subject}, extra)
	other, err := verify("123457", nil)
	require.NoError(t, err)
	assert.NotEqual(t, first.Subject, other.Subject)
	for name, change := range map[string]jwt.MapClaims{
		"issuer": {"iss": googleIssuer}, "other bot": {"aud": "123457"}, "multiple audiences": {"aud": []string{"123456", "other"}},
		"wrong party": {"azp": "other"}, "no subject": {"sub": "", "id": 123}, "wrong nonce": {"nonce": "other"}, "no nonce": {"nonce": nil},
		"expired": {"exp": now.Add(-time.Minute).Unix()}, "stale": {"iat": now.Add(-11 * time.Minute).Unix()}, "future": {"iat": now.Add(time.Hour).Unix()},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := verify("123456", change)
			require.ErrorIs(t, err, errHostedIdentity)
		})
	}
}

func TestMicrosoftIdentity(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	now := time.Now()
	const personal = "9188040d-6c67-4c5b-b112-36a304b66dad"
	const org = "980cc320-03ce-41d6-96a9-b838b52e0484"
	keys := &microsoftKeySet{updated: now, attempted: now, keys: map[string]microsoftSigningKey{
		"shared": {microsoftIssuerTemplate, &key.PublicKey},
		"msa":    {microsoftAuthority + "/" + personal + "/v2.0", &key.PublicKey},
	}}
	verify := func(kid, tenant string, change jwt.MapClaims) (HostedIdentity, error) {
		claims := jwt.MapClaims{"iss": microsoftAuthority + "/" + tenant + "/v2.0", "tid": tenant, "ver": "2.0", "aud": "client", "nonce": "expected", "sub": "stable", "iat": now.Unix(), "exp": now.Add(time.Minute).Unix()}
		maps.Copy(claims, change)
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = kid
		raw, err := token.SignedString(key)
		require.NoError(t, err)
		return microsoftIdentity(t.Context(), keys, "client", raw, "expected")
	}
	first, err := verify("msa", personal, jwt.MapClaims{"email": "prefill@example.org", "email_verified": true})
	require.NoError(t, err)
	assert.False(t, first.Managed)
	assert.Equal(t, "prefill@example.org", first.Email)
	second, err := verify("shared", personal, jwt.MapClaims{"preferred_username": "ignore@example.org"})
	require.NoError(t, err)
	assert.Equal(t, first.Subject, second.Subject)
	assert.Empty(t, second.Email)
	other, err := verify("shared", org, nil)
	require.NoError(t, err)
	assert.NotEqual(t, first.Subject, other.Subject)
	for _, test := range []struct {
		name, kid, tenant string
		change            jwt.MapClaims
	}{
		{"tenant-specific key", "msa", org, nil},
		{"unknown key", "missing", org, nil},
		{"malformed tenant", "shared", "common", nil},
		{"issuer mismatch", "shared", org, jwt.MapClaims{"tid": personal}},
		{"issuer suffix", "shared", org, jwt.MapClaims{"iss": microsoftAuthority + "/" + org + "/v2.0/"}},
		{"different audience", "shared", org, jwt.MapClaims{"aud": "other"}},
		{"multiple audiences", "shared", org, jwt.MapClaims{"aud": []string{"client", "other"}}},
		{"authorized party", "shared", org, jwt.MapClaims{"azp": "other"}},
		{"old nonce", "shared", org, jwt.MapClaims{"nonce": "replay"}},
		{"expired", "shared", org, jwt.MapClaims{"exp": now.Add(-time.Minute).Unix()}},
		{"no expiration", "shared", org, jwt.MapClaims{"exp": nil}},
		{"future", "shared", org, jwt.MapClaims{"nbf": now.Add(time.Minute).Unix()}},
		{"stale", "shared", org, jwt.MapClaims{"iat": now.Add(-time.Hour).Unix()}},
		{"missing subject", "shared", org, jwt.MapClaims{"sub": ""}},
		{"wrong version", "shared", org, jwt.MapClaims{"ver": "1.0"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := verify(test.kid, test.tenant, test.change)
			require.ErrorIs(t, err, errHostedIdentity)
			assert.Empty(t, got)
		})
	}
}
