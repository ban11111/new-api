package controller

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setupAdminUserTest promotes the enrolled operator to root and creates a
// managed common user for the administrative endpoints to act on.
func setupAdminUserTest(t *testing.T) (*model.User, service.AuthIdentity, *model.User) {
	t.Helper()
	operator, identity := setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.Model(operator).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))
	password, err := common.Password2Hash("managed-password")
	require.NoError(t, err)
	target := &model.User{Username: "managed-user", Password: password, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "managed-aff", GitHubId: "managed-github"}
	require.NoError(t, model.DB.Create(target).Error)
	return operator, identity, target
}

// adminUserRequest drives an admin user-management handler with the operator
// context that AdminAuth would have populated for a dashboard session.
func adminUserRequest(method, path, body, proof string, identity service.AuthIdentity, role int, params gin.Params, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if proof != "" {
		c.Request.Header.Set("X-Security-Proof", proof)
	}
	c.Params = params
	c.Set("id", identity.UserID)
	c.Set("username", "enrollment-user")
	c.Set("role", role)
	c.Set("session_id", identity.SessionID)
	c.Set("auth_version", identity.UserAuthVersion)
	c.Set("session_version", identity.SessionVersion)
	handler(c)
	return response
}

func TestAdminUserRiskOperationsRequireProofBeforeMutation(t *testing.T) {
	for _, test := range []struct {
		name, method, path string
		body               func(target *model.User) string
		params             func(target *model.User) gin.Params
		handler            gin.HandlerFunc
		unchanged          func(t *testing.T, target *model.User)
	}{
		{
			name: "manage disable", method: http.MethodPost, path: "/api/user/manage", handler: ManageUser,
			body: func(target *model.User) string { return fmt.Sprintf(`{"id":%d,"action":"disable"}`, target.Id) },
			unchanged: func(t *testing.T, target *model.User) {
				stored, err := model.GetUserById(target.Id, false)
				require.NoError(t, err)
				assert.Equal(t, common.UserStatusEnabled, stored.Status)
			},
		},
		{
			name: "manage promote", method: http.MethodPost, path: "/api/user/manage", handler: ManageUser,
			body: func(target *model.User) string { return fmt.Sprintf(`{"id":%d,"action":"promote"}`, target.Id) },
			unchanged: func(t *testing.T, target *model.User) {
				stored, err := model.GetUserById(target.Id, false)
				require.NoError(t, err)
				assert.Equal(t, common.RoleCommonUser, stored.Role)
			},
		},

		{
			name: "password reset", method: http.MethodPut, path: "/api/user/", handler: UpdateUser,
			body: func(target *model.User) string {
				return fmt.Sprintf(`{"id":%d,"username":"managed-user","display_name":"Managed","password":"replacement-pass"}`, target.Id)
			},
			unchanged: func(t *testing.T, target *model.User) {
				stored, err := model.GetUserById(target.Id, true)
				require.NoError(t, err)
				assert.True(t, common.ValidatePasswordAndHash("managed-password", stored.Password))
			},
		},
		{
			name: "admin permission matrix", method: http.MethodPut, path: "/api/user/", handler: UpdateUser,
			body: func(target *model.User) string {
				return fmt.Sprintf(`{"id":%d,"username":"managed-user","display_name":"Managed","admin_permissions":{}}`, target.Id)
			},
			unchanged: func(t *testing.T, target *model.User) {
				stored, err := model.GetUserById(target.Id, false)
				require.NoError(t, err)
				assert.Equal(t, "", stored.DisplayName)
			},
		},
		{
			name: "create administrator", method: http.MethodPost, path: "/api/user/", handler: CreateUser,
			body: func(*model.User) string { return `{"username":"new-admin","password":"admin-password-1","role":10}` },
			unchanged: func(t *testing.T, _ *model.User) {
				var count int64
				require.NoError(t, model.DB.Model(&model.User{}).Where("username = ?", "new-admin").Count(&count).Error)
				assert.Zero(t, count)
			},
		},
		{
			name: "passkey reset", method: http.MethodDelete, path: "/api/user/:id/reset_passkey", handler: AdminResetPasskey,
			params: func(target *model.User) gin.Params { return gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}} },
			unchanged: func(t *testing.T, target *model.User) {
				_, err := model.GetPasskeyByUserID(target.Id)
				assert.NoError(t, err)
			},
		},
		{
			name: "two-factor disable", method: http.MethodDelete, path: "/api/user/:id/2fa", handler: AdminDisable2FA,
			params: func(target *model.User) gin.Params { return gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}} },
			unchanged: func(t *testing.T, target *model.User) {
				twoFA, err := model.GetTwoFAByUserId(target.Id)
				require.NoError(t, err)
				assert.True(t, twoFA.IsEnabled)
			},
		},
		{
			name: "built-in binding clear", method: http.MethodDelete, path: "/api/user/:id/bindings/:binding_type", handler: AdminClearUserBinding,
			params: func(target *model.User) gin.Params {
				return gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}, {Key: "binding_type", Value: "github"}}
			},
			unchanged: func(t *testing.T, target *model.User) {
				stored, err := model.GetUserById(target.Id, false)
				require.NoError(t, err)
				assert.Equal(t, "managed-github", stored.GitHubId)
			},
		},
		{
			name: "custom oauth unbind", method: http.MethodDelete, path: "/api/user/:id/oauth/bindings/:provider_id", handler: UnbindCustomOAuthByAdmin,
			params: func(target *model.User) gin.Params {
				return gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}, {Key: "provider_id", Value: "7"}}
			},
			unchanged: func(t *testing.T, target *model.User) {
				bindings, err := model.GetUserOAuthBindingsByUserId(target.Id)
				require.NoError(t, err)
				assert.Len(t, bindings, 1)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, identity, target := setupAdminUserTest(t)
			require.NoError(t, model.DB.Create(&model.PasskeyCredential{UserID: target.Id, CredentialID: "managed-passkey", PublicKey: "public-key"}).Error)
			require.NoError(t, model.DB.Create(&model.TwoFA{UserId: target.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
			require.NoError(t, model.DB.Create(&model.UserOAuthBinding{UserId: target.Id, ProviderId: 7, ProviderUserId: "provider-user"}).Error)
			var body string
			if test.body != nil {
				body = test.body(target)
			}
			var params gin.Params
			if test.params != nil {
				params = test.params(target)
			}
			response := adminUserRequest(test.method, test.path, body, "", identity, common.RoleRootUser, params, test.handler)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, http.StatusForbidden, response.Code)
			assert.Equal(t, "SECURITY_PROOF_REQUIRED", result.Code)
			test.unchanged(t, target)
			var flows int64
			require.NoError(t, model.DB.Model(&model.AuthFlow{}).Count(&flows).Error)
			assert.Zero(t, flows)
		})
	}
}

