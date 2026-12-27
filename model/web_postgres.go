package model

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

// The physical pool owns the limit. A second queue in database/sql would
// wait before Connect and bypass the acquisition deadline.
type webConnector struct {
	driver.Connector
	pool    *pgxpool.Pool
	wait    time.Duration
	label   string
	expired atomic.Int64
	queries queryLimit
}

var webPools sync.Map

func (c *webConnector) Connect(ctx context.Context) (driver.Conn, error) {
	wait, cancel := context.WithTimeout(ctx, c.wait)
	defer cancel()
	conn, err := c.Connector.Connect(wait)
	if err != nil && ctx.Err() == nil && errors.Is(wait.Err(), context.DeadlineExceeded) {
		c.expired.Add(1)
	}
	return conn, err
}

func (c *webConnector) Close() error {
	webPools.Delete(c)
	c.pool.Close()
	return nil
}

type PoolSample struct {
	Name                                     string
	Busy, Limit                              int32
	Requests, Waits, Timeouts, QueryTimeouts int64
	WaitTime                                 time.Duration
}

func WebPoolSamples() []PoolSample {
	var samples []PoolSample
	webPools.Range(func(k, _ any) bool {
		c := k.(*webConnector)
		s := c.pool.Stat()
		samples = append(samples, PoolSample{
			Name: c.label, Busy: s.AcquiredConns(), Limit: s.MaxConns(),
			Requests: s.AcquireCount(), Waits: s.EmptyAcquireCount(), WaitTime: s.EmptyAcquireWaitTime(),
			Timeouts: c.expired.Load(), QueryTimeouts: c.queries.timeouts.Load(),
		})
		return true
	})
	return samples
}

type queryLimit struct {
	duration time.Duration
	timeouts atomic.Int64
}
type queryCancelKey struct{}

var errQueryLimit = errors.New("Web PostgreSQL operation timed out")

// Bound each command including reading rows, never the encompassing
// transaction, HTTP stream or the context retained by database/sql.
func (limit *queryLimit) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q, cancel := context.WithTimeoutCause(ctx, limit.duration, errQueryLimit)
	return context.WithValue(q, queryCancelKey{}, cancel)
}

func (limit *queryLimit) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if data.Err != nil && errors.Is(context.Cause(ctx), errQueryLimit) {
		limit.timeouts.Add(1)
	}
	if cancel, ok := ctx.Value(queryCancelKey{}).(context.CancelFunc); ok {
		cancel()
	}
}

func webPostgres(label, dsn string, size int, lifetime, wait, operation time.Duration) (*sql.DB, error) {
	if size < 1 || size > 1<<31-1 || lifetime <= 0 || wait <= 0 || operation <= 0 {
		return nil, errors.New("invalid Web PostgreSQL pool limits")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = int32(size)
	cfg.MaxConnLifetime = lifetime
	cfg.MaxConnIdleTime = lifetime
	cfg.HealthCheckPeriod = min(lifetime, 30*time.Second)
	cfg.PingTimeout = wait
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	if t := cfg.ConnConfig.ConnectTimeout; t <= 0 || t > wait {
		cfg.ConnConfig.ConnectTimeout = wait
	}
	c := &webConnector{wait: wait, label: label}
	c.queries.duration = operation
	cfg.ConnConfig.Tracer = &c.queries
	// A lost reply must not leave the server executing indefinitely either.
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = strconv.FormatInt(max(1, operation.Milliseconds()), 10)
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		return nil, err
	}
	c.pool = pool
	c.Connector = stdlib.GetPoolConnector(pool)
	db := sql.OpenDB(c)
	db.SetMaxIdleConns(0)
	webPools.Store(c, true)
	return db, nil
}
