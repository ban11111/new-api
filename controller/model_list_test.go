package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type listModelsResponse struct {
	Success bool               `json:"success"`
	Data    []dto.OpenAIModels `json:"data"`
	Object  string             `json:"object"`
}

type userModelsResponse struct {
	Success bool     `json:"success"`
	Data    []string `json:"data"`
}

func setupModelListControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	initModelListColumnNames(t)

	gin.SetMode(gin.TestMode)
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db

	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}, &model.Ability{}, &model.Model{}, &model.Vendor{}))

	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	return db
}

func initModelListColumnNames(t *testing.T) {
	t.Helper()

	originalIsMasterNode := common.IsMasterNode
	originalSQLitePath := common.SQLitePath
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalSQLDSN, hadSQLDSN := os.LookupEnv("SQL_DSN")
	defer func() {
		common.IsMasterNode = originalIsMasterNode
		common.SQLitePath = originalSQLitePath
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		if hadSQLDSN {
			require.NoError(t, os.Setenv("SQL_DSN", originalSQLDSN))
		} else {
			require.NoError(t, os.Unsetenv("SQL_DSN"))
		}
	}()

	common.IsMasterNode = false
	common.SQLitePath = fmt.Sprintf("file:%s_init?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, os.Setenv("SQL_DSN", "local"))

	require.NoError(t, model.InitDB())
	if model.DB != nil {
		sqlDB, err := model.DB.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	}
}

func withTieredBillingConfig(t *testing.T, modes map[string]string, exprs map[string]string) {
	t.Helper()

	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		if strings.HasPrefix(key, "billing_setting.") {
			saved[key] = value
		}
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
		model.InvalidatePricingCache()
	})

	modeBytes, err := common.Marshal(modes)
	require.NoError(t, err)
	exprBytes, err := common.Marshal(exprs)
	require.NoError(t, err)

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": string(modeBytes),
		"billing_setting.billing_expr": string(exprBytes),
	}))
	model.InvalidatePricingCache()
}

func withSelfUseModeDisabled(t *testing.T) {
	t.Helper()

	original := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = false
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = original
	})
}

func withSelfUseModeEnabled(t *testing.T) {
	t.Helper()

	original := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = original
	})
}

func decodeListModelsPayload(t *testing.T, recorder *httptest.ResponseRecorder) listModelsResponse {
	t.Helper()

	require.Equal(t, http.StatusOK, recorder.Code)
	var payload listModelsResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	require.Equal(t, "list", payload.Object)
	return payload
}

func decodeListModelsResponse(t *testing.T, recorder *httptest.ResponseRecorder) map[string]struct{} {
	t.Helper()

	payload := decodeListModelsPayload(t, recorder)
	ids := make(map[string]struct{}, len(payload.Data))
	for _, item := range payload.Data {
		ids[item.Id] = struct{}{}
	}
	return ids
}

func pricingByModelName(pricings []model.Pricing) map[string]model.Pricing {
	byName := make(map[string]model.Pricing, len(pricings))
	for _, pricing := range pricings {
		byName[pricing.ModelName] = pricing
	}
	return byName
}