// An administrator (not root) exercises the routine paths without touching the
// Casbin policy store, which the security fixture does not provision.
func TestAdminUserEditWithUnchangedPermissions(t *testing.T) {
	_, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.Model(target).Update("role", common.RoleAdminUser).Error)
	permissions := authz.Capabilities(target.Id, common.RoleAdminUser)
	require.NotEmpty(t, permissions)
	submit := func() *httptest.ResponseRecorder {
		body, err := common.Marshal(map[string]any{"id": target.Id, "username": target.Username, "display_name": "Renamed", "group": target.Group, "admin_permissions": permissions})
		require.NoError(t, err)
		return adminUserRequest(http.MethodPut, "/api/user/", string(body), "", identity, common.RoleRootUser, nil, UpdateUser)
	}
	response := submit()
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	stored, err := model.GetUserById(target.Id, false)
	require.NoError(t, err)
	assert.Equal(t, "Renamed", stored.DisplayName)
	assert.Equal(t, permissions, authz.Capabilities(target.Id, common.RoleAdminUser))
	for _, actions := range permissions {
		for key, allowed := range actions {
			actions[key] = !allowed
			assert.Contains(t, submit().Body.String(), "SECURITY_PROOF_REQUIRED")
			return
		}
	}
	t.Fatal("empty permission matrix")
}

