package controller

import (
	"crypto/subtle"
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type hostedCallback struct {
	State  string `json:"state"`
	Code   string `json:"code"`
	Error  string `json:"error"`
	Intent string `json:"intent"`
}

type pendingSignup struct {
	oauth.HostedIdentity
	Affiliate string `json:"affiliate,omitempty"`
}

func rejectHosted(c *gin.Context) {
	common.SysLog(common.LogText("OAuth request denied for provider %s", c.Param("provider")))
	common.ApiErrorT(c, "OAuth failed")
}

// The popup returns only an authorization code. A signed-in opener must
// present the same live session and purpose as the security check.
func HostedCallback(c *gin.Context) {
	if !emailRequestAllowed(c) {
		return
	}
	slug := c.Param("provider")
	var input hostedCallback
	if !oauth.HostedProvider(slug) || common.DecodeJsonBody(c.Request.Body, &input) != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	state, ok := strings.CutPrefix(input.State, "v4.")
	verifier, err := c.Cookie("__Host-email-oauth-" + slug)
	if !ok || len(state) != 43 || err != nil || len(verifier) != 43 {
		rejectHosted(c)
		return
	}
	match := model.AuthFlowMatch{Purpose: model.AuthFlowPurposeOAuth, Provider: slug, Intent: input.Intent}
	var identity service.AuthIdentity
	switch input.Intent {
	case model.AuthFlowIntentBind, model.AuthFlowIntentVerify:
		identity, ok = middleware.GetSessionAuthIdentity(c)
		if !ok {
			rejectHosted(c)
			return
		}
		match.UserId, match.SessionId = identity.UserID, identity.SessionID
	case model.AuthFlowIntentLogin:
	default:
		rejectHosted(c)
		return
	}
	var payload oauthFlowPayload
	flow, err := model.ConsumeAuthFlowWithAction(state, match, func(tx *gorm.DB, flow *model.AuthFlow) error {
		if common.UnmarshalJsonStr(flow.Payload, &payload) != nil || subtle.ConstantTimeCompare([]byte(payload.BrowserHash), []byte(common.GenerateHMAC("hosted-pkce:"+verifier))) != 1 {
			return model.ErrAuthFlowInvalid
		}
		if input.Intent != model.AuthFlowIntentLogin {
			return model.ValidateAuthSessionWithTx(tx, identity)
		}
		return nil
	})
	if err != nil {
		rejectHosted(c)
		return
	}
	setEmailCookie(c, "oauth-"+slug, "", -1)
	if input.Error != "" || input.Code == "" {
		rejectHosted(c)
		return
	}
	profile, err := oauth.ExchangeHosted(c.Request.Context(), slug, input.Code, verifier)
	if err != nil {
		rejectHosted(c)
		return
	}
	if input.Intent == model.AuthFlowIntentBind {
		bindHosted(c, slug, identity, profile.Subject, payload.Authorization)
		return
	}
	account, err := model.HostedAccount(slug, profile.Subject)
	if err != nil {
		rejectHosted(c)
		return
	}
	if input.Intent == model.AuthFlowIntentVerify {
		if account == nil || account.Id != identity.UserID {
			rejectHosted(c)
			return
		}
		handleOAuthVerification(c, slug, &oauth.OAuthUser{ProviderUserID: profile.Subject}, flow)
		return
	}
	if account != nil {
		c.Set("login_method", "oauth:"+slug)
		setupLogin(account, nil, c)
		return
	}
	if !common.EmailSignupOpen() {
		common.ApiErrorT(c, "New user registration has been disabled by administrator")
		return
	}
	email, err := service.ValidateAccountEmail(profile.Email)
	if err != nil {
		profile.Email = ""
		profile.Managed = false
	} else {
		profile.Email = email
	}
	if profile.Managed {
		_, err := model.GetUniqueUserByEmail(profile.Email)
		if err == nil || errors.Is(err, model.ErrEmailAmbiguous) {
			common.ApiSuccess(c, gin.H{"action": "existing"})
			return
		}
		if !errors.Is(err, model.ErrEmailNotFound) {
			rejectHosted(c)
			return
		}
	}
	raw, err := common.Marshal(pendingSignup{HostedIdentity: profile, Affiliate: payload.AffiliateCode})
	if err != nil {
		rejectHosted(c)
		return
	}
	token, _, err := model.CreateAuthFlow(model.AuthFlowCreate{Purpose: model.HostedSignupPurpose, Provider: slug, Intent: model.EmailSignup, Payload: string(raw), ExpiresAt: time.Now().Add(oauthAuthFlowTTL)})
	if err != nil {
		rejectHosted(c)
		return
	}
	setEmailCookie(c, "signup-"+slug, token, int(oauthAuthFlowTTL.Seconds()))
	common.ApiSuccess(c, gin.H{"action": "signup", "email": profile.Email, "managed": profile.Managed, "registration": common.GenerateHMAC("signup-form:" + token)})
}

func bindHosted(c *gin.Context, slug string, identity service.AuthIdentity, subject string, proof *model.AuthFlowAuthorization) {
	success := false
	defer func() {
		recordUserSecurityAudit(c, identity.UserID, "user.binding_bind", map[string]any{"provider": slug, "success": success})
	}()
	context, err := common.Marshal(service.AccountBindingContext{Provider: slug})
	if err != nil || service.ValidateFlowAuthorization(identity, service.VerificationOperation{Scope: service.VerificationScopeAccountBind, Context: context}, proof) != nil {
		rejectHosted(c)
		return
	}
	if err := model.BindHostedIdentity(identity, slug, subject); err != nil {
		writeSecurityOperationError(c, err)
		return
	}
	success = true
	common.ApiSuccessT(c, "Binding successful", gin.H{"action": "bind"})
}

func UnlinkHosted(c *gin.Context) {
	if !emailRequestAllowed(c) {
		return
	}
	slug := c.Param("provider")
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok || !oauth.HostedProvider(slug) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	success := false
	defer func() {
		recordUserSecurityAudit(c, identity.UserID, "user.binding_unbind", map[string]any{"provider": slug, "success": success})
	}()
	context, err := common.Marshal(service.AccountUnbindingContext{Provider: slug})
	if err != nil {
		rejectHosted(c)
		return
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeAccountUnbind, Context: context}) == nil {
		return
	}
	var enabled []string
	for _, provider := range []string{"github", "oidc", "microsoft", "telegram-login"} {
		if provider != slug && oauth.HostedClient(provider) != nil {
			enabled = append(enabled, provider)
		}
	}
	if err := model.UnlinkHostedIdentity(identity, slug, enabled); err != nil {
		writeSecurityOperationError(c, err)
		return
	}
	success = true
	cacheErr := model.PublishUserAuthCache(identity.UserID)
	_, revokeErr := model.RevokeAllUserSessions(identity.UserID, "oauth_unlinked")
	if cacheErr != nil || revokeErr != nil {
		common.SysError(common.LogText("Session cleanup failed for user %d", identity.UserID))
	}
	service.ClearRefreshCookie(c)
	common.ApiSuccess(c, nil)
}

