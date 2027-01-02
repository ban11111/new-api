package main

import (
	"net/http/httptest"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkerOwnership(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_DSN")
	}
	first, err := claimWorker(dsn)
	require.NoError(t, err)
	defer first.Close(t.Context())
	require.NoError(t, checkJobOwnership(t.Context(), first, 1))
	reader, err := claimJob(dsn, 2)
	require.NoError(t, err)
	defer reader.Close(t.Context())
	require.NoError(t, checkJobOwnership(t.Context(), reader, 2))
	require.Error(t, checkJobOwnership(t.Context(), first, 2))
	require.Error(t, checkJobOwnership(t.Context(), reader, 1))
	_, err = claimJob(dsn, 2)
	require.Error(t, err)
	_, err = claimWorker(dsn)
	require.Error(t, err)
	_, err = first.Exec(t.Context(), "SET default_transaction_read_only = on")
	require.NoError(t, err)
	require.Error(t, checkJobOwnership(t.Context(), first, 1))
	_, err = first.Exec(t.Context(), "RESET default_transaction_read_only")
	require.NoError(t, err)
	_, err = first.Exec(t.Context(), "SELECT pg_advisory_unlock(193333, 1)")
	require.NoError(t, err)
	require.Error(t, checkJobOwnership(t.Context(), first, 1))
	_, err = reader.Exec(t.Context(), "SELECT pg_advisory_unlock(193333, 2)")
	require.NoError(t, err)
	require.Error(t, checkJobOwnership(t.Context(), reader, 2))
	t.Setenv("PGOPTIONS", "-c default_transaction_read_only=on")
	_, err = claimJob(dsn, 2)
	require.Error(t, err)
	_, err = claimWorker(dsn)
	require.Error(t, err)
	t.Setenv("PGOPTIONS", "")
	require.NoError(t, first.Close(t.Context()))
	next, err := claimWorker(dsn)
	require.NoError(t, err)
	require.NoError(t, next.Close(t.Context()))
}

func TestJobDrain(t *testing.T) {
	var gate common.JobGate
	require.True(t, gate.Begin())
	stopped := make(chan struct{})
	go func() { gate.Drain(); close(stopped) }()
	for gate.Begin() {
		gate.Done()
	}
	select {
	case <-stopped:
		t.Fatal("in-flight job lost")
	default:
	}
	gate.Done()
	<-stopped
	assert.False(t, gate.Begin())
}

// TestFailoverBilling runs twice in the disposable cluster made by ops/ha.
// It must never take a DSN from an operator's shell or use a deployed instance.
func TestFailoverBilling(t *testing.T) {
	phase := os.Getenv("REHEARSAL_BILLING_PHASE")
	if phase == "" {
		t.Skip("requires isolated HA rehearsal")
	}
	require.Contains(t, []string{"before", "after"}, phase)
	require.FileExists(t, "/labdata/patroni.yml")
	t.Setenv("SQL_DSN", "postgres://postgres@127.0.0.1:6432/postgres?sslmode=disable")
	common.IsMasterNode = false
	common.RedisEnabled = false
	common.BatchUpdateEnabled = false
	require.NoError(t, model.InitDB())
	db := model.DB
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	var isolated string
	require.NoError(t, db.Raw("SELECT scope FROM lab_cluster").Scan(&isolated).Error)
	require.NotEmpty(t, isolated)
	require.Equal(t, os.Getenv("REHEARSAL_SCOPE"), isolated)
	user := model.User{Id: 8101, PublicID: common.GetUUID(), Username: "lab-user", Quota: 100}
	token := model.Token{Id: 8102, UserId: user.Id, Key: "lab-only", RemainQuota: 100}
	if phase == "before" {
		require.NoError(t, db.Create(&user).Error)
		require.NoError(t, db.Create(&token).Error)
		plan := model.SubscriptionPlan{Title: "lab"}
		require.NoError(t, db.Create(&plan).Error)
		now := common.GetTimestamp()
		require.NoError(t, db.Create(&model.UserSubscription{UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, Status: "active", StartTime: now, EndTime: now + 3600}).Error)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Request.Header.Set("Idempotency-Key", "stable-wallet")
	info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, ForcePreConsume: true, RequestId: "lab-" + phase}
	info.UserSetting.BillingPreference = "wallet_only"
	apiErr := service.PreConsumeBilling(c, 30, info)
	if phase == "before" {
		require.Nil(t, apiErr)
		require.Nil(t, service.PreConsumeBilling(c, 30, info))
		require.NoError(t, info.Billing.Settle(40))
	} else {
		require.NotNil(t, apiErr)
		require.Equal(t, 409, apiErr.StatusCode)
		require.Nil(t, info.Billing)
	}
	// Race two independent connections and replay the pair after promotion
	// and again after the former primary has rejoined.
	type claimResult struct {
		won bool
		err error
	}
	start := make(chan struct{})
	results := make(chan claimResult, 2)
	for _, requestID := range []string{"lab-first", "lab-second"} {
		go func() {
			<-start
			won, err := model.ClaimBillingRequest(t.Context(), user.Id, "concurrent", requestID)
			results <- claimResult{won, err}
		}()
	}
	close(start)
	winners := 0
	for range 2 {
		result := <-results
		assert.NoError(t, result.err)
		if result.won {
			winners++
		}
	}
	if phase == "before" {
		assert.Equal(t, 1, winners)
	} else {
		assert.Zero(t, winners)
	}
	other, err := model.ClaimBillingRequest(t.Context(), user.Id+1, "concurrent", "lab-other")
	require.NoError(t, err)
	assert.Equal(t, phase == "before", other)
	var claims int64
	require.NoError(t, db.Model(&model.BillingRequestClaim{}).Count(&claims).Error)
	assert.EqualValues(t, 3, claims)
	var wallet model.User
	var account model.Token
	require.NoError(t, db.First(&wallet, user.Id).Error)
	require.NoError(t, db.First(&account, token.Id).Error)
	require.Equal(t, 60, wallet.Quota)
	require.Equal(t, 60, account.RemainQuota)
	require.Equal(t, 40, account.UsedQuota)
	result, err := model.PreConsumeUserSubscription("stable-subscription", user.Id, "lab", 0, 25)
	require.NoError(t, err)
	require.EqualValues(t, 25, result.AmountUsedAfter)
}