func TestAdminUserRoutineEditsDoNotRequireProof(t *testing.T) {
	_, identity, target := setupAdminUserTest(t)
	response := adminUserRequest(http.MethodPut, "/api/user/", fmt.Sprintf(`{"id":%d,"username":"managed-user","display_name":"Renamed","group":"default"}`, target.Id), "", identity, common.RoleAdminUser, nil, UpdateUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	stored, err := model.GetUserById(target.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "Renamed", stored.DisplayName)
	assert.True(t, common.ValidatePasswordAndHash("managed-password", stored.Password))

	response = adminUserRequest(http.MethodPost, "/api/user/", `{"username":"new-member","password":"member-password-1","role":1}`, "", identity, common.RoleAdminUser, nil, CreateUser)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	var count int64
	require.NoError(t, model.DB.Model(&model.User{}).Where("username = ?", "new-member").Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestCreateUserRejectsNonStandardRole(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	for i, test := range []struct {
		name         string
		role         int
		operatorRole int
	}{
		{"between common and admin", 5, common.RoleAdminUser},
		{"negative", -1, common.RoleAdminUser},
		{"between admin and root", 99, common.RoleRootUser},
	} {
		t.Run(test.name, func(t *testing.T) {
			username := fmt.Sprintf("odd-role-%d", i)
			body := fmt.Sprintf(`{"username":%q,"password":"member-password-1","role":%d}`, username, test.role)
			response := adminUserRequest(http.MethodPost, "/api/user/", body, "", identity, test.operatorRole, nil, CreateUser)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, http.StatusOK, response.Code)
			assert.False(t, result.Success)
			assert.Empty(t, result.Code)
			var count int64
			require.NoError(t, model.DB.Model(&model.User{}).Where("username = ?", username).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestAdminUserProofIsBoundToTargetAndActionAndConsumedOnce(t *testing.T) {
	_, identity, target := setupAdminUserTest(t)
	other := &model.User{Username: "other-user", Password: target.Password, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "other-aff"}
	require.NoError(t, model.DB.Create(other).Error)
	disableTarget := service.VerificationOperation{Scope: service.VerificationScopeAdminUserManage, Context: []byte(fmt.Sprintf(`{"user_id":%d,"action":"disable"}`, target.Id))}
	proof := issueSecurityEnrollmentProof(t, identity, disableTarget, service.VerificationMethodPassword)

	for _, test := range []struct {
		name, body, code string
		params           gin.Params
		handler          gin.HandlerFunc
	}{
		{"different action", fmt.Sprintf(`{"id":%d,"action":"enable"}`, target.Id), "SECURITY_PROOF_CONTEXT_MISMATCH", nil, ManageUser},
		{"different user", fmt.Sprintf(`{"id":%d,"action":"disable"}`, other.Id), "SECURITY_PROOF_CONTEXT_MISMATCH", nil, ManageUser},
		{"different scope", "", "SECURITY_PROOF_SCOPE_MISMATCH", gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}}, AdminResetPasskey},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := adminUserRequest(http.MethodPost, "/api/user/manage", test.body, proof, identity, common.RoleRootUser, test.params, test.handler)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, http.StatusForbidden, response.Code)
			assert.Equal(t, test.code, result.Code)
		})
	}
	for _, id := range []int{target.Id, other.Id} {
		stored, err := model.GetUserById(id, false)
		require.NoError(t, err)
		assert.Equal(t, common.UserStatusEnabled, stored.Status)
	}

	response := adminUserRequest(http.MethodPost, "/api/user/manage", fmt.Sprintf(`{"id":%d,"action":"disable"}`, target.Id), proof, identity, common.RoleRootUser, nil, ManageUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	stored, err := model.GetUserById(target.Id, false)
	require.NoError(t, err)
	assert.Equal(t, common.UserStatusDisabled, stored.Status)
	var audit model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", "user.manage").Last(&audit).Error)
	require.NotNil(t, audit.Other.Op)
	verificationMethod, err := common.Marshal(audit.Other.Op.Params["verification_method"])
	require.NoError(t, err)
	assert.JSONEq(t, `"password"`, string(verificationMethod))
	targetUserID, err := common.Marshal(audit.Other.Op.Params["target_user_id"])
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprint(target.Id), string(targetUserID))
	auditJSON, err := common.Marshal(audit)
	require.NoError(t, err)
	assert.NotContains(t, string(auditJSON), proof)

	response = adminUserRequest(http.MethodPost, "/api/user/manage", fmt.Sprintf(`{"id":%d,"action":"disable"}`, target.Id), proof, identity, common.RoleRootUser, nil, ManageUser)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Equal(t, "SECURITY_PROOF_CONSUMED", result.Code)
}

func TestAdminUserBindingProofDistinguishesBuiltInAndCustomBindings(t *testing.T) {
	_, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.Create(&model.UserOAuthBinding{UserId: target.Id, ProviderId: 7, ProviderUserId: "provider-user"}).Error)
	custom := service.VerificationOperation{Scope: service.VerificationScopeAdminUserBindingClear, Context: []byte(fmt.Sprintf(`{"user_id":%d,"provider_id":7}`, target.Id))}
	proof := issueSecurityEnrollmentProof(t, identity, custom, service.VerificationMethodPassword)
	params := gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}, {Key: "binding_type", Value: "github"}}
	response := adminUserRequest(http.MethodDelete, "/api/user/:id/bindings/:binding_type", "", proof, identity, common.RoleRootUser, params, AdminClearUserBinding)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.Equal(t, "SECURITY_PROOF_CONTEXT_MISMATCH", result.Code)
	stored, err := model.GetUserById(target.Id, false)
	require.NoError(t, err)
	assert.Equal(t, "managed-github", stored.GitHubId)

	params = gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}, {Key: "provider_id", Value: "7"}}
	response = adminUserRequest(http.MethodDelete, "/api/user/:id/oauth/bindings/:provider_id", "", proof, identity, common.RoleRootUser, params, UnbindCustomOAuthByAdmin)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	bindings, err := model.GetUserOAuthBindingsByUserId(target.Id)
	require.NoError(t, err)
	assert.Empty(t, bindings)
	var audit model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", "user.binding_clear").Last(&audit).Error)
	require.NotNil(t, audit.Other.Op)
	providerID, err := common.Marshal(audit.Other.Op.Params["provider_id"])
	require.NoError(t, err)
	assert.JSONEq(t, "7", string(providerID))
}

