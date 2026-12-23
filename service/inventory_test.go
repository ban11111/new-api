package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestInventoryBoundaries(t *testing.T) {
	r := model.DefaultInventoryPolicy().Rules
	for _, tc := range []struct {
		balance float64
		want    string
	}{{50.01, ""}, {50, "50%"}, {30, "30%"}, {20, "30%"}, {0, "0%"}, {-2, "0%"}} {
		st := model.InventoryState{Raw: &tc.balance, Balance: &tc.balance}
		inventoryAlerts(&st, r, &inventoryClocks{}, 100)
		assert.Equal(t, tc.want, st.Level)
	}
	st := model.InventoryState{Raw: model.InventoryAmount(49), Balance: model.InventoryAmount(49), Hour: model.InventoryAmount(25), Daily: model.InventoryAmount(30)}
	clocks := inventoryClocks{}
	assert.Equal(t, []string{"余额 ≤ 50%", "消耗紧急"}, inventoryAlerts(&st, r, &clocks, 100))
	clocks.Balance.Sent = 100
	clocks.Speed.Sent = 100
	assert.Empty(t, inventoryAlerts(&st, r, &clocks, 3699))
	assert.Equal(t, []string{"消耗紧急"}, inventoryAlerts(&st, r, &clocks, 3700))
	st.Hour = nil
	assert.Empty(t, inventoryAlerts(&st, r, &clocks, 3701))
	assert.Equal(t, 1, st.Speed)
	st.Balance = nil
	*st.Raw = 0
	assert.Equal(t, []string{"库存耗尽"}, inventoryAlerts(&st, r, &clocks, 3702))
}

type inventoryTransport func(*http.Request) (*http.Response, error)

func (f inventoryTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func TestInventoryTopic(t *testing.T) {
	for _, tc := range []struct {
		reply string
		want  string
	}{
		{`{"ok":true,"result":{"chat":{"id":-5},"message_thread_id":3,"message_id":7}}`, "sent"},
		{`{"ok":true,"result":{"chat":{"id":-5},"message_thread_id":4,"message_id":7}}`, "unknown"},
		{"", "unknown"},
	} {
		sender := InventorySender{topic: alertTopic{ChatID: -5, ThreadID: 3}, client: &http.Client{Transport: inventoryTransport(func(req *http.Request) (*http.Response, error) {
			assert.Equal(t, "3", req.FormValue("message_thread_id"))
			assert.Equal(t, "-5", req.FormValue("chat_id"))
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.reply))}, nil
		})}}
		status, _, _ := sender.send(context.Background(), "fixture")
		assert.Equal(t, tc.want, status)
	}
}

