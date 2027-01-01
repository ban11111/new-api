package router

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// accessTokenExemptRoutes are /api routes that never reach dashboard
// authentication, so a personal access token has no rule to satisfy there.
var accessTokenExemptRoutes = []string{
	// Anonymous pages and setup.
	"GET /api/setup",
	"POST /api/setup",
	"GET /api/status",
	"GET /api/uptime/status",
	"GET /api/notice",
	"GET /api/user-agreement",
	"GET /api/privacy-policy",
	"GET /api/about",
	"GET /api/home_page_content",
	"GET /api/ratio_config",
	"GET /api/user/groups",
	"GET /api/invitation/check",

	// Anonymous account entry points.
	"GET /api/verification",
	"GET /api/reset_password",
	"POST /api/user/reset",
	"POST /api/user/register",
	"POST /api/user/email/:intent/code",
	"POST /api/user/email/:intent/confirm",
	"GET /api/user/login/encryption-key",
	"POST /api/user/login",
	"POST /api/user/login/2fa",
	"POST /api/user/login/verify",
	"POST /api/user/restore/verify",
	"POST /api/user/login/passkey/begin",
	"POST /api/user/login/passkey/finish",
	"POST /api/user/passkey/login/begin",
	"POST /api/user/passkey/login/finish",
	"POST /api/oauth/:provider/code",
	"POST /api/oauth/:provider/complete",
	"GET /api/oauth/wechat",
	"GET /api/oauth/telegram/login",
	"GET /api/oauth/telegram/bind/:flow_token",

	// Browser session cookie endpoints.
	"POST /api/user/auth/refresh",
	"POST /api/user/auth/logout",

	// Payment callbacks.
	"POST /api/stripe/webhook",
	"POST /api/stripe/fde-webhook",
	"POST /api/creem/webhook",
	"POST /api/waffo/webhook",
	"POST /api/waffo-pancake/webhook/:env",
	"GET /api/user/epay/notify",
	"POST /api/user/epay/notify",
	"GET /api/subscription/epay/notify",
	"POST /api/subscription/epay/notify",
	"GET /api/subscription/epay/return",
	"POST /api/subscription/epay/return",

	// API key authentication (TokenAuthReadOnly).
	"GET /api/usage/token/",
	"GET /api/log/token",
}

// accessTokenHelperRoutes are declared through handlePermissionRoute outside
// channelPermissionRoutes.
var accessTokenHelperRoutes = map[string]authz.Permission{
	"GET /api/upstream/candidates":         authz.ChannelRead,
	"GET /api/upstream/candidates/history": authz.ChannelRead,
	"POST /api/upstream/candidates":        authz.ChannelWrite,
	"POST /api/upstream/candidates/import": authz.ChannelWrite,
	"POST /api/upstream/candidates/test":   authz.ChannelOperate,
	"GET /api/upstream":                    authz.ChannelRead,
	"POST /api/upstream/sync":              authz.ChannelOperate,
	"POST /api/upstream/review":            authz.ChannelWrite,
	"GET /api/task_plugin_options":         authz.TaskPluginBind,
	"GET /api/audit":                       authz.AuditRead,
}

func newAccessTokenScopeTestEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	// A permission route that is also in the static table panics here.
	require.NotPanics(t, func() {
		SetApiRouter(engine)
		SetDashboardRouter(engine)
		SetRelayRouter(engine)
		SetTaskPluginProtocolRouter(engine)
		SetVideoRouter(engine)
		SetTaskRouter(engine)
	})
	return engine
}

func TestSessionRefreshAndOtherCriticalRequestsDoNotLockOutLogin(t *testing.T) {
	oldEnabled, oldCount, oldDuration := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration
	oldRedis, oldClient, oldSecure := common.RedisEnabled, common.RDB, common.SessionCookieSecure
	t.Cleanup(func() {
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = oldEnabled, oldCount, oldDuration
		common.RedisEnabled, common.RDB, common.SessionCookieSecure = oldRedis, oldClient, oldSecure
	})
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 1, 1200
	common.SessionCookieSecure = true
	t.Setenv("SESSION_REFRESH_RATE_LIMIT", "2")
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	common.RedisEnabled, common.RDB = true, client
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	SetApiRouter(engine)
	post := func(path, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "https://gateway.example/api/user/"+path, strings.NewReader("{}"))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		engine.ServeHTTP(resp, req)
		return resp
	}
	const origin = "https://gateway.example"
	require.Equal(t, http.StatusForbidden, post("auth/refresh", "https://untrusted.example").Code)
	for range 2 {
		require.Equal(t, http.StatusUnauthorized, post("auth/refresh", origin).Code)
	}
	limited := post("auth/refresh", origin)
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
	assert.Equal(t, "60", limited.Header().Get("Retry-After"))
	assert.Equal(t, http.StatusOK, post("auth/logout", origin).Code)
	login := post("login", origin)
	require.Equal(t, http.StatusOK, login.Code)
	assert.Contains(t, login.Body.String(), `"success":false`)
	for _, path := range []string{"login", "login/2fa", "login/verify", "login/passkey/begin", "passkey/login/begin", "login/passkey/finish", "passkey/login/finish"} {
		resp := post(path, origin)
		assert.Equal(t, http.StatusTooManyRequests, resp.Code, path)
		assert.Equal(t, "1200", resp.Header().Get("Retry-After"), path)
	}
	server.FastForward(time.Minute)
	assert.Equal(t, http.StatusUnauthorized, post("auth/refresh", origin).Code)
	assert.Equal(t, http.StatusTooManyRequests, post("login", origin).Code)
}