func modelSquareData[T any](t *testing.T, handler gin.HandlerFunc, path, userGroup string) T {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, path, nil)
	if userGroup != "" {
		common.SetContextKey(ctx, constant.ContextKeyUserGroup, userGroup)
	}
	handler(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool `json:"success"`
		Data    T    `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	return response.Data
}

func TestModelSquareGroupVisibility(t *testing.T) {
	originalGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})

	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Public"}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"internal":2}`))
			require.NoError(t, db.Create(&[]model.Ability{
				{Model: "shared", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "shared", Group: "internal", ChannelId: 1, Enabled: true},
				{Model: "private-only", Group: "internal", ChannelId: 1, Enabled: true},
				{Model: "wildcard", Group: "all", ChannelId: 1, Enabled: true},
				{Model: "wildcard", Group: "internal", ChannelId: 1, Enabled: true},
			}).Error)
			model.InvalidatePricingCache()
			t.Cleanup(model.InvalidatePricingCache)

			guest := pricingByModelName(modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", ""))
			assert.Equal(t, []string{"default"}, guest["shared"].EnableGroup)
			assert.Equal(t, []string{"all"}, guest["wildcard"].EnableGroup)
			assert.NotContains(t, guest, "private-only")
			member := pricingByModelName(modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", "internal"))
			assert.ElementsMatch(t, []string{"default", "internal"}, member["shared"].EnableGroup)
			assert.Equal(t, []string{"internal"}, member["private-only"].EnableGroup)

			require.NoError(t, db.AutoMigrate(&model.PerfMetric{}))
			ts := time.Now().Add(-time.Hour).Unix()
			require.NoError(t, db.Create(&[]model.PerfMetric{
				{ModelName: "shared", Group: "default", BucketTs: ts, RequestCount: 1, SuccessCount: 1},
				{ModelName: "shared", Group: "internal", BucketTs: ts, RequestCount: 1},
				{ModelName: "private-only", Group: "internal", BucketTs: ts, RequestCount: 1},
			}).Error)
			const detailPath = "/api/perf-metrics?model=shared"
			const summaryPath = "/api/perf-metrics/summary?recent_model=private-only"
			detail := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath, "")
			require.Len(t, detail.Groups, 1)
			assert.Equal(t, "default", detail.Groups[0].Group)
			denied := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath+"&group=internal", "")
			assert.Empty(t, denied.Groups)
			summary := modelSquareData[perfmetrics.SummaryAllResult](t, GetPerfMetricsSummary, summaryPath, "")
			require.Len(t, summary.Models, 1)
			assert.Equal(t, "shared", summary.Models[0].ModelName)
			assert.Equal(t, 100.0, summary.Models[0].SuccessRate)
			assert.NotContains(t, summary.RecentSuccessSeries, "private-only")
			allowed := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath+"&group=internal", "internal")
			require.Len(t, allowed.Groups, 1)
			assert.Equal(t, "internal", allowed.Groups[0].Group)

			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{}`))
			assert.Empty(t, modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", ""))
			assert.Empty(t, modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath, "").Groups)
			assert.Empty(t, modelSquareData[perfmetrics.SummaryAllResult](t, GetPerfMetricsSummary, summaryPath, "").Models)
			dashboard := modelSquareData[perfmetrics.SummaryAllResult](t, GetDashboardPerfMetricsSummary, "/api/data/perf-metrics/summary", "")
			assert.Len(t, dashboard.Models, 2)
			require.NotNil(t, dashboard.Summary)
			assert.Equal(t, 33.33, dashboard.Summary.SuccessRate)
		})
	}
}

func TestModelSquareCatalogMetadataFollowsSavedOption(t *testing.T) {
	previousGroups := setting.UserUsableGroups2JSONString()
	previousExport := common.DataExportEnabled
	previousMetadata := operation_setting.ModelSquareMetadata()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previousGroups))
		common.DataExportEnabled = previousExport
		operation_setting.GetModelSquareSetting().ModelMetadata = previousMetadata
	})
	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
			common.DataExportEnabled = false
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Public"}`))
			require.NoError(t, db.Create(&[]model.Ability{
				{Model: "chat", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "chat-alias", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "reviewed", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "restricted", Group: "vip", ChannelId: 1, Enabled: true},
			}).Error)
			model.InvalidatePricingCache()
			t.Cleanup(model.InvalidatePricingCache)

			const key = operation_setting.ModelSquareMetadataOption
			const records = `{
				"chat":{"preferred_endpoint_type":"openai-response","max_input_tokens":65536,"max_output_tokens":4096,"tool_calling":false,"image_input":true,"input_modalities":["text","image"],"capabilities":["streaming"],"source_url":"https://docs.example.com/model"},
				"reviewed":{"capabilities_checked_at":"2024-02-29"},
				"restricted":{"context_length":8192}
			}`
			var saved struct{ Success bool }
			modelManagementRequest(t, UpdateOption, http.MethodPut, "/api/option/", gin.H{"key": key, "value": records}, &saved)
			require.True(t, saved.Success)
			require.Error(t, model.UpdateOption(key, `{"chat":{"context_length":1024,"max_output_tokens":2048}}`))
			require.Error(t, model.UpdateOption(key, `{"chat":{"preferred_endpoint_type":"embeddings"}}`))
			for _, date := range []string{"2025-02-29", "2024-2-29", "2024-02-29T12:00:00Z", ""} {
				require.Error(t, model.UpdateOption(key, fmt.Sprintf(`{"reviewed":{"capabilities_checked_at":%q}}`, date)), date)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			model.DB = db.WithContext(ctx)
			err := model.UpdateOption(key, `{}`)
			model.DB = db
			require.ErrorIs(t, err, context.Canceled)
			require.Contains(t, operation_setting.ModelSquareMetadata(), "chat")
			operation_setting.GetModelSquareSetting().ModelMetadata = nil
			require.NoError(t, model.LoadOptionsFromDatabase())

			rows := modelSquareData[[]map[string]any](t, GetPricing, "/api/pricing", "")
			byName := make(map[string]map[string]any)
			for _, row := range rows {
				byName[row["model_name"].(string)] = row
			}
			require.Len(t, byName, 3)
			require.Contains(t, byName, "chat")
			require.Contains(t, byName, "chat-alias")
			chat := byName["chat"]
			assert.Equal(t, "openai-response", chat["preferred_endpoint_type"])
			assert.Equal(t, false, chat["tool_calling"])
			assert.Equal(t, true, chat["image_input"])
			assert.EqualValues(t, 65536, chat["max_input_tokens"])
			assert.EqualValues(t, 4096, chat["max_output_tokens"])
			assert.Equal(t, []any{"text", "image"}, chat["input_modalities"])
			assert.Equal(t, []any{"streaming"}, chat["capabilities"])
			assert.NotContains(t, chat, "context_length")
			assert.NotContains(t, chat, "source_url")
			assert.NotContains(t, chat, "capabilities_checked_at")
			assert.NotContains(t, byName["chat-alias"], "image_input")
			reviewed := byName["reviewed"]
			require.NotNil(t, reviewed)
			assert.Equal(t, "2024-02-29", reviewed["capabilities_checked_at"])
			assert.NotContains(t, reviewed, "tool_calling")
			assert.NotContains(t, reviewed, "image_input")
			require.NoError(t, model.UpdateOption(key, `{}`))
			for _, row := range modelSquareData[[]map[string]any](t, GetPricing, "/api/pricing", "") {
				assert.NotContains(t, row, "max_input_tokens")
				assert.NotContains(t, row, "tool_calling")
				assert.NotContains(t, row, "capabilities_checked_at")
			}
		})
	}
}

func TestModelSquareOrderFollowsSavedSetting(t *testing.T) {
	originalGroups := setting.UserUsableGroups2JSONString()
	originalOrder := *operation_setting.GetModelSquareSetting()
	originalDataExport := common.DataExportEnabled
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		*operation_setting.GetModelSquareSetting() = originalOrder
		common.DataExportEnabled = originalDataExport
	})

	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			// The service caches usage across databases, so usage ordering is
			// covered in the service tests and the query is checked directly below.
			common.DataExportEnabled = false
			*operation_setting.GetModelSquareSetting() = operation_setting.ModelSquareSetting{SortMode: "manual", SortMetric: "tokens", SortDays: 7, SortModels: []string{}}
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Public"}`))
			vendor := model.Vendor{Name: "Acme", Icon: "Acme.Color"}
			require.NoError(t, db.Create(&vendor).Error)
			require.NoError(t, db.Create(&model.Model{ModelName: "vip-only", Icon: "Vip.Color", VendorID: vendor.Id, Status: 1}).Error)
			require.NoError(t, db.Create(&[]model.Ability{
				{Model: "alpha", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "gamma", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "vip-only", Group: "vip", ChannelId: 1, Enabled: true},
			}).Error)
			model.InvalidatePricingCache()
			t.Cleanup(model.InvalidatePricingCache)

			manual := []string{"gamma", "alpha"}
			for _, step := range []struct {
				key, value string
				rejected   bool
				want       []string
			}{
				{want: []string{}},
				{key: "model_square_setting.sort_models", value: `["gamma","vip-only","alpha","gamma"]`, want: manual},
				{key: "model_square_setting.sort_mode", value: "random", rejected: true, want: manual},
				{key: "model_square_setting.sort_metric", value: "cost", rejected: true, want: manual},
				{key: "model_square_setting.sort_days", value: "3", rejected: true, want: manual},
				{key: "model_square_setting.sort_models", value: `"gamma"`, rejected: true, want: manual},
			} {
				if step.key != "" {
					err := model.UpdateOption(step.key, step.value)
					if step.rejected {
						require.Error(t, err, step.key)
					} else {
						require.NoError(t, err, step.key)
					}
				}
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
				GetPricing(ctx)
				require.Equal(t, http.StatusOK, recorder.Code)
				var response struct {
					ModelOrder map[string][]string `json:"model_order"`
				}
				require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
				assert.Equal(t, map[string][]string{"recommended": step.want, "requests": {}, "tokens": {}}, response.ModelOrder, step.key)
			}

			// The admin preview offers the models of every group.
			assert.ElementsMatch(t, []modelSquareUsage{
				{ModelName: "alpha"},
				{ModelName: "gamma"},
				{ModelName: "vip-only", Icon: "Vip.Color", VendorName: "Acme", VendorIcon: "Acme.Color"},
			}, modelSquareData[[]modelSquareUsage](t, GetModelSquareUsage, "/api/models/square_usage?days=7", ""))

			require.NoError(t, db.AutoMigrate(&model.QuotaData{}))
			now := time.Now().Unix()
			require.NoError(t, db.Create(&[]model.QuotaData{
				{UserID: 1, Username: "a", ModelName: "alpha", CreatedAt: now - 3600, Count: 3, TokenUsed: 100},
				{UserID: 2, Username: "b", ModelName: "alpha", CreatedAt: now - 7200, Count: 2},
				{UserID: 1, Username: "a", ModelName: "vip-only", CreatedAt: now - 3600, Count: 1},
				{UserID: 1, Username: "a", ModelName: "gamma", CreatedAt: now - 8*24*3600, Count: 9, TokenUsed: 900},
				{UserID: 1, Username: "a", ModelName: "", CreatedAt: now - 3600, Count: 4, TokenUsed: 40},
			}).Error)
			totals, err := model.GetModelUsageTotals(now-7*24*3600, now)
			require.NoError(t, err)
			assert.ElementsMatch(t, []model.ModelUsageTotal{
				{ModelName: "alpha", Requests: 5, Tokens: 100},
				{ModelName: "vip-only", Requests: 1},
			}, totals)
		})
	}
}

