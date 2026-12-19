package oauth

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Hosted sign-in has fixed issuers and endpoints. A configurable OIDC
// provider must never inherit Google's email trust or identity namespace.
const googleIssuer = "https://accounts.google.com"

var errHostedIdentity = errors.New("provider identity unavailable")

type HostedIdentity struct {
	Subject string `json:"subject"`
	Email   string `json:"email,omitempty"`
	Managed bool   `json:"managed,omitempty"`
}

func HostedProvider(slug string) bool {
	return common.EmailAuthEnabled() && (slug == "oidc" || slug == "github" || slug == "microsoft")
}

// Mount credentials independently of the feature switches. Both hosts can
// be upgraded with login disabled before allowing the very first handshake.
func HostedClient(slug string) *oauth2.Config {
	if !HostedProvider(slug) || !common.SessionCookieSecure || len(common.SessionCookieTrustedURLs) != 1 || !strings.HasPrefix(common.SessionCookieTrustedURLs[0], "https://") {
		return nil
	}
	dir := os.Getenv("EMAIL_AUTH_DIR")
	if _, err := os.Stat(filepath.Join(dir, slug+".open")); err != nil {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, slug+".client"))
	id, secret, ok := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	if err != nil || !ok || id == "" || secret == "" || strings.ContainsAny(id+secret, " \r\n\t") {
		return nil
	}
	conf := &oauth2.Config{ClientID: id, ClientSecret: secret, RedirectURL: common.SessionCookieTrustedURLs[0] + "/oauth/" + slug}
	conf.Endpoint.AuthStyle = oauth2.AuthStyleInParams
	switch slug {
	case "microsoft":
		conf.Endpoint.AuthURL = microsoftAuthority + "/common/oauth2/v2.0/authorize"
		conf.Endpoint.TokenURL = microsoftAuthority + "/common/oauth2/v2.0/token"
		conf.Scopes = []string{"openid", "email"}
	case "oidc":
		conf.Endpoint.AuthURL = googleIssuer + "/o/oauth2/v2/auth"
		conf.Endpoint.TokenURL = "https://oauth2.googleapis.com/token"
		conf.Scopes = []string{"openid", "email"}
	case "github":
		conf.Endpoint.AuthURL = "https://github.com/login/oauth/authorize"
		conf.Endpoint.TokenURL = "https://github.com/login/oauth/access_token"
		conf.Scopes = []string{"user:email"}
	}
	return conf
}

func HostedAuthorizationURL(config *oauth2.Config, slug, state, verifier string) string {
	options := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier)}
	if slug == "microsoft" {
		options = append(options, oidc.Nonce(common.GenerateHMAC("microsoft-nonce:"+verifier)), oauth2.SetAuthURLParam("prompt", "select_account"))
	} else if slug == "oidc" {
		options = append(options, oidc.Nonce(common.GenerateHMAC("google-nonce:"+verifier)), oauth2.SetAuthURLParam("prompt", "select_account"))
	}
	return config.AuthCodeURL(state, options...)
}

var hostedHTTP = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var googleKeys = oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), hostedHTTP), "https://www.googleapis.com/oauth2/v3/certs")

// Do not surface response bodies, authorization codes, or tokens to logs or
// clients. The access token is local to this request and is never persisted.
func ExchangeHosted(ctx context.Context, slug, code, verifier string) (HostedIdentity, error) {
	config := HostedClient(slug)
	if config == nil || len(code) == 0 || len(code) > 4096 || len(verifier) != 43 {
		return HostedIdentity{}, errHostedIdentity
	}
	ctx, cancel := context.WithTimeout(ctx, 16*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, oauth2.HTTPClient, hostedHTTP)
	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil || !token.Valid() || !strings.EqualFold(token.Type(), "Bearer") {
		return HostedIdentity{}, errHostedIdentity
	}
	if slug == "microsoft" {
		raw, _ := token.Extra("id_token").(string)
		return microsoftIdentity(ctx, &microsoftKeys, config.ClientID, raw, common.GenerateHMAC("microsoft-nonce:"+verifier))
	}
	if slug == "oidc" {
		raw, _ := token.Extra("id_token").(string)
		return googleIdentity(ctx, googleKeys, config.ClientID, raw, common.GenerateHMAC("google-nonce:"+verifier))
	}
	var user struct {
		ID int64 `json:"id"`
	}
	if githubGet(ctx, token, "/user", &user) != nil || user.ID <= 0 {
		return HostedIdentity{}, errHostedIdentity
	}
	identity := HostedIdentity{Subject: strconv.FormatInt(user.ID, 10)}
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	// Missing email scope is not a login failure. It only disables prefill.
	if githubGet(ctx, token, "/user/emails?per_page=100", &emails) == nil {
		for _, addr := range emails {
			if addr.Primary && addr.Verified {
				identity.Email = addr.Email
				break
			}
		}
	}
	return identity, nil
}

func githubGet(ctx context.Context, token *oauth2.Token, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com"+path, nil)
	if err != nil {
		return errHostedIdentity
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	token.SetAuthHeader(req)
	res, err := hostedHTTP.Do(req)
	if err != nil {
		return errHostedIdentity
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errHostedIdentity
	}
	return common.DecodeJson(io.LimitReader(res.Body, 1<<20), dst)
}

func googleIdentity(ctx context.Context, keys oidc.KeySet, clientID, raw, nonce string) (HostedIdentity, error) {
	verifier := oidc.NewVerifier(googleIssuer, keys, &oidc.Config{ClientID: clientID, SupportedSigningAlgs: []string{oidc.RS256}})
	id, err := verifier.Verify(ctx, raw)
	if err != nil || clientID == "" || id.Subject == "" || len(id.Subject) > 255 || strings.TrimSpace(id.Subject) != id.Subject ||
		len(id.Audience) != 1 || id.Audience[0] != clientID || nonce == "" || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(nonce)) != 1 ||
		id.IssuedAt.IsZero() || id.IssuedAt.After(time.Now().Add(time.Minute)) || time.Since(id.IssuedAt) > 10*time.Minute {
		return HostedIdentity{}, errHostedIdentity
	}
	var claims struct {
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
		Domain   string `json:"hd"`
		Party    string `json:"azp"`
	}
	if id.Claims(&claims) != nil || claims.Party != "" && claims.Party != clientID {
		return HostedIdentity{}, errHostedIdentity
	}
	_, domain, ok := strings.Cut(claims.Email, "@")
	managed := ok && claims.Verified && (strings.EqualFold(domain, "gmail.com") || domain != "" && strings.EqualFold(domain, claims.Domain))
	return HostedIdentity{Subject: id.Subject, Email: claims.Email, Managed: managed}, nil
}
