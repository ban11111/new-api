package service

import (
	"context"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
)

type inventorySignal struct {
	channel  int
	spend    float64
	requests int
}

var inventoryDropped atomic.Uint64
var inventorySignals = make(chan inventorySignal, 4096)
var inventorySignalStart = time.Now().Unix()

// A read-only marker lets managed generations opt in without changing
// the Compose environment required by the retained rollback worker.
const inventoryMount = "/run/starlace-email/"

var InventoryEnabled = func() bool {
	if os.Getenv("GENERATION_CONTROL_DIR") != "" || os.Getenv("NODE_TYPE") == "worker" || os.Getenv("STARLACE_DB_CONFIG") == "true" {
		return false
	}
	if v, ok := os.LookupEnv("INVENTORY_ENABLED"); ok {
		return v == "true"
	}
	marker, err := os.ReadFile(inventoryMount + "inventory-enabled")
	return err == nil && strings.TrimSpace(string(marker)) == "true"
}()

func InventoryActive() bool {
	if v := model.ActiveRuntime.Load(); v != nil {
		return *v.Config.Inventory
	}
	return InventoryEnabled
}
func InventoryFile(key, name string) string {
	if path, ok := os.LookupEnv(key); ok {
		return path
	}
	if InventoryActive() || model.ActiveRuntime.Load() != nil {
		path := inventoryMount + name
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			return path
		}
	}
	return ""
}

func InventorySignal(channel int, spend float64) {
	if !InventoryActive() || channel <= 0 || spend < 0 || math.IsNaN(spend) || math.IsInf(spend, 0) {
		return
	}
	v := inventorySignal{channel: channel, spend: spend}
	if spend == 0 {
		v.requests = 1
	}
	select {
	case inventorySignals <- v:
	default:
		inventoryDropped.Add(1)
	}
}

var addInventoryBatch = redis.NewScript(`
if redis.call("SET",KEYS[2],1,"NX","EX",360)==false then return 0 end
redis.call("XADD",KEYS[1],"MAXLEN","~",1000,"*","n",ARGV[1],"c",ARGV[2])
redis.call("EXPIRE",KEYS[1],360)
return 1`)

func StartInventorySignals() {
	if (!InventoryActive() && model.ActiveRuntime.Load() == nil) || !common.RedisEnabled || common.RDB == nil {
		return
	}
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		batch := map[int]inventorySignal{}
		for {
			select {
			case v := <-inventorySignals:
				a := batch[v.channel]
				a.requests += v.requests
				a.spend += v.spend
				batch[v.channel] = a
			case <-tick.C:
				if n := inventoryDropped.Swap(0); n > 0 {
					common.SysError(fmt.Sprintf("dropped %d inventory signals", n))
				}
				if len(batch) == 0 {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
				for id, a := range batch {
					key := "inventory:{" + strconv.Itoa(id) + "}"
					if addInventoryBatch.Run(ctx, common.RDB, []string{key, key + ":" + common.GetUUID()}, a.requests, a.spend).Err() != nil {
						common.SysError("inventory signal batch unavailable")
						break
					}
				}
				cancel()
				clear(batch)
			}
		}
	}()
}

func InventoryBurst(ctx context.Context, ids []int, st model.InventoryState, r model.InventoryRules, now int64) bool {
	if !common.RedisEnabled || common.RDB == nil || len(ids) == 0 {
		return false
	}
	pipe := common.RDB.Pipeline()
	var streams []*redis.XMessageSliceCmd
	for _, id := range ids {
		streams = append(streams, pipe.XRange(ctx, "inventory:{"+strconv.Itoa(id)+"}", strconv.FormatInt((now-310)*1000, 10), "+"))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return false
	}
	var cost float64
	var recent, base int
	for _, stream := range streams {
		for _, m := range stream.Val() {
			ms, err := strconv.ParseInt(strings.SplitN(m.ID, "-", 2)[0], 10, 64)
			if err != nil {
				continue
			}
			count, _ := strconv.Atoi(fmt.Sprint(m.Values["n"]))
			if ms/1000 > now-10 {
				recent += count
			} else {
				base += count
			}
			if ms/1000 >= st.Success {
				v, _ := strconv.ParseFloat(fmt.Sprint(m.Values["c"]), 64)
				cost += v
			}
		}
	}
	if now-inventorySignalStart >= 310 && recent >= 10 && recent*10 >= base || cost >= r.Cap*0.05 {
		return true
	}
	if st.Balance != nil {
		for _, tier := range r.Tiers {
			threshold := tier.Percent * r.Cap / 100
			if *st.Balance > threshold && *st.Balance-cost <= threshold {
				return true
			}
		}
	}
	return false
}