type hostedRegistration struct {
	emailAccountRequest
	Registration string `json:"registration"`
	SkipPassword bool   `json:"skip_password"`
	slug, token  string
	pending      *model.AuthFlow
	signup       pendingSignup
	ip           netip.Addr
}

func readHostedRegistration(c *gin.Context) (*hostedRegistration, bool) {
	if !emailRequestAllowed(c) {
		return nil, false
	}
	req := &hostedRegistration{slug: c.Param("provider")}
	if oauth.HostedClient(req.slug) == nil || !common.EmailSignupOpen() || common.DecodeJsonBody(c.Request.Body, req) != nil || !req.Agreed {
		common.ApiErrorT(c, "Invalid parameters")
		return nil, false
	}
	var err error
	req.Email, err = service.ValidateAccountEmail(req.Email)
	if err != nil {
		writeSecurityOperationError(c, err)
		return nil, false
	}
	req.ip, err = netip.ParseAddr(c.ClientIP())
	if err != nil {
		rejectHosted(c)
		return nil, false
	}
	req.token, err = c.Cookie("__Host-email-signup-" + req.slug)
	if err != nil || subtle.ConstantTimeCompare([]byte(req.Registration), []byte(common.GenerateHMAC("signup-form:"+req.token))) != 1 {
		rejectHosted(c)
		return nil, false
	}
	req.pending, err = model.GetAuthFlow(req.token, model.AuthFlowMatch{Purpose: model.HostedSignupPurpose, Provider: req.slug, Intent: model.EmailSignup})
	if err != nil || common.UnmarshalJsonStr(req.pending.Payload, &req.signup) != nil || req.signup.Subject == "" {
		rejectHosted(c)
		return nil, false
	}
	return req, true
}

