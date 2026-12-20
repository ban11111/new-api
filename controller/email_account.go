package controller

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type emailAccountRequest struct {
	Email        string `json:"email"`
	Password     string `json:"password"`
	Code         string `json:"code"`
	SecondFactor string `json:"second_factor"`
	Affiliate    string `json:"aff_code"`
	Agreed       bool   `json:"agreed"`
}

// These are browser-only routes. Trust the configured HTTPS origin, never
// X-Forwarded-Host or an arbitrary Host header.
func emailRequestAllowed(c *gin.Context) bool {
	setAuthNoStore(c)
	origins := c.Request.Header.Values("Origin")
	if common.EmailAuthEnabled() && common.SessionCookieSecure && c.ContentType() == "application/json" && len(origins) == 1 && strings.HasPrefix(origins[0], "https://") {
		for _, trusted := range common.SessionCookieTrustedURLs {
			if subtle.ConstantTimeCompare([]byte(trusted), []byte(origins[0])) == 1 {
				return true
			}
		}
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "message": "Invalid parameters"})
	return false
}

func readEmailRequest(c *gin.Context) (emailAccountRequest, model.EmailCodeTarget, netip.Addr, bool) {
	var input emailAccountRequest
	target := model.EmailCodeTarget{Intent: c.Param("intent")}
	ip, err := netip.ParseAddr(c.ClientIP())
	if !emailRequestAllowed(c) {
		return input, target, ip, false
	}
	if err != nil || !common.PasswordLoginEnabled || common.DecodeJsonBody(c.Request.Body, &input) != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return input, target, ip, false
	}
	email, err := service.ValidateAccountEmail(input.Email)
	if err != nil {
		writeSecurityOperationError(c, err)
		return input, target, ip, false
	}
	input.Email = email
	switch target.Intent {
	case model.EmailSignup:
		if !common.EmailSignupOpen() {
			common.ApiErrorT(c, "New user registration has been disabled by administrator")
			return input, target, ip, false
		}
		legal := system_setting.GetLegalSettings()
		if !input.Agreed && (legal.UserAgreement != "" || legal.PrivacyPolicy != "") {
			common.ApiErrorT(c, "Please agree to the legal terms first")
			return input, target, ip, false
		}
	case model.EmailPassword:
		target = model.EmailRecoveryTarget(email)
	default:
		common.ApiErrorT(c, "Invalid parameters")
		return input, target, ip, false
	}
	return input, target, ip, true
}

func setEmailCookie(c *gin.Context, intent, token string, age int) {
	http.SetCookie(c.Writer, &http.Cookie{Name: "__Host-email-" + intent, Value: token, Path: "/", MaxAge: age, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

// Keep failures correlatable across nodes without logging the mailbox, the
// browser cookie, the challenge or any password material.
func auditAccountFailure(action, identifier string, ip netip.Addr) {
	subject := common.GenerateHMAC("email-audit:" + strings.ToLower(strings.TrimSpace(identifier)))[:20]
	common.SysLog(common.LogText("Account action %s denied for subject %s from %s", action, subject, ip.String()))
}

func writeCodeSendError(c *gin.Context, err error) {
	if errors.Is(err, service.ErrMailCapacityExhausted) {
		common.ApiErrorT(c, "We can’t send a verification code right now. Please try again later.")
		return
	}
	common.ApiErrorT(c, "Please try again later.")
}

func SendAccountCode(c *gin.Context) {
	input, target, ip, ok := readEmailRequest(c)
	if !ok {
		return
	}
	mail, err := service.EmailAccountMailer()
	if err != nil {
		common.ApiErrorT(c, "Please try again later.")
		return
	}
	token, err := mail.StartFor(c.Request.Context(), target, input.Email, ip, i18n.StatedLang(c))
	if err != nil {
		auditAccountFailure(target.Intent+"_send", input.Email, ip)
		writeCodeSendError(c, err)
		return
	}
	setEmailCookie(c, target.Intent, token, int(model.RegistrationEmailTTL.Seconds()))
	common.ApiSuccess(c, nil)
}

func ConfirmEmailAccount(c *gin.Context) {
	input, target, ip, ok := readEmailRequest(c)
	if !ok {
		return
	}
	token, err := c.Cookie("__Host-email-" + target.Intent)
	if err != nil || token == "" {
		common.ApiErrorT(c, "Verification code is incorrect or has expired")
		return
	}
	if common.ValidateEmailAccountPassword(input.Password) != nil {
		common.ApiErrorT(c, common.EmailPasswordLengthMessage)
		return
	}
	var account *model.User
	var inviter int
	if target.Intent == model.EmailSignup && input.Affiliate != "" {
		inviter, _ = model.GetUserIdByAffCode(input.Affiliate)
	}
	mail := service.RegistrationMail{Redis: common.RDB}
	err = mail.ConfirmFor(c.Request.Context(), target, input.Email, ip, token, input.Code, func(tx *gorm.DB, email string) error {
		if target.Intent == model.EmailSignup {
			if !common.EmailSignupOpen() {
				return model.ErrAuthFlowInvalid
			}
			var createErr error
			account, createErr = model.CreateEmailAccount(tx, email, input.Password, inviter)
			return createErr
		}
		return model.ResetVerifiedPassword(tx, target.Identity.UserID, input.Password, func() error {
			if input.SecondFactor == "" {
				return model.ErrRecoveryFactor
			}
			factor, err := model.GetTwoFAByUserId(target.Identity.UserID)
			if err != nil {
				return err
			}
			return service.VerifyTwoFactorCode(factor, input.SecondFactor)
		})
	})
	if err != nil {
		auditAccountFailure(target.Intent+"_confirm", input.Email, ip)
	}
	switch {
	case errors.Is(err, model.ErrRecoveryFactor):
		c.JSON(http.StatusOK, gin.H{"success": false, "code": "RECOVERY_FACTOR_REQUIRED", "message": "Two-factor verification is required."})
		return
	case errors.Is(err, model.ErrEmailAlreadyTaken):
		common.ApiErrorT(c, "Email address is already in use")
		return
	case err != nil:
		common.ApiErrorT(c, "Verification code is incorrect or has expired")
		return
	}
	setEmailCookie(c, target.Intent, "", -1)
	if target.Intent == model.EmailSignup {
		account.FinishInsert(inviter)
		c.Set("new_email_account", true)
		c.Set("login_method", "email_signup")
		setupLogin(account, nil, c)
		return
	}
	// Recovery deliberately ends on the login form. The new auth version
	// already fences old sessions, including on the other node.
	common.SysLog(common.LogText("Password reset completed for user %d", target.Identity.UserID))
	cacheErr := model.PublishUserAuthCache(target.Identity.UserID)
	_, revokeErr := model.RevokeAllUserSessions(target.Identity.UserID, "password_reset")
	if cacheErr != nil || revokeErr != nil {
		common.SysError(common.LogText("Password reset session cleanup failed for user %d", target.Identity.UserID))
		common.ApiErrorT(c, "Please try again later.")
		return
	}
	common.ApiSuccess(c, nil)
}