func TestAdminUserVerificationPolicy(t *testing.T) {
	t.Run("requires an administrator", func(t *testing.T) {
		_, identity := setupSecurityEnrollmentTest(t)
		_, err := service.GetVerificationRequirements(identity, service.VerificationScopeAdminUserUpdate)
		assert.ErrorIs(t, err, service.ErrVerificationForbidden)
	})
	t.Run("falls back to the password without a second factor", func(t *testing.T) {
		_, identity, _ := setupAdminUserTest(t)
		requirements, err := service.GetVerificationRequirements(identity, service.VerificationScopeAdminUserUpdate)
		require.NoError(t, err)
		assert.Equal(t, []service.VerificationMethodOption{{Method: service.VerificationMethodPassword, Available: true}}, requirements.Methods)
	})
	t.Run("prefers an enrolled second factor", func(t *testing.T) {
		operator, identity, _ := setupAdminUserTest(t)
		require.NoError(t, model.DB.Create(&model.TwoFA{UserId: operator.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
		requirements, err := service.GetVerificationRequirements(identity, service.VerificationScopeAdminUserManage)
		require.NoError(t, err)
		assert.Equal(t, []service.VerificationMethodOption{{Method: service.VerificationMethodTwoFA, Available: true}}, requirements.Methods)
	})
	t.Run("scoped tokens cannot permanently delete users", func(t *testing.T) {
		operator, _, target := setupAdminUserTest(t)
		raw, _ := createScopedAccessToken(t, operator.Id, 0, "user:write")
		response := accessTokenRequest(newAccessTokenTestRouter(), http.MethodDelete, fmt.Sprintf("/api/user/%d", target.Id), raw, "", "")
		assert.Equal(t, http.StatusNotFound, response.Code)
		_, err := model.GetUserById(target.Id, false)
		require.NoError(t, err)
	})
	t.Run("a user:read token cannot obtain a proof", func(t *testing.T) {
		operator, _, target := setupAdminUserTest(t)
		raw, _ := createScopedAccessToken(t, operator.Id, 0, "user:read")
		response := accessTokenRequest(newAccessTokenTestRouter(), http.MethodPost, "/api/verify", raw, "", fmt.Sprintf(`{"scope":"admin.user.update","method":"password","password":"enrollment-password","context":{"user_id":%d}}`, target.Id))
		assert.Equal(t, http.StatusForbidden, response.Code)
		assert.Equal(t, "SECURITY_ACTION_FORBIDDEN", decodeSecurityEnrollmentResponse(t, response).Code)
		var flows int64
		require.NoError(t, model.DB.Model(&model.AuthFlow{}).Count(&flows).Error)
		assert.Zero(t, flows)
	})
}

func TestRestoreClosedAccount(t *testing.T) {
	root, identity, user := setupAdminUserTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.ExternalIdentityClaim{}, &model.Token{}, &model.CasbinRule{}, &model.QuotaData{}))
	require.NoError(t, authz.Init(db))
	require.NoError(t, db.Model(user).Updates(map[string]any{"email": "closed@example.org", "role": common.RoleAdminUser, "quota": 4321, "access_token": "legacy-closed"}).Error)
	require.NoError(t, db.Create(&model.Token{UserId: user.Id, Key: "closed-key", Status: common.TokenStatusEnabled}).Error)
	require.NoError(t, db.Delete(user).Error)
	_, _, err := model.StartRestore(user.Id, root.Id)
	require.Error(t, err)
	require.NoError(t, model.ClaimVerifiedEmail(db, user.Id, "closed@example.org"))
	token, _, err := model.StartRestore(user.Id, root.Id)
	require.NoError(t, err)
	params := gin.Params{{Key: "id", Value: fmt.Sprint(user.Id)}}
	admin := func(role int, body, proof string) *httptest.ResponseRecorder {
		return adminUserRequest("POST", "/api/user/:id/restore", body, proof, identity, role, params, AdminRestore)
	}
	assert.Equal(t, http.StatusForbidden, admin(common.RoleAdminUser, `{"action":"start"}`, "").Code)
	var flow model.AuthFlow
	require.NoError(t, db.Where("purpose = ?", model.RestorePurpose).First(&flow).Error)
	operation := service.VerificationOperation{Scope: service.VerificationScopeAdminUserRestore, Context: []byte(fmt.Sprintf(`{"user_id":%d,"request_id":"%s"}`, user.Id, flow.SessionId))}
	confirm := fmt.Sprintf(`{"action":"confirm","request_id":"%s"}`, flow.SessionId)
	proof := issueSecurityEnrollmentProof(t, identity, operation, service.VerificationMethodPassword)
	assert.False(t, decodeSecurityEnrollmentResponse(t, admin(common.RoleRootUser, confirm, proof)).Success)
	verify := func() bool {
		response := securityEnrollmentRequest("POST", "/api/user/restore/verify", fmt.Sprintf(`{"token":"%s"}`, token), "", service.AuthIdentity{}, VerifyRestore)
		return decodeSecurityEnrollmentResponse(t, response).Success
	}
	require.True(t, verify())
	assert.False(t, verify())
	assert.False(t, decodeSecurityEnrollmentResponse(t, admin(common.RoleRootUser, confirm, "")).Success)
	assert.False(t, decodeSecurityEnrollmentResponse(t, admin(common.RoleRootUser, confirm, proof)).Success)
	proof = issueSecurityEnrollmentProof(t, identity, operation, service.VerificationMethodPassword)
	result := decodeSecurityEnrollmentResponse(t, admin(common.RoleRootUser, confirm, proof))
	require.True(t, result.Success, result.Message)
	assert.False(t, decodeSecurityEnrollmentResponse(t, admin(common.RoleRootUser, confirm, proof)).Success)
	var restored model.User
	require.NoError(t, db.First(&restored, user.Id).Error)
	assert.Equal(t, user.PublicID, restored.PublicID)
	assert.Equal(t, 4321, restored.Quota)
	assert.Equal(t, common.RoleCommonUser, restored.Role)
	assert.Nil(t, restored.AccessToken)
	var n int64
	require.NoError(t, db.Model(&model.Token{}).Where("user_id = ?", user.Id).Count(&n).Error)
	assert.Zero(t, n)
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("action = ?", "user.restore").Count(&n).Error)
	assert.EqualValues(t, 1, n)
}