func decodeUserModelsResponse(t *testing.T, recorder *httptest.ResponseRecorder) []string {
	t.Helper()

	require.Equal(t, http.StatusOK, recorder.Code)
	var payload userModelsResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	return payload.Data
}

func TestGetUserModelsFiltersByRequestedGroup(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       1002,
		Username: "playground-model-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-default-only-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-disabled-model", ChannelId: 1, Enabled: false},
	}).Error)

	defaultRecorder := httptest.NewRecorder()
	defaultContext, _ := gin.CreateTestContext(defaultRecorder)
	defaultContext.Request = httptest.NewRequest(http.MethodGet, "/api/user/models?group=default", nil)
	defaultContext.Set("id", 1002)

	GetUserModels(defaultContext)

	defaultModels := decodeUserModelsResponse(t, defaultRecorder)
	require.ElementsMatch(t, []string{"zz-default-only-model"}, defaultModels)

	vipRecorder := httptest.NewRecorder()
	vipContext, _ := gin.CreateTestContext(vipRecorder)
	vipContext.Request = httptest.NewRequest(http.MethodGet, "/api/user/models?group=vip", nil)
	vipContext.Set("id", 1002)

	GetUserModels(vipContext)

	require.Empty(t, decodeUserModelsResponse(t, vipRecorder))
}

func TestGroupDefaultsAndTokenModelVisibility(t *testing.T) {
	groupSettings := ratio_setting.GetGroupRatioSetting()
	colors, defaults := groupSettings.GroupColors.MarshalJSONString(), groupSettings.DefaultModels.MarshalJSONString()
	labels := groupSettings.DisplayNames.MarshalJSONString()
	usable, auto := setting.UserUsableGroups2JSONString(), setting.AutoGroups2JsonString()
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"group_ratio_setting.group_colors": colors, "group_ratio_setting.default_models": defaults, ratio_setting.GroupDisplayNamesOption: labels}))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(usable))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(auto))
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Public","vip":"VIP","auto":"Auto"}`))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["default","vip"]`))
	withSelfUseModeEnabled(t)
	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			require.NoError(t, db.AutoMigrate(&model.Token{}, &model.SystemTask{}, &model.QuotaData{}))
			require.NoError(t, model.UpdateOption("group_ratio_setting.group_colors", `{"default":"green","internal":"blue"}`))
			require.Error(t, model.UpdateOption("group_ratio_setting.group_colors", `{"default":"unknown"}`))
			require.Error(t, model.UpdateOption("group_ratio_setting.default_models", "null"))
			require.NoError(t, model.UpdateOption("group_ratio_setting.default_models", `{"default":"standard","vip":"premium","internal":"private"}`))
			require.Error(t, model.UpdateOption(ratio_setting.GroupDisplayNamesOption, `{"default":"vip"}`))
			require.Error(t, model.UpdateOption(ratio_setting.GroupDisplayNamesOption, `{"default":"same","vip":"same"}`))
			require.NoError(t, model.UpdateOption(ratio_setting.GroupDisplayNamesOption, `{"internal":"private-label"}`))
			// Reproduce an old open admin tab "renaming" the billing group.
			row := model.PricingGroupRow{Name: "default", DefaultModel: new("standard")}
			newName := row
			newName.Name = "gpt"
			saved, err := model.SavePricingGroup(&row, newName)
			require.NoError(t, err)
			assert.Equal(t, "default", saved.Name)
			assert.Equal(t, new("gpt"), saved.DisplayName)
			groupSettings.DefaultModels.Clear()
			groupSettings.GroupColors.Clear()
			groupSettings.DisplayNames.Clear()
			require.NoError(t, model.LoadOptionsFromDatabase())
			require.NoError(t, db.Create(&model.User{Id: 71, Username: "model-importer", Group: "default"}).Error)
			require.NoError(t, db.Create(&[]model.Ability{
				{Group: "default", Model: "standard", ChannelId: 1, Enabled: true},
				{Group: "vip", Model: "premium", ChannelId: 2, Enabled: true},
				{Group: "vip", Model: "disabled", ChannelId: 2, Enabled: false},
				{Group: "internal", Model: "private", ChannelId: 3, Enabled: true},
			}).Error)
			model.InvalidatePricingCache()
			t.Cleanup(model.InvalidatePricingCache)
			request := func(handler gin.HandlerFunc, path string, user int, dst any) int {
				rec := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(rec)
				ctx.Request = httptest.NewRequest(http.MethodGet, path, nil)
				ctx.Set("id", user)
				handler(ctx)
				require.NoError(t, common.Unmarshal(rec.Body.Bytes(), dst))
				return rec.Code
			}
			var pricing struct {
				Colors       map[string]string `json:"group_colors"`
				DisplayNames map[string]string `json:"group_display_names"`
			}
			require.Equal(t, 200, request(GetPricing, "/api/pricing", 0, &pricing))
			assert.Equal(t, map[string]string{"default": "green"}, pricing.Colors)
			assert.Equal(t, map[string]string{"default": "gpt"}, pricing.DisplayNames)
			var groups struct{ Data map[string]map[string]any }
			require.Equal(t, 200, request(GetUserGroups, "/api/user/self/groups", 71, &groups))
			assert.NotContains(t, groups.Data["default"], "default_model")
			assert.Equal(t, "green", groups.Data["default"]["color"])
			assert.Equal(t, "gpt", groups.Data["default"]["display_name"])
			assert.NotContains(t, groups.Data, "gpt")
			assert.NotContains(t, groups.Data, "internal")
			assert.Equal(t, []string{"premium"}, modelSquareData[[]string](t, EnabledListModels, "/api/channel/models_enabled?group=vip", ""))
			assert.ElementsMatch(t, []string{"standard", "premium", "private"}, modelSquareData[[]string](t, EnabledListModels, "/api/channel/models_enabled?group=auto", ""))

			for _, tc := range []struct {
				group, order, limit, wantDefault string
				want                             []string
			}{
				{"", "", "", "standard", []string{"standard"}},
				{"auto", "", "", "standard", []string{"standard", "premium"}},
				{"auto", `["internal","vip","default"]`, "", "premium", []string{"premium", "standard"}},
				{"auto", `["vip","default"]`, "standard", "standard", []string{"standard"}},
				{"vip", "", "standard", "", []string{}},
				{"internal", "", "", "", []string{}},
				{"auto", `["internal"]`, "", "", []string{}},
			} {
				token := model.Token{UserId: 71, Name: "import", Key: fmt.Sprintf("test-%s-%s-%s", tc.group, tc.order, tc.limit), Group: tc.group,
					AutoGroups: tc.order, ModelLimitsEnabled: tc.limit != "", ModelLimits: tc.limit, UnlimitedQuota: true}
				require.NoError(t, db.Create(&token).Error)
				var result struct {
					Data         []string
					DefaultModel string `json:"default_model"`
				}
				require.Equal(t, 200, request(GetUserModels, fmt.Sprintf("/api/user/models?token_id=%d", token.Id), 71, &result))
				assert.Equal(t, tc.want, result.Data)
				assert.Equal(t, tc.wantDefault, result.DefaultModel)
				if tc.group == "auto" && tc.order == "" {
					// Re-read the same token after the administrator changes Auto's default.
					for _, override := range []struct{ model, want string }{{"premium", "premium"}, {"private", "standard"}} {
						groupSettings.DefaultModels.Set("auto", override.model)
						require.Equal(t, 200, request(GetUserModels, fmt.Sprintf("/api/user/models?token_id=%d", token.Id), 71, &result))
						assert.Equal(t, override.want, result.DefaultModel)
						assert.NotContains(t, result.Data, "private")
					}
					require.NoError(t, model.LoadOptionsFromDatabase())
				}
			}
			other := model.Token{UserId: 72, Key: "other-token", Group: "vip"}
			require.NoError(t, db.Create(&other).Error)
			require.Equal(t, 404, request(GetUserModels, fmt.Sprintf("/api/user/models?token_id=%d", other.Id), 71, &gin.H{}))
			require.Equal(t, 400, request(GetUserModels, "/api/user/models?token_id=", 71, &gin.H{}))
			require.NoError(t, model.UpdateOption("group_ratio_setting.group_colors", "{}"))
			assert.Equal(t, "{}", groupSettings.GroupColors.MarshalJSONString())
		})
	}
}