func TestAccessTokenRouteRulesCoverEveryDashboardRoute(t *testing.T) {
	engine := newAccessTokenScopeTestEngine(t)
	exempt := map[string]bool{}
	for _, key := range accessTokenExemptRoutes {
		exempt[key] = true
	}
	registered := map[string]bool{}
	panel := map[string]bool{}
	for _, route := range engine.Routes() {
		if !strings.HasPrefix(route.Path, "/api/") && !strings.HasPrefix(route.Path, "/pg/") {
			continue
		}
		key := route.Method + " " + route.Path
		registered[key] = true
		if !exempt[key] {
			panel[key] = true
		}
	}
	for _, key := range accessTokenExemptRoutes {
		assert.True(t, registered[key], "exempt route %s is no longer registered", key)
	}

	declared := map[string]int{}
	for _, key := range middleware.AccessTokenRouteRuleKeys() {
		declared[key]++
	}
	for key := range panel {
		assert.Equal(t, 1, declared[key], "panel route %s must be declared exactly once", key)
	}
	for key := range declared {
		assert.True(t, panel[key], "declared route %s is not a registered panel route", key)
	}

	permissionRoutes := map[string]authz.Permission{}
	for _, route := range channelPermissionRoutes {
		permissionRoutes[route.method+" "+joinPaths("/api/channel", route.path)] = route.permission
	}
	for key, permission := range accessTokenHelperRoutes {
		permissionRoutes[key] = permission
	}
	for key, permission := range permissionRoutes {
		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, key)
		assert.Equal(t, "scope", rule.Kind(), key)
		assert.Equal(t, service.AccessTokenScopeOf(permission), rule.Scope(), key)
	}
}