func TestClosedUserFiltersAndProbeStats(t *testing.T) {
	root, identity, closed := setupAdminUserTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.QuotaData{}))
	require.NoError(t, db.Delete(closed).Error)
	probe := model.User{Username: "probe", IsProbe: true, AffCode: "probe", Role: common.RoleCommonUser, Status: common.UserStatusDisabled}
	require.NoError(t, db.Create(&probe).Error)
	path := "/api/user/search?status=-3&keyword=" + probe.PublicID
	denied := adminUserRequest(http.MethodGet, path, "", "", identity, common.RoleAdminUser, nil, SearchUsers)
	require.Equal(t, http.StatusForbidden, denied.Code)
	assert.NotContains(t, denied.Body.String(), probe.PublicID)
	for _, tc := range []struct {
		query string
		total int
	}{
		{path, 1}, {"/api/user/search?status=-3&keyword=missing", 0}, {"/api/user/search?status=0&keyword=" + probe.PublicID, 0},
	} {
		response := adminUserRequest(http.MethodGet, tc.query, "", "", identity, common.RoleRootUser, nil, SearchUsers)
		var page struct {
			Success bool
			Data    struct {
				Total int
				Items []model.User
			}
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &page))
		require.True(t, page.Success, response.Body.String())
		require.Equal(t, tc.total, page.Data.Total)
		require.Len(t, page.Data.Items, tc.total)
		if tc.total == 1 {
			assert.Equal(t, probe.PublicID, page.Data.Items[0].PublicID)
		}
	}
	params := gin.Params{{Key: "id", Value: fmt.Sprint(probe.Id)}}
	for _, role := range []int{common.RoleAdminUser, common.RoleRootUser} {
		response := adminUserRequest(http.MethodGet, "/api/user/"+fmt.Sprint(probe.Id), "", "", identity, role, params, GetUser)
		assert.Equal(t, role == common.RoleRootUser, decodeSecurityEnrollmentResponse(t, response).Success)
	}
	_, err := model.AdjustUserQuota(probe.Id, common.RoleAdminUser, "add", 1)
	require.ErrorIs(t, err, model.ErrUserQuotaPermission)
	require.NoError(t, db.AutoMigrate(&model.UserSubscription{}))
	sub := model.UserSubscription{UserId: probe.Id, PlanId: 1}
	require.NoError(t, db.Create(&sub).Error)
	denied = adminUserRequest(http.MethodDelete, "/api/subscription/admin/user_subscriptions/"+fmt.Sprint(sub.Id), "", "", identity, common.RoleAdminUser, gin.Params{{Key: "id", Value: fmt.Sprint(sub.Id)}}, AdminDeleteUserSubscription)
	assert.False(t, decodeSecurityEnrollmentResponse(t, denied).Success)
	require.NoError(t, db.First(&sub, sub.Id).Error)

	require.NoError(t, db.Create(&[]model.QuotaData{{UserID: probe.Id, Username: probe.Username, Count: 5, CreatedAt: 10}, {UserID: root.Id, Username: root.Username, Count: 1, CreatedAt: 10}}).Error)
	stats, err := model.GetQuotaDataGroupByUser(0, 20)
	require.NoError(t, err)
	require.Len(t, stats, 1)
	assert.Equal(t, root.Username, stats[0].Username)
	users, total, err := model.GetAllUsers(&common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	assert.Equal(t, root.Id, users[0].Id)
	for _, tc := range []struct {
		status int
		want   int
	}{{-2, 1}, {-1, 1}, {0, 2}, {1, 1}, {2, 0}} {
		users, total, err = model.SearchUsers("", "", nil, &tc.status, 0, 10)
		require.NoError(t, err)
		assert.EqualValues(t, tc.want, total)
		require.Len(t, users, tc.want)
		if tc.status == -1 {
			assert.Equal(t, closed.Id, users[0].Id)
		}
	}
}