func TestInventoryPostgres(t *testing.T) {
	dsn := os.Getenv("INVENTORY_TEST_DSN")
	if dsn == "" {
		t.Skip("set INVENTORY_TEST_DSN to isolated PostgreSQL")
	}
	orig := common.MainDatabaseType()
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	defer common.SetMainDatabaseType(orig)
	admin, err := gorm.Open(postgres.Open(dsn))
	require.NoError(t, err)
	adminSQL, err := admin.DB()
	require.NoError(t, err)
	defer adminSQL.Close()
	schema := fmt.Sprintf("inv_%d", time.Now().UnixNano())
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	defer func() { require.NoError(t, admin.Exec("DROP SCHEMA "+schema+" CASCADE").Error) }()
	db, err := gorm.Open(postgres.Open(dsn + " search_path=" + schema))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, db.AutoMigrate(model.InventoryModels()...))
	p := model.InventoryPlatform{Origin: "https://example.invalid", Name: "Example", Mode: "live", Epoch: "a"}
	require.NoError(t, db.Create(&p).Error)
	cfg := model.DefaultInventoryPolicy()
	cfg.Rules.Seconds = 120
	require.NoError(t, model.SaveInventoryPolicy(db, 0, 5, cfg))
	require.ErrorIs(t, model.SaveInventoryPolicy(db, 0, 5, cfg), model.ErrInventoryConflict)
	require.NoError(t, db.AutoMigrate(model.InventoryModels()...))
	configs, err := model.InventoryPolicies(db)
	require.NoError(t, err)
	assert.Equal(t, 120, model.EffectiveInventoryPolicy(configs, p.ID).Rules.Seconds)
	now := int64(1750000000)
	var wg sync.WaitGroup
	results := make(chan string, 2)
	for range 2 {
		wg.Go(func() {
			_, trigger, err := model.ClaimInventory(db, p, now, 60, false, 0)
			assert.NoError(t, err)
			results <- trigger
		})
	}
	wg.Wait()
	assert.ElementsMatch(t, []string{"scheduled", ""}, []string{<-results, <-results})
	r := cfg.Rules
	r.Burn = false
	for i, amount := range []float64{100, 40, 70, 70, 70, 70, 0} {
		at := now + int64(i)*60
		if i > 0 {
			_, trigger, err := model.ClaimInventory(db, p, at, 60, false, 0)
			require.NoError(t, err)
			require.Equal(t, "scheduled", trigger)
		}
		s := model.InventorySample{At: at, Raw: &amount, Cost: model.InventoryAmount(1), Unit: "CNY", Seq: int64(i + 1)}
		if i >= 3 && i <= 5 {
			s.Raw = nil
		}
		if i == 6 {
			s.Cost = nil
		}
		require.NoError(t, RecordInventory(db, p, r, s))
		require.ErrorIs(t, RecordInventory(db, p, r, s), model.ErrStaleInventory)
	}
	var events []model.InventoryEvent
	require.NoError(t, db.Order("id").Find(&events).Error)
	require.Len(t, events, 4)
	assert.Equal(t, "risk", events[0].Kind)
	assert.Equal(t, "refill", events[1].Kind)
	assert.Equal(t, "failure", events[2].Kind)
	assert.Contains(t, events[3].Message, "耗尽")
	sender := InventorySender{client: &http.Client{Transport: inventoryTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}}
	require.NoError(t, sender.Deliver(db, now+61))
	require.NoError(t, sender.Deliver(db, now+62))
	var delivery model.InventoryDelivery
	require.NoError(t, db.First(&delivery).Error)
	assert.Equal(t, "unknown", delivery.Status)
	assert.Equal(t, events[0].ID, delivery.EventID)
	var attempts int64
	require.NoError(t, db.Model(&delivery).Count(&attempts).Error)
	assert.Equal(t, int64(1), attempts)
	e := events[3]
	e.Status = "sent"
	require.NoError(t, FinishInventoryDelivery(db, e, "pending", now+361))
	require.ErrorIs(t, FinishInventoryDelivery(db, e, "pending", now+362), model.ErrInventoryConflict)
	var state model.InventoryState
	require.NoError(t, db.First(&state).Error)
	var clocks inventoryClocks
	require.NoError(t, common.UnmarshalJsonStr(state.Clocks, &clocks))
	assert.Equal(t, now+361, clocks.Balance.Sent)
	assert.Zero(t, clocks.Balance.Pending)
	for _, tc := range []struct {
		offset int64
		want   string
	}{{369, ""}, {370, "extra"}, {420, "scheduled"}, {429, ""}, {430, "extra"}} {
		st, trigger, err := model.ClaimInventory(db, p, now+tc.offset, 60, true, 10)
		require.NoError(t, err)
		require.Equal(t, tc.want, trigger)
		if trigger != "" {
			require.NoError(t, db.Model(&st).Update("lease", 0).Error)
		}
	}
	require.NoError(t, PruneInventory(db, now+32*86400))
	var day model.InventoryRollup
	require.NoError(t, db.Where("span = ?", "day").First(&day).Error)
	assert.Equal(t, 60., day.Spent)
	assert.Equal(t, 30., day.Added)
	require.NotNil(t, day.Close)
	assert.Equal(t, 70., *day.Close)
	assert.True(t, day.Partial)
	require.NoError(t, PruneInventory(db, now+367*86400))
	var count int64
	for table, want := range map[any]int64{&model.InventorySample{}: 0, &model.InventoryRollup{}: 1, &model.InventoryRefill{}: 1} {
		require.NoError(t, db.Model(table).Count(&count).Error)
		assert.Equal(t, want, count)
	}
}

func TestInventoryBurst(t *testing.T) {
	srv := miniredis.RunT(t)
	old, enabled := common.RDB, common.RedisEnabled
	client := redis.NewClient(&redis.Options{Addr: srv.Addr()})
	common.RDB, common.RedisEnabled = client, true
	defer func() { common.RDB, common.RedisEnabled = old, enabled; client.Close() }()
	ctx := t.Context()
	now := time.Now().Unix()
	srv.SetTime(time.Unix(now, 0))
	st := model.InventoryState{Success: now - 1, Balance: model.InventoryAmount(70)}
	r := model.DefaultInventoryPolicy().Rules
	for i, key := range []string{"inventory:{4}", "inventory:{4}", "inventory:{7}"} {
		n, err := addInventoryBatch.Run(ctx, client, []string{key, key + ":fixture"}, 1, 2.5).Int()
		require.NoError(t, err)
		assert.Equal(t, i != 1, n == 1)
		assert.Equal(t, i == 2, InventoryBurst(ctx, []int{4, 7}, st, r, now))
	}
	st.Balance = model.InventoryAmount(52)
	assert.True(t, InventoryBurst(ctx, []int{4}, st, r, now))
	st.Success = now + 1
	assert.False(t, InventoryBurst(ctx, []int{4, 7}, st, r, now))
}