func TestGetUserModelsExpandsAutoGroupsInConfiguredOrder(t *testing.T) {
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalSpecialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup.ReadAll()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		specialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
		specialGroups.Clear()
		specialGroups.AddAll(originalSpecialGroups)
	})

	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["vip","default","unavailable"]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"auto":"自动分组","default":"默认分组","unavailable":"不可用分组"}`))
	specialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	specialGroups.Clear()
	specialGroups.Set("default", map[string]string{
		"+:vip":         "VIP 分组",
		"-:unavailable": "",
	})

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       1003,
		Username: "playground-auto-model-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "vip", Model: "zz-vip-model", ChannelId: 1, Enabled: true},
		{Group: "vip", Model: "zz-shared-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-default-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-shared-model", ChannelId: 2, Enabled: true},
		{Group: "unavailable", Model: "zz-unavailable-model", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/user/models?group=auto", nil)
	context.Set("id", 1003)

	GetUserModels(context)

	models := decodeUserModelsResponse(t, recorder)
	require.Len(t, models, 3)
	assert.ElementsMatch(t, []string{"zz-vip-model", "zz-shared-model"}, models[:2])
	assert.Equal(t, "zz-default-model", models[2])
}

func TestListModelsIncludesTieredBillingModel(t *testing.T) {
	withSelfUseModeDisabled(t)
	withTieredBillingConfig(t, map[string]string{
		"zz-tiered-visible-model":      "tiered_expr",
		"zz-tiered-empty-expr-model":   "tiered_expr",
		"zz-tiered-missing-expr-model": "tiered_expr",
	}, map[string]string{
		"zz-tiered-visible-model":    `tier("base", p * 1 + c * 2)`,
		"zz-tiered-empty-expr-model": "   ",
	})

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       1001,
		Username: "model-list-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-tiered-visible-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-tiered-empty-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-tiered-missing-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-unpriced-model", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	ctx.Set("id", 1001)

	ListModels(ctx, constant.ChannelTypeOpenAI)

	ids := decodeListModelsResponse(t, recorder)
	require.Contains(t, ids, "zz-tiered-visible-model")
	require.NotContains(t, ids, "zz-tiered-empty-expr-model")
	require.NotContains(t, ids, "zz-tiered-missing-expr-model")
	require.NotContains(t, ids, "zz-unpriced-model")

	pricingByName := pricingByModelName(model.GetPricing())
	visiblePricing, ok := pricingByName["zz-tiered-visible-model"]
	require.True(t, ok)
	require.Equal(t, "tiered_expr", visiblePricing.BillingMode)
	require.NotEmpty(t, visiblePricing.BillingExpr)

	emptyExprPricing, ok := pricingByName["zz-tiered-empty-expr-model"]
	require.True(t, ok)
	require.Empty(t, emptyExprPricing.BillingMode)
	require.Empty(t, emptyExprPricing.BillingExpr)

	missingExprPricing, ok := pricingByName["zz-tiered-missing-expr-model"]
	require.True(t, ok)
	require.Empty(t, missingExprPricing.BillingMode)
	require.Empty(t, missingExprPricing.BillingExpr)
}

func TestListModelsUsesAdvancedCustomEndpointTypesFromPricingCache(t *testing.T) {
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)

	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() {
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		model.InvalidatePricingCache()
	})

	require.NoError(t, db.Create(&model.User{
		Id:       1003,
		Username: "advanced-custom-model-list-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)

	channel := &model.Channel{
		Id:     701,
		Type:   constant.ChannelTypeAdvancedCustom,
		Key:    "advanced-custom-key",
		Status: common.ChannelStatusEnabled,
		Name:   "advanced-custom-channel",
		Group:  "default",
		Models: "gemini-3.5-flash",
	}
	channel.SetOtherSettings(dto.ChannelOtherSettings{
		AdvancedCustom: &dto.AdvancedCustomConfig{
			Routes: []dto.AdvancedCustomRoute{
				{
					IncomingPath: "/v1/chat/completions",
					UpstreamPath: "/v1/chat/completions",
				},
				{
					IncomingPath: "/v1/responses",
					UpstreamPath: "/v1beta/models/{model}:generateContent",
					Converter:    "openai_responses_to_gemini_generate_content",
					Models:       []string{"re:^gemini-"},
				},
			},
		},
	})
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "default",
		Model:     "gemini-3.5-flash",
		ChannelId: 701,
		Enabled:   true,
	}).Error)

	model.InitChannelCache()
	model.GetPricing()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	ctx.Set("id", 1003)

	ListModels(ctx, constant.ChannelTypeOpenAI)

	payload := decodeListModelsPayload(t, recorder)
	require.Len(t, payload.Data, 1)
	require.Equal(t, "gemini-3.5-flash", payload.Data[0].Id)
	require.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
	}, payload.Data[0].SupportedEndpointTypes)
}

func TestListModelsTokenLimitIncludesTieredBillingModel(t *testing.T) {
	withSelfUseModeDisabled(t)
	withTieredBillingConfig(t, map[string]string{
		"zz-token-tiered-visible-model":      "tiered_expr",
		"zz-token-tiered-empty-expr-model":   "tiered_expr",
		"zz-token-tiered-missing-expr-model": "tiered_expr",
	}, map[string]string{
		"zz-token-tiered-visible-model":    `tier("base", p * 1 + c * 2)`,
		"zz-token-tiered-empty-expr-model": "",
	})
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-token-tiered-visible-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-token-tiered-empty-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-token-tiered-missing-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-token-unpriced-model", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{
		"zz-token-tiered-visible-model":      true,
		"zz-token-tiered-empty-expr-model":   true,
		"zz-token-tiered-missing-expr-model": true,
		"zz-token-unpriced-model":            true,
	})

	ListModels(ctx, constant.ChannelTypeOpenAI)

	ids := decodeListModelsResponse(t, recorder)
	require.Contains(t, ids, "zz-token-tiered-visible-model")
	require.NotContains(t, ids, "zz-token-tiered-empty-expr-model")
	require.NotContains(t, ids, "zz-token-tiered-missing-expr-model")
	require.NotContains(t, ids, "zz-token-unpriced-model")
}

func TestListModelsTokenLimitUsesResolvedCustomAutoGroups(t *testing.T) {
	withSelfUseModeEnabled(t)
	originalMax := setting.GetMaxTokenAutoGroups()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("5"))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMax)))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "vip", Model: "zz-vip-allowed", ChannelId: 1, Enabled: true},
		{Group: "vip", Model: "zz-vip-denied", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-default-outside-snapshot", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenGroup, "auto")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip"})
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{
		"zz-vip-allowed":              true,
		"zz-default-outside-snapshot": true,
		"zz-not-enabled":              true,
	})

	ListModels(ctx, constant.ChannelTypeOpenAI)
	ids := decodeListModelsResponse(t, recorder)
	require.Equal(t, map[string]struct{}{"zz-vip-allowed": {}}, ids)

	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))
	emptyRecorder := httptest.NewRecorder()
	emptyCtx, _ := gin.CreateTestContext(emptyRecorder)
	emptyCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(emptyCtx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenGroup, "auto")
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenAutoGroups, []string{"vip"})
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenModelLimit, map[string]bool{"zz-vip-allowed": true})

	require.NotPanics(t, func() {
		ListModels(emptyCtx, constant.ChannelTypeAnthropic)
	})
	var anthropicResponse struct {
		Data    []dto.AnthropicModel `json:"data"`
		FirstID string               `json:"first_id"`
		LastID  string               `json:"last_id"`
	}
	require.NoError(t, common.Unmarshal(emptyRecorder.Body.Bytes(), &anthropicResponse))
	require.Empty(t, anthropicResponse.Data)
	require.Empty(t, anthropicResponse.FirstID)
	require.Empty(t, anthropicResponse.LastID)
}

func TestSetupLoginDoesNotTouchPasswordWhenPasswordFieldOmitted(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.AuditLog{}, &model.UserSession{}, &model.TwoFA{}, &model.PasskeyCredential{}))

	hashedPassword, err := common.Password2Hash("CurrentPassword123")
	require.NoError(t, err)
	user := &model.User{
		Username: "twofa-user",
		Password: hashedPassword,
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
	}
	require.NoError(t, db.Create(user).Error)

	router := gin.New()
	router.GET("/", func(c *gin.Context) {
		setupLogin(&model.User{
			Id:          user.Id,
			AuthVersion: user.AuthVersion,
			Username:    user.Username,
			Role:        user.Role,
			Status:      user.Status,
			Group:       user.Group,
		}, nil, c)
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, hashedPassword, stored.Password)
}

func TestSaveOnePricingGroup(t *testing.T) {
	oldUsable, oldTopup := setting.UserUsableGroups2JSONString(), common.TopupGroupRatio2JSONString()
	oldGroups := config.GlobalConfig.ExportAllConfigs()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldUsable))
		require.NoError(t, common.UpdateTopupGroupRatioByJSONString(oldTopup))
		require.NoError(t, config.GlobalConfig.LoadFromDB(oldGroups))
	})
	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
			// Keep the option rows absent initially. The first save must preserve
			// installation defaults when materializing the five stored maps.
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"existing":0.5}`))
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"existing":"public"}`))
			require.NoError(t, common.UpdateTopupGroupRatioByJSONString("{}"))
			display := ratio_setting.GetGroupRatioSetting()
			display.DefaultModels.Clear()
			display.GroupColors.Clear()
			display.DisplayNames.Clear()

			patch := func(before *model.PricingGroupRow, after model.PricingGroupRow, status int) model.PricingGroupRow {
				t.Helper()
				body, err := common.Marshal(map[string]any{"before": before, "after": after})
				require.NoError(t, err)
				response := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(response)
				ctx.Request = httptest.NewRequest(http.MethodPatch, "/api/option/group", strings.NewReader(string(body)))
				SavePricingGroup(ctx)
				require.Equal(t, status, response.Code, response.Body.String())
				var envelope struct {
					Success bool
					Data    model.PricingGroupRow
				}
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
				require.Equal(t, status == http.StatusOK, envelope.Success, response.Body.String())
				return envelope.Data
			}
			readOption := func(key string) map[string]any {
				t.Helper()
				var o model.Option
				require.NoError(t, db.Where(&model.Option{Key: key}).First(&o).Error)
				var entries map[string]any
				require.NoError(t, common.UnmarshalJsonStr(o.Value, &entries))
				return entries
			}
			source := model.PricingGroupRow{Name: "existing", Ratio: new(0.5), Description: new("public")}
			// Missing keys must not silently clear existing billing fields.
			partial := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(partial)
			ctx.Request = httptest.NewRequest(http.MethodPatch, "/api/option/group", strings.NewReader(`{"before":null,"after":{"name":"new-group","default_model":"some-model"}}`))
			SavePricingGroup(ctx)
			assert.Equal(t, http.StatusBadRequest, partial.Code)
			requested := model.PricingGroupRow{Name: "新分组", Ratio: new(0.042), TopupRatio: new(0.062), Description: new(""), Color: new("green"), DefaultModel: new("selected")}
			added := patch(nil, requested, 200)
			require.Regexp(t, "^grp_[0-9a-f]{12}$", added.Name)
			assert.Equal(t, new("新分组"), added.DisplayName)
			assert.Equal(t, added, patch(nil, requested, 200))
			duplicate := requested
			duplicate.Description = new("conflicting")
			patch(nil, duplicate, 409)
			fromUser1, fromUser2 := source, source
			fromUser1.DefaultModel = new("one")
			fromUser2.Ratio = new(0.75)
			// Another node can commit to the option maps before this node reloads
			// its in-memory snapshot. Retain that unrelated group's new value.
			defaults, err := common.Marshal(map[string]string{added.Name: "selected", "external": "remote-model"})
			require.NoError(t, err)
			require.NoError(t, db.Model(&model.Option{Key: "group_ratio_setting.default_models"}).
				Update("value", string(defaults)).Error)
			start := make(chan struct{})
			results := make(chan error, 2)
			for _, edit := range []model.PricingGroupRow{fromUser1, fromUser2} {
				go func() {
					<-start
					_, err := model.SavePricingGroup(&source, edit)
					results <- err
				}()
			}
			close(start)
			for range 2 {
				require.NoError(t, <-results)
			}
			merged := patch(&source, fromUser2, 200)
			assert.Equal(t, fromUser2.Ratio, merged.Ratio)
			assert.Equal(t, fromUser1.DefaultModel, merged.DefaultModel)
			patch(&source, fromUser1, 200)
			conflict := source
			conflict.Ratio = new(2.0)
			conflict.Color = new("red")
			patch(&source, conflict, 409)
			assert.Equal(t, map[string]any{"existing": 0.75, added.Name: 0.042}, readOption("GroupRatio"))
			assert.Equal(t, map[string]any{added.Name: "green"}, readOption("group_ratio_setting.group_colors"))
			assert.Equal(t, map[string]any{"existing": "one", added.Name: "selected", "external": "remote-model"}, readOption("group_ratio_setting.default_models"))

			invalid := added
			invalid.Color = new("unknown")
			invalid.Ratio = new(0.0)
			patch(&added, invalid, 400)
			assert.Equal(t, 0.042, readOption("GroupRatio")[added.Name])
			renamed := added
			renamed.Name = "existing"
			patch(&added, renamed, 409)
			renamed.Name = "renamed"
			renamed.Color, renamed.TopupRatio, renamed.Description = nil, nil, nil
			saved := patch(&added, renamed, 200)
			assert.Equal(t, added.Name, saved.Name)
			assert.Equal(t, new("renamed"), saved.DisplayName)
			assert.Equal(t, saved, patch(&added, renamed, 200))
			assert.Equal(t, map[string]any{"existing": 0.75, added.Name: 0.042}, readOption("GroupRatio"))
			assert.Empty(t, readOption("TopupGroupRatio"))
			assert.Empty(t, readOption("group_ratio_setting.group_colors"))
			assert.Equal(t, map[string]any{"existing": "public"}, readOption("UserUsableGroups"))
			require.NoError(t, model.LoadOptionsFromDatabase())
			assert.Equal(t, map[string]string{"existing": "one", added.Name: "selected", "external": "remote-model"}, display.DefaultModels.ReadAll())
			assert.Equal(t, map[string]string{added.Name: "renamed"}, display.DisplayNames.ReadAll())
			duplicate = source
			duplicate.DisplayName = new("renamed")
			patch(&source, duplicate, 409)
			duplicate.Name = "renamed"
			duplicate.DisplayName = nil
			patch(nil, duplicate, 409)
			stale := added
			stale.DisplayName = new("different")
			patch(&added, stale, 409)
			modern := saved
			modern.DisplayName = new("Premium")
			modern = patch(&saved, modern, 200)
			assert.Equal(t, new("Premium"), modern.DisplayName)
			reset := modern
			reset.DisplayName = nil
			patch(&modern, reset, 400)

			// A modern editor uses the same draft ID in its row and bulk maps.
			draft := requested
			draft.Name, draft.DisplayName = "grp_123456abcdef", new("标准")
			assert.Equal(t, draft, patch(nil, draft, 200))
			assert.Equal(t, draft, patch(nil, draft, 200))
			duplicate = draft
			duplicate.Name = "grp_020304050607"
			patch(nil, duplicate, 409)
			duplicate = draft
			duplicate.DisplayName = new("其他名称")
			patch(nil, duplicate, 409)
			duplicate.DisplayName = new("auto")
			duplicate.Name = ""
			patch(nil, duplicate, 409)

			// The original caption is available again after a rename, without
			// reusing the original group's routing key.
			reuse := requested
			reuse.Name, reuse.DisplayName = "", new("新分组")
			recreated := patch(nil, reuse, 200)
			assert.NotEqual(t, added.Name, recreated.Name)
			assert.Equal(t, recreated, patch(nil, reuse, 200))

			legacy := merged
			legacy.DisplayName = new("Legacy")
			legacy = patch(&merged, legacy, 200)
			assert.Equal(t, "existing", legacy.Name)
			duplicate = legacy
			duplicate.Name, duplicate.DisplayName = "Legacy", nil
			patch(nil, duplicate, 409)
			assert.Nil(t, patch(&legacy, merged, 200).DisplayName)
			assert.Equal(t, map[string]any{added.Name: "Premium", draft.Name: "标准", recreated.Name: "新分组"}, readOption(ratio_setting.GroupDisplayNamesOption))

			// Start from the released column width on engines that enforce it.
			if dialect.kind != "sqlite" {
				legacyColumn := struct {
					Group string `gorm:"type:varchar(64);default:'default'"`
				}{}
				require.NoError(t, db.Table("channels").Migrator().AlterColumn(&legacyColumn, "Group"))
				common.IsMasterNode = true
				require.NoError(t, model.InitDB())
				connection, err := model.DB.DB()
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, connection.Close()) })
			}
			reuse.DisplayName = new("第四组")
			fourth := patch(nil, reuse, 200)
			groups := []string{added.Name, draft.Name, recreated.Name, fourth.Name}
			channel := model.Channel{Name: "shared", Models: "shared-model", Group: strings.Join(groups, ",")}
			require.NoError(t, channel.Insert())
			var savedChannel model.Channel
			require.NoError(t, db.First(&savedChannel, channel.Id).Error)
			assert.Equal(t, groups, savedChannel.GetGroups())
			var routedGroups []string
			require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ? AND model = ?", channel.Id, "shared-model").Pluck("group", &routedGroups).Error)
			assert.ElementsMatch(t, groups, routedGroups)
		})
	}
}

func TestPublicModelDatabaseMatrix(t *testing.T) {
	withSelfUseModeEnabled(t)
	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env)
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
			const latest = "deepseek-v4.1-flash"
			const snapshot = "deepseek-v4.1-flash-1214"
			const older = "deepseek-v4.1-flash-1017"
			channel := model.Channel{Name: "A", Type: constant.ChannelTypeNewAPI, Group: "default", Status: common.ChannelStatusEnabled, Models: "deepseek/" + latest + ",deepseek/" + snapshot + ",custom/private,anthropic/claude-sonnet-4-6", ModelMapping: common.GetPointer(`{"custom/private":"upstream-x"}`)}
			require.NoError(t, publishChannelModels(&channel))
			assert.Equal(t, latest+","+snapshot+",custom/private,claude-sonnet-4-6", channel.Models)
			require.NoError(t, channel.Insert())
			other := model.Channel{Name: "B", Type: constant.ChannelTypeAIand, Group: "default", Status: common.ChannelStatusEnabled, Models: "deepseek-ai/" + older + ",deepseek-ai/" + snapshot}
			require.NoError(t, publishChannelModels(&other))
			require.NoError(t, other.Insert())
			settings := dto.ChannelOtherSettings{UpstreamModelUpdateLastDetectedModels: []string{"openai/gpt-5.4"}}
			channel.SetOtherSettings(settings)
			_, _, _, _, changed, err := applyChannelUpstreamModelUpdates(&channel, []string{"openai/gpt-5.4"}, nil, nil)
			require.NoError(t, err)
			require.True(t, changed)
			var stored model.Channel
			require.NoError(t, db.First(&stored, channel.Id).Error)
			stale := stored
			stale.Models += ",openai/gpt-5.5"
			stale.ModelMapping = common.GetPointer("{}")
			require.Error(t, updateChannelUpstreamModelSettings(&stale, settings, true))
			require.NoError(t, db.First(&stored, channel.Id).Error)
			assert.JSONEq(t, `{"deepseek-v4.1-flash":"deepseek/deepseek-v4.1-flash","deepseek-v4.1-flash-1214":"deepseek/deepseek-v4.1-flash-1214","custom/private":"upstream-x","claude-sonnet-4-6":"anthropic/claude-sonnet-4-6","gpt-5.4":"openai/gpt-5.4"}`, stored.GetModelMapping())
			assert.JSONEq(t, `{"deepseek-v4.1-flash-1017":"deepseek-ai/deepseek-v4.1-flash-1017","deepseek-v4.1-flash-1214":"deepseek-ai/deepseek-v4.1-flash-1214"}`, other.GetModelMapping())
			for _, attempt := range []int{0, 1, 2} {
				selected, err := model.GetChannel("default", latest, attempt, nil)
				require.NoError(t, err)
				require.NotNil(t, selected)
				assert.Equal(t, channel.Id, selected.Id)
				selected, err = model.GetChannel("default", older, attempt, nil)
				require.NoError(t, err)
				require.NotNil(t, selected)
				assert.Equal(t, other.Id, selected.Id)
			}
			for _, limited := range []bool{false, true} {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
				common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
				common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, limited)
				common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{latest: true})
				ListModels(ctx, constant.ChannelTypeOpenAI)
				ids := decodeListModelsResponse(t, recorder)
				for _, id := range []string{latest, snapshot, older, "deepseek/" + latest} {
					get := httptest.NewRecorder()
					detail, _ := gin.CreateTestContext(get)
					detail.Request = httptest.NewRequest(http.MethodGet, "/v1/models/"+id, nil)
					detail.Params = gin.Params{{Key: "model", Value: id}}
					common.SetContextKey(detail, constant.ContextKeyUserGroup, "default")
					common.SetContextKey(detail, constant.ContextKeyTokenModelLimitEnabled, limited)
					common.SetContextKey(detail, constant.ContextKeyTokenModelLimit, map[string]bool{latest: true})
					RetrieveModel(detail, constant.ChannelTypeOpenAI)
					var response dto.OpenAIModels
					require.NoError(t, common.Unmarshal(get.Body.Bytes(), &response))
					if _, ok := ids[id]; ok {
						assert.Equal(t, id, response.Id)
					} else {
						assert.Empty(t, response.Id)
						assert.Contains(t, get.Body.String(), "model_not_found")
					}
				}
				if limited {
					assert.Equal(t, map[string]struct{}{latest: {}}, ids)
				} else {
					assert.Equal(t, map[string]struct{}{latest: {}, snapshot: {}, older: {}, "custom/private": {}, "claude-sonnet-4-6": {}, "gpt-5.4": {}}, ids)
				}
			}
			// The 1214 snapshot can be sold solely by a custom line. Do not
			// offer another enabled model without a quote on that line.
			oldPricing, oldSelfUse := common.CurrentLinePricing(), operation_setting.SelfUseModeEnabled
			t.Cleanup(func() {
				common.PublishLinePricing(oldPricing)
				operation_setting.SelfUseModeEnabled = oldSelfUse
			})
			operation_setting.SelfUseModeEnabled = false
			common.PublishLinePricing(&common.LinePricing{Enabled: true, Custom: map[string]map[string]string{
				"default": {snapshot: `tier("base", p + c)`},
			}})
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("GET", "/v1/models", nil)
			common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
			visible, err := visibleModels(ctx)
			require.NoError(t, err)
			require.Len(t, visible, 1)
			assert.Equal(t, snapshot, visible[0].Id)
			allowed, _ := availableTokenModels(&model.UserBase{Group: "default"}, &model.Token{
				Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true,
			})
			assert.Equal(t, []string{snapshot}, allowed)
		})
	}
}

func TestMobileTokenImport(t *testing.T) {
	withSelfUseModeEnabled(t)
	old := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() { require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(old)) })
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"auto":"Auto","vip":"Claude","default":"GPT"}`))
	for _, kind := range []string{"sqlite", "postgres"} {
		t.Run(kind, func(t *testing.T) {
			dsn := os.Getenv("TEST_POSTGRES_DSN")
			if kind == "postgres" && dsn == "" {
				t.Skip("set TEST_POSTGRES_DSN")
			}
			db := modelManagementDB(t, kind, dsn)
			require.NoError(t, db.AutoMigrate(&model.Token{}))
			require.NoError(t, db.Create(&model.User{Id: 71, Username: "mobile", Group: "default"}).Error)
			for i, g := range []string{"default", "vip"} {
				channel := model.Channel{Name: g, Type: constant.ChannelTypeOpenAI, Group: g, Status: common.ChannelStatusEnabled, Models: []string{"gpt-5,gpt-4,gpt-audio", "claude-4"}[i]}
				require.NoError(t, db.Create(&channel).Error)
				require.NoError(t, channel.AddAbilities(db))
			}
			model.InvalidatePricingCache()
			t.Cleanup(model.InvalidatePricingCache)
			token := model.Token{UserId: 71, Key: "mobile-fixture", Name: "test", Group: "auto", AutoGroups: `["default","vip"]`, UnlimitedQuota: true}
			require.NoError(t, db.Create(&token).Error)
			fetch := func(owner int) bool {
				ctx, rec := newAuthenticatedContext(t, http.MethodPost, fmt.Sprintf("/api/token/%d/key?mobile=true", token.Id), nil, owner)
				ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(token.Id)}}
				GetTokenKey(ctx)
				var out struct {
					Success bool
					Data    struct {
						Models, Samples []string
						Key             string
					}
				}
				require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &out))
				if !out.Success {
					assert.Empty(t, out.Data.Key)
					return false
				}
				assert.ElementsMatch(t, []string{"gpt-5", "gpt-4", "claude-4"}, out.Data.Models)
				assert.Len(t, out.Data.Samples, 2)
				return true
			}
			require.True(t, fetch(71))
			assert.False(t, fetch(72))
			for _, chat := range []bool{true, false} {
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
				common.SetContextKey(ctx, constant.ContextKeyTokenGroup, "auto")
				common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
				common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"default", "vip"})
				common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, true)
				common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{"gpt-5": true, "gpt-audio": true})
				if chat {
					ctx.Request.Header.Set("X-Starlace-Models", "chat")
				}
				models, err := visibleModels(ctx)
				require.NoError(t, err)
				var names []string
				for _, m := range models {
					names = append(names, m.Id)
				}
				want := []string{"gpt-5"}
				if !chat {
					want = append(want, "gpt-audio")
				}
				assert.ElementsMatch(t, want, names)
			}
			for _, over := range []map[string]any{{"status": common.TokenStatusDisabled}, {"status": common.TokenStatusEnabled, "expired_time": 1}, {"expired_time": -1, "unlimited_quota": false, "remain_quota": 0}, {"unlimited_quota": true, "model_limits_enabled": true, "model_limits": "gpt-audio"}} {
				require.NoError(t, db.Model(&token).Updates(over).Error)
				assert.False(t, fetch(71))
			}
		})
	}
}