func TestProbeManagementRequiresRootAndProof(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	probe := model.User{Username: "probe", AffCode: "probe", Role: common.RoleCommonUser, Status: common.UserStatusDisabled, IsProbe: true}
	require.NoError(t, model.DB.Create(&probe).Error)
	body := fmt.Sprintf(`{"id":%d,"action":"enable"}`, probe.Id)
	op := service.VerificationOperation{Scope: service.VerificationScopeAdminUserManage, Context: []byte(fmt.Sprintf(`{"user_id":%d,"action":"enable"}`, probe.Id))}
	proof := issueSecurityEnrollmentProof(t, identity, op, service.VerificationMethodPassword)
	for _, tc := range []struct {
		role  int
		proof string
		want  bool
	}{
		{common.RoleAdminUser, proof, false},
		{common.RoleRootUser, "", false},
		{common.RoleRootUser, proof, true},
		{common.RoleRootUser, proof, false},
	} {
		response := adminUserRequest(http.MethodPost, "/api/user/manage", body, tc.proof, identity, tc.role, nil, ManageUser)
		require.Equal(t, tc.want, decodeSecurityEnrollmentResponse(t, response).Success, response.Body.String())
	}
	stored, err := model.GetUserById(probe.Id, false)
	require.NoError(t, err)
	assert.True(t, stored.IsProbe)
	assert.Equal(t, common.UserStatusEnabled, stored.Status)
	var count int64
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("action = ?", "user.manage").Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestRestoreRequiresOriginalFactor(t *testing.T) {
	for _, factor := range []string{"totp", "passkey"} {
		t.Run(factor, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			db := model.DB
			require.NoError(t, db.AutoMigrate(&model.ExternalIdentityClaim{}))
			require.NoError(t, db.Model(user).Update("email", "owner@example.org").Error)
			require.NoError(t, model.ClaimVerifiedEmail(db, user.Id, "owner@example.org"))
			var begin struct {
				FlowToken string `json:"flow_token"`
				Options   struct {
					PublicKey struct {
						Challenge string `json:"challenge"`
					} `json:"publicKey"`
				} `json:"options"`
			}
			const secret = "JBSWY3DPEHPK3PXP"
			var key *ecdsa.PrivateKey
			if factor == "passkey" {
				var err error
				key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
				require.NoError(t, err)
				proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopePasskeyRegister}, service.VerificationMethodPassword)
				start := securityEnrollmentRequest("POST", "/api/user/passkey/register/begin", "", proof, identity, PasskeyRegisterBegin)
				require.NoError(t, common.Unmarshal(decodeSecurityEnrollmentResponse(t, start).Data, &begin))
				body, err := common.Marshal(passkeyFinishRequest{FlowToken: begin.FlowToken, Credential: securityPasskeyResponse(t, key, begin.Options.PublicKey.Challenge, true, 0)})
				require.NoError(t, err)
				finish := securityEnrollmentRequest("POST", "/api/user/passkey/register/finish", string(body), "", identity, PasskeyRegisterFinish)
				require.True(t, decodeSecurityEnrollmentResponse(t, finish).Success)
			} else {
				require.NoError(t, db.Create(&model.TwoFA{UserId: user.Id, Secret: secret, IsEnabled: true}).Error)
			}
			require.NoError(t, db.Delete(user).Error)
			token, _, err := model.StartRestore(user.Id, 999)
			require.NoError(t, err)
			verify := func(req restoreVerification) securityEnrollmentResponse {
				req.Token = token
				body, e := common.Marshal(req)
				require.NoError(t, e)
				response := securityEnrollmentRequest("POST", "/api/user/restore/verify", string(body), "", service.AuthIdentity{}, VerifyRestore)
				return decodeSecurityEnrollmentResponse(t, response)
			}
			missing := verify(restoreVerification{})
			var count int64
			require.NoError(t, model.VerifiedRestore(db, user.Id, 999).Model(&model.AuthFlow{}).Count(&count).Error)
			require.Zero(t, count)
			var req restoreVerification
			if factor == "passkey" {
				require.JSONEq(t, `{"passkey":true}`, string(missing.Data))
				req.Passkey = true
				options := verify(req)
				require.True(t, options.Success, options.Message)
				require.NoError(t, common.Unmarshal(options.Data, &begin))
				req.FlowToken = begin.FlowToken
				req.Credential = securityPasskeyResponse(t, key, begin.Options.PublicKey.Challenge, false, 1)
			} else {
				require.False(t, missing.Success)
				req.Code, err = totp.GenerateCode(secret, time.Now())
				require.NoError(t, err)
			}
			verified := verify(req)
			require.True(t, verified.Success, verified.Message)
			assert.JSONEq(t, `{"verified":true}`, string(verified.Data))
			assert.False(t, verify(req).Success)
			require.NoError(t, db.Model(&model.AuthFlow{}).Where("purpose = ?", model.RestorePurpose).Update("expires_at", time.Now().Add(-time.Minute)).Error)
			require.NoError(t, model.VerifiedRestore(db, user.Id, 999).Model(&model.AuthFlow{}).Count(&count).Error)
			assert.Zero(t, count)
			assert.ErrorIs(t, db.First(&model.User{}, user.Id).Error, gorm.ErrRecordNotFound)
		})
	}
}