func TestDashboardRoutesRequireRoleAndScope(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}, &model.PerfMetric{}, &model.CasbinRule{}, &model.AuthzRole{}))
	common.IsMasterNode = true
	require.NoError(t, authz.Init(model.DB))
	common.IsMasterNode = false
	require.NoError(t, model.DB.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.Channel{}))
	require.NoError(t, model.DB.Create(&model.Vendor{Name: "fixture-vendor"}).Error)
	require.NoError(t, model.DB.Create(&model.Model{ModelName: "fixture-model", VendorID: 1}).Error)
	_, err := service.NormalizeAccessTokenScopes(1, common.RoleAdminUser, []string{"model:write"})
	require.ErrorIs(t, err, service.ErrAccessTokenScopeForbidden)
	_, err = service.NormalizeAccessTokenScopes(1, common.RoleRootUser, []string{"model:write"})
	require.NoError(t, err)
	engine := gin.New()
	SetApiRouter(engine)
	for _, tc := range []struct {
		name, method, path, scope string
		role, want                int
	}{
		{"inv-guest", http.MethodGet, "/api/user/topup/1/invoice/pdf", "", 0, http.StatusUnauthorized},
		{"inv-read", http.MethodGet, "/api/user/topup/1/invoice/pdf", "wallet:read", common.RoleCommonUser, http.StatusForbidden},
		{"inv-edit", http.MethodPost, "/api/user/topup/invoice/name-requests/1/decision", "billing:write", common.RoleAdminUser, http.StatusForbidden},
		{"guest", http.MethodGet, "/api/data/perf-metrics/summary", "", 0, http.StatusUnauthorized},
		{"member", http.MethodGet, "/api/data/perf-metrics/summary", "log:read", common.RoleCommonUser, http.StatusForbidden},
		{"admin-profile", http.MethodGet, "/api/data/perf-metrics/summary", "profile:read", common.RoleAdminUser, http.StatusForbidden},
		{"admin-log", http.MethodGet, "/api/data/perf-metrics/summary", "log:read", common.RoleAdminUser, http.StatusOK},
		{"ch-read", http.MethodGet, "/api/channel/default_base_urls", "channel:read", common.RoleAdminUser, http.StatusOK},
		{"ch-edit", http.MethodPut, "/api/channel/", "channel:write", common.RoleAdminUser, http.StatusForbidden},
		{"ch-test", http.MethodGet, "/api/channel/test/1", "channel:operate", common.RoleAdminUser, http.StatusForbidden},
		{"ch-usage", http.MethodGet, "/api/channel/1/codex/usage", "channel:operate", common.RoleAdminUser, http.StatusForbidden},
		{"ch-root", http.MethodPut, "/api/channel/", "channel:write", common.RoleRootUser, http.StatusOK},
		{"model-read", http.MethodGet, "/api/models/1", "model:read", common.RoleAdminUser, http.StatusOK},
		{"vendor-read", http.MethodGet, "/api/vendors/1", "model:read", common.RoleAdminUser, http.StatusOK},
		{"model-edit", http.MethodPut, "/api/models/?status_only=true", "model:write", common.RoleAdminUser, http.StatusForbidden},
		{"model-sync", http.MethodPost, "/api/models/sync_upstream", "model:write", common.RoleAdminUser, http.StatusForbidden},
		{"model-delete", http.MethodPost, "/api/models/delete", "model:write", common.RoleAdminUser, http.StatusForbidden},
		{"vendor-create", http.MethodPost, "/api/vendors/", "model:write", common.RoleAdminUser, http.StatusForbidden},
		{"vendor-merge", http.MethodPost, "/api/vendors/operations", "model:write", common.RoleAdminUser, http.StatusForbidden},
		{"vendor-delete", http.MethodDelete, "/api/vendors/1", "model:write", common.RoleAdminUser, http.StatusForbidden},
		{"model-root", http.MethodPut, "/api/models/", "model:write", common.RoleRootUser, http.StatusOK},
		{"vendor-root", http.MethodPost, "/api/vendors/", "model:write", common.RoleRootUser, http.StatusBadRequest},
		{"cfg-admin", http.MethodGet, "/api/system-info/runtime", "option:read", common.RoleAdminUser, http.StatusForbidden},
		{"cfg-ops", http.MethodGet, "/api/system-info/runtime", "ops:read", common.RoleRootUser, http.StatusForbidden},
		{"cfg-read", http.MethodGet, "/api/system-info/runtime", "option:read", common.RoleRootUser, http.StatusOK},
		{"cfg-edit", http.MethodPut, "/api/system-info/runtime", "option:write", common.RoleRootUser, http.StatusForbidden},
		{"group-guest", http.MethodPatch, "/api/option/group", "", 0, http.StatusUnauthorized},
		{"group-admin", http.MethodPatch, "/api/option/group", "option:write", common.RoleAdminUser, http.StatusForbidden},
		{"group-reader", http.MethodPatch, "/api/option/group", "option:read", common.RoleRootUser, http.StatusForbidden},
		// A permitted request reaches the handler, which rejects the empty payload.
		{"group-writer", http.MethodPatch, "/api/option/group", "option:write", common.RoleRootUser, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.role != 0 {
				user := model.User{Username: tc.name, AffCode: tc.name, Role: tc.role, Group: "default", Status: common.UserStatusEnabled}
				require.NoError(t, model.DB.Create(&user).Error)
				suffix, err := common.GenerateRandomCharsKey(43)
				require.NoError(t, err)
				raw := model.AccessTokenPrefix + suffix
				token := model.UserAccessToken{Name: tc.name, TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
				require.NoError(t, token.SetScopes([]string{tc.scope}))
				require.NoError(t, model.CreateUserAccessToken(user.Id, &token, service.AccessTokenMaxPerUser))
				req.Header.Set("Authorization", "Bearer "+raw)
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			assert.Equal(t, tc.want, recorder.Code)
			if tc.name == "model-read" {
				assert.Contains(t, recorder.Body.String(), "fixture-model")
			}
			if tc.name == "vendor-read" {
				assert.Contains(t, recorder.Body.String(), "fixture-vendor")
			}
			if tc.method == http.MethodGet {
				assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
			}
		})
	}
}

func TestAccessTokenCatalogCoversEveryPermission(t *testing.T) {
	catalog := service.AccessTokenCatalog(1, common.RoleRootUser)
	scopes := map[string]bool{}
	resources := map[string]int{}
	for _, group := range catalog {
		for _, resource := range group.Resources {
			resources[resource.Resource]++
			for _, action := range resource.Actions {
				scopes[resource.Resource+":"+action.Action] = true
			}
		}
	}
	for _, permission := range authz.AllPermissions() {
		assert.True(t, scopes[service.AccessTokenScopeOf(permission)], "root catalog lacks %s", service.AccessTokenScopeOf(permission))
	}
	for resource, count := range resources {
		assert.Equal(t, 1, count, "resource %s appears in more than one catalog entry", resource)
	}
}

func TestAccessTokenVerificationScopesAreAllListed(t *testing.T) {
	files, err := filepath.Glob("../service/*.go")
	require.NoError(t, err)
	fileSet := token.NewFileSet()
	var scopes []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fileSet, file, nil, 0)
		require.NoError(t, err)
		for _, declaration := range parsed.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.CONST {
				continue
			}
			for _, spec := range general.Specs {
				value := spec.(*ast.ValueSpec)
				for i, name := range value.Names {
					if !strings.HasPrefix(name.Name, "VerificationScope") || i >= len(value.Values) {
						continue
					}
					literal, ok := value.Values[i].(*ast.BasicLit)
					require.True(t, ok, name.Name)
					scope, err := strconv.Unquote(literal.Value)
					require.NoError(t, err)
					scopes = append(scopes, scope)
				}
			}
		}
	}
	require.NotEmpty(t, scopes)
	for _, scope := range scopes {
		_, listed := service.AccessTokenVerificationScope(scope)
		assert.True(t, listed, "verification scope %s has no access token rule", scope)
	}
}
