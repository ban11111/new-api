package controller

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	passkeysvc "github.com/QuantumNous/new-api/service/passkey"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/go-webauthn/webauthn/protocol"
	webauthn "github.com/go-webauthn/webauthn/webauthn"
	"gorm.io/gorm"
)

func restoreOperator(c *gin.Context) (int, model.AuthSessionIdentity) {
	id, err := strconv.Atoi(c.Param("id"))
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if err != nil || id <= 0 || !ok || c.GetInt("role") != common.RoleRootUser || identity.UserID == id {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "message": "Permission denied"})
		return 0, identity
	}
	return id, identity
}

func AdminRestoreStatus(c *gin.Context) {
	id, identity := restoreOperator(c)
	if id == 0 {
		return
	}
	var flow model.AuthFlow
	err := model.VerifiedRestore(model.DB, id, identity.UserID).First(&flow).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiErrorT(c, "Please try again later.")
		return
	}
	common.ApiSuccess(c, gin.H{"request_id": flow.SessionId})
}

func AdminRestore(c *gin.Context) {
	id, identity := restoreOperator(c)
	if id == 0 {
		return
	}
	var request struct {
		Action    string `json:"action"`
		RequestID string `json:"request_id"`
	}
	if common.DecodeJson(c.Request.Body, &request) != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	switch request.Action {
	case "start":
		token, user, err := model.StartRestore(id, identity.UserID)
		if err != nil {
			common.ApiErrorT(c, "Check the verified email or retry in a minute.")
			return
		}
		lang := user.GetSetting().Language
		err = common.SendEmail(i18n.Translate(lang, i18n.MsgRestoreSubject), user.Email, i18n.Translate(lang, i18n.MsgRestoreBody, map[string]any{"Code": token}))
		if err != nil {
			common.ApiErrorT(c, "Please try again later.")
			return
		}
		recordManageAuditFor(c, id, "user.restore_request", nil)
	case "confirm":
		auth := requireAdminUserProof(c, service.VerificationScopeAdminUserRestore, service.RestoreContext{UserID: id, RequestID: request.RequestID})
		if auth == nil {
			return
		}
		if err := model.RestoreAccount(identity, id, request.RequestID, authz.ClearUserAuthorizationInTx); err != nil {
			writeSecurityOperationError(c, err)
			return
		}
		recordManageAuditFor(c, id, "user.restore", map[string]any{"verification_method": auth.Method})
		if err := authz.ReloadPolicy(); err != nil {
			common.ApiErrorT(c, "Please try again later.")
			return
		}
	default:
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	common.ApiSuccess(c, nil)
}

type restoreVerification struct {
	Token   string `json:"token"`
	Code    string `json:"code"`
	Passkey bool   `json:"passkey"`
	RPID    string `json:"rp_id"`
	passkeyFinishRequest
}

// A successful mailbox challenge only authorizes a later root confirmation.
// It cannot create a login session or change the account.
func VerifyRestore(c *gin.Context) {
	var req restoreVerification
	if common.DecodeJson(c.Request.Body, &req) != nil || len(req.Token) != 43 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	match := model.AuthFlowMatch{Purpose: model.RestorePurpose}
	flow, err := model.GetAuthFlow(req.Token, match)
	if err != nil {
		writeSecurityOperationError(c, model.ErrAuthFlowInvalid)
		return
	}
	user, err := model.RestoreTarget(model.DB, flow.UserId)
	if err != nil || user.RestoreBinding() != flow.Payload {
		writeSecurityOperationError(c, model.ErrAuthFlowInvalid)
		return
	}
	twoFA, err := model.GetTwoFAByUserId(user.Id)
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}
	method := "email"
	if twoFA != nil && twoFA.IsEnabled {
		if err = service.VerifyTwoFactorCode(twoFA, req.Code); err != nil {
			writeSecurityOperationError(c, err)
			return
		}
		method = "2fa"
	} else {
		credential, e := model.GetPasskeyByUserID(user.Id)
		if e != nil && !errors.Is(e, model.ErrPasskeyNotFound) {
			writeSecurityOperationError(c, e)
			return
		}
		if credential != nil {
			if !req.Passkey {
				common.ApiSuccess(c, gin.H{"passkey": true})
				return
			}
			if !system_setting.PasskeySettingsSnapshot().Enabled {
				common.ApiErrorT(c, "Passkey authentication is disabled.")
				return
			}
			if !verifyRestorePasskey(c, user, flow, credential, req) {
				return
			}
			method = "passkey"
		}
	}
	_, err = model.ConsumeAuthFlowWithAction(req.Token, match, func(tx *gorm.DB, claimed *model.AuthFlow) error {
		if claimed.Payload != user.RestoreBinding() {
			return model.ErrAuthFlowInvalid
		}
		return tx.Model(claimed).Update("intent", "verified").Error
	})
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}
	recordUserSecurityAudit(c, user.Id, "user.restore_verified", map[string]any{"verification_method": method, "success": true})
	common.ApiSuccess(c, gin.H{"verified": true})
}

func verifyRestorePasskey(c *gin.Context, user *model.User, flow *model.AuthFlow, credential *model.PasskeyCredential, req restoreVerification) bool {
	const purpose = model.RestorePasskeyPurpose
	owner := passkeysvc.NewWebAuthnUser(user, credential)
	identity := model.AuthSessionIdentity{UserID: user.Id, UserAuthVersion: user.AuthVersion}
	if req.FlowToken == "" {
		rp := ""
		if credential.RPID != nil {
			rp = *credential.RPID
		}
		wa, ids, err := passkeysvc.BuildLoginWebAuthn(c.Request, req.RPID, rp)
		if err != nil {
			writeSecurityOperationError(c, err)
			return false
		}
		options, data, err := wa.BeginLogin(owner, webauthn.WithUserVerification(protocol.VerificationRequired))
		if err != nil {
			writeSecurityOperationError(c, err)
			return false
		}
		token, expires, err := passkeysvc.CreateSessionDataFlow(purpose, passkeysvc.FlowSecurity{AuthSessionIdentity: identity, LoginFlowID: flow.Id, LoginExpiresAt: flow.ExpiresAt.Unix()}, data)
		if err != nil {
			writeSecurityOperationError(c, err)
			return false
		}
		common.ApiSuccess(c, gin.H{"flow_token": token, "options": options, "rp_ids": ids, "expires_at": expires})
		return false
	}
	data, security, err := passkeysvc.PopSessionDataFlow(req.FlowToken, purpose, identity)
	if err != nil || security.LoginFlowID != flow.Id {
		writeSecurityOperationError(c, model.ErrAuthFlowInvalid)
		return false
	}
	assertion, err := protocol.ParseCredentialRequestResponseBytes(req.Credential)
	if err != nil {
		writeSecurityOperationError(c, model.ErrAuthFlowInvalid)
		return false
	}
	wa, err := passkeysvc.BuildWebAuthnForRPID(c.Request, data.RelyingPartyID)
	if err != nil {
		writeSecurityOperationError(c, err)
		return false
	}
	assertion.Response.UserHandle = owner.NormalizeHandle(assertion.Response.UserHandle)
	validated, err := wa.ValidateLogin(owner, *data, assertion)
	if err != nil || model.UpdatePasskeyAssertionState(user.Id, validated, time.Now(), data.RelyingPartyID) != nil {
		writeSecurityOperationError(c, model.ErrAuthFlowInvalid)
		return false
	}
	return true
}