func TestUserPageCommerceLabels(t *testing.T) {
	t.Setenv("STARLACE_COMMERCE", "true")
	t.Setenv("STARLACE_COMMERCE_FLAG", "")
	kind, dsn := "sqlite", os.Getenv("AUDIT_POSTGRES_DSN")
	if dsn != "" {
		kind = "postgres"
	}
	db, _ := newAuditTestDatabase(t, kind, dsn)
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.CommerceAccount{}))
	for i, role := range []int{1, 1, 1, 10} {
		name := fmt.Sprintf("label%d", i)
		require.NoError(t, db.Create(&model.User{Id: i + 1, Username: name, AffCode: name, Role: role, Status: 1}).Error)
	}
	require.NoError(t, db.Create(&[]model.CommerceAccount{{UserID: 2, Partner: true, SettledFen: 123}, {UserID: 3, Corporate: true}, {UserID: 4, Partner: true, Corporate: true}}).Error)
	for _, tc := range []struct {
		role    int
		path    string
		handler gin.HandlerFunc
		count   int
	}{
		{common.RoleRootUser, "/api/user/", GetAllUsers, 4},
		{common.RoleAdminUser, "/api/user/search?keyword=label", SearchUsers, 4},
		{common.RoleRootUser, "/api/user/search?keyword=label3", SearchUsers, 1},
	} {
		resp := adminUserRequest(http.MethodGet, tc.path, "", "", service.AuthIdentity{}, tc.role, nil, tc.handler)
		var result struct {
			Success bool
			Data    struct {
				Items []struct {
					ID                 int
					Partner, Corporate bool
				}
			}
		}
		require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &result))
		require.True(t, result.Success)
		require.Len(t, result.Data.Items, tc.count)
		require.NotContains(t, resp.Body.String(), "settled_fen")
		for _, item := range result.Data.Items {
			both := item.ID == 4 && tc.role == common.RoleRootUser
			assert.Equal(t, item.ID == 2 || both, item.Partner)
			assert.Equal(t, item.ID == 3 || both, item.Corporate)
		}
	}
}
