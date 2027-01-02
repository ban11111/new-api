package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/jackc/pgx/v5"
)

// This connection is never returned to a pool. PostgreSQL releases the
// session lock on disconnect. The production container also owns a fixed IP.
func claimWorker(dsn string) (*pgx.Conn, error) {
	return claimJob(dsn, 1)
}

func claimJob(dsn string, slot int32) (*pgx.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, errors.New("worker database unavailable")
	}
	var acquired bool
	if err := conn.QueryRow(ctx, `SELECT CASE WHEN NOT pg_is_in_recovery()
		AND NOT current_setting('transaction_read_only')::boolean
		THEN pg_try_advisory_lock(193333, $1) ELSE false END`, slot).Scan(&acquired); err != nil || !acquired {
		conn.Close(ctx)
		return nil, errors.New("background worker lock unavailable")
	}
	return conn, nil
}

// A TCP ping also succeeds on a standby. Check the original backend's lock
// without reacquiring it (advisory locks count repeated acquisitions).
func checkJobOwnership(ctx context.Context, owner *pgx.Conn, slot int32) error {
	var held bool
	err := owner.QueryRow(ctx, `SELECT NOT pg_is_in_recovery()
		AND NOT current_setting('transaction_read_only')::boolean AND EXISTS (
			SELECT 1 FROM pg_locks WHERE pid = pg_backend_pid() AND granted
			AND locktype = 'advisory' AND mode = 'ExclusiveLock'
			AND classid = 193333 AND objid = $1::integer::oid AND objsubid = 2
		)`, slot).Scan(&held)
	if err != nil || !held {
		return errors.New("worker lost writable database ownership")
	}
	return nil
}

func serveWorker(owner *pgx.Conn) error {
	const ready = "/run/background/ready"
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	defer func() {
		_ = os.Remove(ready)
		common.BackgroundJobs.Drain()
		service.WaitScheduledJobs()
		common.SysLog("background worker drained")
	}()
	for {
		probe, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		err := checkJobOwnership(probe, owner, 1)
		if err == nil {
			err = common.RDB.Ping(probe).Err()
		}
		if err == nil {
			var count int64
			count, err = common.RDB.HLen(probe, service.AlertClaims).Result()
			if err == nil {
				const review = "/run/background/review"
				if count > 0 {
					// Exclude ordinary in-flight deliveries. Two heartbeat intervals exceed the HTTP deadline.
					if _, statErr := os.Stat(review); os.IsNotExist(statErr) {
						err = os.WriteFile(review, nil, 0600)
					}
				} else if removeErr := os.Remove(review); removeErr != nil && !os.IsNotExist(removeErr) {
					err = removeErr
				}
			}
		}
		cancel()
		if err != nil {
			return errors.New("worker dependency heartbeat failed")
		}
		if err := os.WriteFile(ready, []byte(common.Version), 0600); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func serveReader(owner *pgx.Conn) error {
	const ready = "/run/background/ready"
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	var jobs sync.WaitGroup
	defer func() {
		stop()
		_ = os.Remove(ready)
		jobs.Wait()
		common.SysLog("Sixoner usage reader drained")
	}()
	if err := service.StartUsageReader(ctx, &jobs); err != nil {
		return err
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		probe, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		err := checkJobOwnership(probe, owner, 2)
		if err == nil {
			err = common.RDB.Ping(probe).Err()
		}
		cancel()
		if err != nil {
			return errors.New("usage reader dependency heartbeat failed")
		}
		if err = os.WriteFile(ready, []byte(common.Version), 0600); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
