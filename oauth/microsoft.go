package oauth

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	microsoftAuthority      = "https://login.microsoftonline.com"
	microsoftIssuerTemplate = microsoftAuthority + "/{tenantid}/v2.0"
)

type microsoftClaims struct {
	jwt.RegisteredClaims
	Tenant  string `json:"tid"`
	Version string `json:"ver"`
	Party   string `json:"azp"`
	Nonce   string `json:"nonce"`
	Email   string `json:"email"`
}

// The common JWKS contains both tenant-specific and shared signing keys.
// Standard OIDC key sets discard the Microsoft-specific per-key issuer.
type microsoftSigningKey struct {
	issuer string
	public *rsa.PublicKey
}

type microsoftKeySet struct {
	mu        sync.Mutex
	keys      map[string]microsoftSigningKey
	updated   time.Time
	attempted time.Time
}

var microsoftKeys microsoftKeySet

func (s *microsoftKeySet) lookup(ctx context.Context, kid string) (microsoftSigningKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if k, ok := s.keys[kid]; ok && time.Since(s.updated) < time.Hour {
		return k, nil
	}
	// Bound refreshes even when callbacks arrive with many unknown key IDs.
	if time.Since(s.attempted) < time.Minute {
		return microsoftSigningKey{}, errHostedIdentity
	}
	s.attempted = time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, microsoftAuthority+"/common/discovery/v2.0/keys", nil)
	if err != nil {
		return microsoftSigningKey{}, errHostedIdentity
	}
	res, err := hostedHTTP.Do(req)
	if err != nil {
		return microsoftSigningKey{}, errHostedIdentity
	}
	defer res.Body.Close()
	var doc struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if res.StatusCode != http.StatusOK || common.DecodeJson(io.LimitReader(res.Body, 1<<20), &doc) != nil {
		return microsoftSigningKey{}, errHostedIdentity
	}
	next := make(map[string]microsoftSigningKey)
	for _, raw := range doc.Keys {
		var meta struct {
			Issuer string `json:"issuer"`
		}
		var key jose.JSONWebKey
		if common.Unmarshal(raw, &meta) != nil || meta.Issuer == "" || common.Unmarshal(raw, &key) != nil || key.KeyID == "" || key.Use != "sig" || (key.Algorithm != "" && key.Algorithm != "RS256") {
			continue
		}
		if pub, ok := key.Key.(*rsa.PublicKey); ok && pub.N.BitLen() >= 2048 {
			next[key.KeyID] = microsoftSigningKey{issuer: meta.Issuer, public: pub}
		}
	}
	if len(next) == 0 {
		return microsoftSigningKey{}, errHostedIdentity
	}
	s.keys, s.updated = next, time.Now()
	k, ok := next[kid]
	if !ok {
		return microsoftSigningKey{}, errHostedIdentity
	}
	return k, nil
}

func microsoftIdentity(ctx context.Context, keys *microsoftKeySet, clientID, raw, nonce string) (HostedIdentity, error) {
	if clientID == "" || nonce == "" || raw == "" || len(raw) > 32768 {
		return HostedIdentity{}, errHostedIdentity
	}
	var claims microsoftClaims
	token, err := jwt.ParseWithClaims(raw, &claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		tenant, err := uuid.Parse(claims.Tenant)
		if kid == "" || len(kid) > 256 || err != nil || tenant == uuid.Nil || tenant.String() != claims.Tenant || claims.Version != "2.0" ||
			claims.Issuer != microsoftAuthority+"/"+claims.Tenant+"/v2.0" {
			return nil, errHostedIdentity
		}
		// No URL is ever obtained from an unverified header or claim.
		key, err := keys.lookup(ctx, kid)
		if err != nil || (key.issuer != microsoftIssuerTemplate && key.issuer != claims.Issuer) {
			return nil, errHostedIdentity
		}
		return key.public, nil
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithAudience(clientID), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil || !token.Valid || len(claims.Audience) != 1 || claims.Party != "" && claims.Party != clientID ||
		claims.IssuedAt == nil || time.Since(claims.IssuedAt.Time) > 10*time.Minute ||
		claims.Subject == "" || len(claims.Subject) > 255 || strings.TrimSpace(claims.Subject) != claims.Subject ||
		subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(nonce)) != 1 {
		return HostedIdentity{}, errHostedIdentity
	}
	// The email claim is an editable suggestion, never proof of ownership.
	digest := sha256.Sum256([]byte(claims.Issuer + "\x00" + claims.Subject))
	return HostedIdentity{Subject: hex.EncodeToString(digest[:]), Email: claims.Email}, nil
}