func TestAutomaticKeyNames(t *testing.T) {
	withSelfUseModeEnabled(t)
	old := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() { require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(old)) })
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"GPT"}`))
	for _, kind := range []string{"sqlite", "postgres"} {
		t.Run(kind, func(t *testing.T) {
			dsn := os.Getenv("TEST_POSTGRES_DSN")
			if kind == "postgres" && dsn == "" {
				t.Skip("set TEST_POSTGRES_DSN")
			}
			db := modelManagementDB(t, kind, dsn)
			require.NoError(t, db.AutoMigrate(&model.Token{}))
			require.NoError(t, db.Create(&model.User{Id: 71, Username: "mobile", Group: "default"}).Error)
			require.NoError(t, db.Create(&model.Token{UserId: 72, Name: "我的 API 密钥 8", Key: "unrelated"}).Error)
			body := gin.H{"group": "default", "default_name": "我的 API 密钥", "name": "我的 API 密钥", "return_summary": true, "unlimited_quota": true}
			a, ra := newAuthenticatedContext(t, http.MethodPost, "/api/token/", body, 71)
			b, rb := newAuthenticatedContext(t, http.MethodPost, "/api/token/", body, 71)
			if kind == "postgres" {
				done := make(chan struct{})
				go func() { defer close(done); AddToken(a) }()
				AddToken(b)
				<-done
			} else {
				AddToken(a)
				AddToken(b)
			}
			var names []string
			for _, r := range []*httptest.ResponseRecorder{ra, rb} {
				var result struct {
					Success bool
					Message string
					Data    struct {
						Id   int
						Name string
						Tail string `json:"key_tail"`
					}
				}
				require.NoError(t, common.Unmarshal(r.Body.Bytes(), &result))
				require.True(t, result.Success, result.Message)
				saved, err := model.GetTokenByIds(result.Data.Id, 71)
				require.NoError(t, err)
				assert.Equal(t, saved.Name, result.Data.Name)
				assert.Equal(t, saved.Key[len(saved.Key)-4:], result.Data.Tail)
				assert.False(t, strings.Contains(r.Body.String(), saved.Key))
				names = append(names, saved.Name)
			}
			assert.ElementsMatch(t, []string{"我的 API 密钥", "我的 API 密钥 2"}, names)
			require.NoError(t, db.Create(&model.Token{UserId: 71, Key: "literal-only", Name: "个人电脑_100%!"}).Error)
			for _, word := range []string{"个人", "电", "_", "%", "!"} {
				matches, total, err := model.SearchUserTokens(71, word, "", 0, 5, true)
				require.NoError(t, err)
				require.Len(t, matches, 1)
				assert.Equal(t, int64(1), total)
				assert.Equal(t, "个人电脑_100%!", matches[0].Name)
			}
			_, total, err := model.SearchUserTokens(71, "个人", "", 0, 5, false)
			require.NoError(t, err)
			assert.Zero(t, total)
		})
	}
}