func (req *hostedRegistration) trustedEmail() bool {
	return req.slug == "oidc" && req.signup.Managed && req.Email == req.signup.Email
}

func (req *hostedRegistration) target() model.EmailCodeTarget {
	// Do not let a regular signup code, or a pending identity in a second
	// tab, authorize this registration.
	return model.EmailCodeTarget{Intent: model.EmailSignup, Identity: model.AuthSessionIdentity{SessionID: common.GenerateHMAC("signup-mail:" + req.token)}}
}

func HostedSignupCode(c *gin.Context) {
	req, ok := readHostedRegistration(c)
	if !ok {
		return
	}
	if req.trustedEmail() {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	mail, err := service.EmailAccountMailer()
	if err != nil {
		common.ApiErrorT(c, "Please try again later.")
		return
	}
	token, err := mail.StartFor(c.Request.Context(), req.target(), req.Email, req.ip, i18n.StatedLang(c))
	if err != nil {
		auditAccountFailure("oauth_send", req.Email, req.ip)
		common.ApiErrorT(c, "Please try again later.")
		return
	}
	setEmailCookie(c, "code-"+req.slug, token, int(model.RegistrationEmailTTL.Seconds()))
	common.ApiSuccess(c, nil)
}

func CompleteHostedSignup(c *gin.Context) {
	req, ok := readHostedRegistration(c)
	if !ok {
		return
	}
	if req.SkipPassword && req.Password != "" || !req.SkipPassword && common.ValidateEmailAccountPassword(req.Password) != nil {
		common.ApiErrorT(c, "Use 15 to 128 characters.")
		return
	}
	inviter := 0
	if req.signup.Affiliate != "" {
		inviter, _ = model.GetUserIdByAffCode(req.signup.Affiliate)
	}
	var account *model.User
	create := func(tx *gorm.DB, email string) error {
		if oauth.HostedClient(req.slug) == nil {
			return model.ErrAuthFlowInvalid
		}
		var err error
		account, err = model.CreateHostedAccount(tx, req.token, req.pending, req.signup.Subject, email, req.Password, inviter)
		return err
	}
	var err error
	if req.trustedEmail() {
		err = model.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error { return create(tx, req.Email) })
	} else {
		token, _ := c.Cookie("__Host-email-code-" + req.slug)
		mail := service.RegistrationMail{Redis: common.RDB}
		err = mail.ConfirmFor(c.Request.Context(), req.target(), req.Email, req.ip, token, req.Code, create)
	}
	if errors.Is(err, model.ErrEmailAlreadyTaken) {
		_, _ = model.ConsumeAuthFlow(req.token, model.AuthFlowMatch{Purpose: model.HostedSignupPurpose, Provider: req.slug, Intent: model.EmailSignup})
		setEmailCookie(c, "signup-"+req.slug, "", -1)
		common.ApiSuccess(c, gin.H{"action": "existing"})
		return
	}
	if err != nil {
		auditAccountFailure("oauth_signup", req.Email, req.ip)
		if errors.Is(err, model.ErrAuthFlowInvalid) && !req.trustedEmail() {
			common.ApiErrorT(c, "Verification code is incorrect or has expired")
			return
		}
		rejectHosted(c)
		return
	}
	setEmailCookie(c, "signup-"+req.slug, "", -1)
	setEmailCookie(c, "code-"+req.slug, "", -1)
	account.FinishInsert(inviter)
	c.Set("new_email_account", true)
	c.Set("login_method", "oauth:"+req.slug)
	setupLogin(account, nil, c)
}
