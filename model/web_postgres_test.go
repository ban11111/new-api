package model

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWebPostgresDeadlines(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	db, err := webPostgres("test", dsn, 1, time.Minute, 300*time.Millisecond, 500*time.Millisecond)
	require.NoError(t, err)
	defer db.Close()
	ctx := context.Background()
	var version string
	require.NoError(t, db.QueryRow("show server_version").Scan(&version))
	t.Log(version)
	func() {
		held, err := db.Conn(ctx)
		require.NoError(t, err)
		defer held.Close()
		_, err = db.Exec("select 1")
		require.ErrorIs(t, err, context.DeadlineExceeded)
		short, cancel := context.WithCancel(ctx)
		cancel()
		_, err = db.ExecContext(short, "select 1")
		require.ErrorIs(t, err, context.Canceled)
		var found bool
		for _, s := range WebPoolSamples() {
			if s.Name == "test" {
				found = true
				assert.EqualValues(t, 1, s.Timeouts)
				assert.EqualValues(t, 1, s.Busy)
			}
		}
		require.True(t, found)
	}()
	// Exercise the client deadline even if the server has no statement timeout.
	_, err = db.Exec("set statement_timeout=0")
	require.NoError(t, err)
	_, err = db.Exec("select pg_sleep(5)")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, db.Ping())
	tx, err := db.Begin()
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.Exec("create temporary table pool_test(i int) on commit drop")
	require.NoError(t, err)
	for range 3 {
		_, err = tx.Exec("insert into pool_test select 1 from pg_sleep(0.21)")
		require.NoError(t, err)
	}
	var n int
	require.NoError(t, tx.QueryRow("select count(*) from pool_test").Scan(&n))
	assert.Equal(t, 3, n)
	require.NoError(t, tx.Commit())
	require.NoError(t, db.Ping())
}

func TestWebPostgresGORM(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	t.Setenv("GENERATION_CONTROL_DIR", "/run/generation")
	t.Setenv("SQL_MAX_OPEN_CONNS", "1")
	for _, name := range []string{"SQL_DSN", "LOG_SQL_DSN"} {
		t.Setenv(name, dsn)
		db, _, err := chooseDB(name, name == "LOG_SQL_DSN")
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		defer pool.Close()
		var timeout string
		require.NoError(t, pool.QueryRow("show statement_timeout").Scan(&timeout))
		assert.Equal(t, "15s", timeout)
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			return tx.Exec("create temporary table txn_test(id integer)").Error
		}))
		require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("insert into txn_test values (?)", 1).Error; err != nil {
				return err
			}
			return sql.ErrNoRows
		}), sql.ErrNoRows)
		var count int64
		require.NoError(t, db.Table("txn_test").Count(&count).Error)
		assert.Zero(t, count)
	}
}
