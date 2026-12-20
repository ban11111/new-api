package main

import (
	"context"
	"errors"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// Keep signed facts immutable. A session may produce several distinct events.
type receipt struct {
	Environment   string `gorm:"primaryKey;size:8;not null"`
	Account       string `gorm:"primaryKey;size:64;not null"`
	EventID       string `gorm:"primaryKey;size:132;not null"`
	Type          string `gorm:"size:64;not null"`
	Created       int64  `gorm:"not null;index:idx_event_created"`
	SessionID     string `gorm:"size:255;not null;index:idx_event_session"`
	PaymentStatus string `gorm:"size:32;not null"`
	Amount        int64  `gorm:"column:amount_minor;not null"`
	Currency      string `gorm:"size:3;not null"`
	ReceivedAt    int64  `gorm:"autoCreateTime:milli;not null;index:idx_event_received"`
}

func (receipt) TableName() string { return "stripe_events" }

func openEvents(driver, dsn string) (*gorm.DB, error) {
	if dsn == "" {
		return nil, errors.New("missing FDE_DATABASE_DSN")
	}
	var dialect gorm.Dialector
	switch driver {
	case "", "postgres":
		dialect = postgres.Open(dsn)
	case "mysql":
		dialect = mysql.Open(dsn)
	case "sqlite":
		dialect = sqlite.Open(dsn)
	default:
		return nil, errors.New("unsupported FDE database driver")
	}
	db, err := gorm.Open(dialect, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), TranslateError: true, DisableAutomaticPing: true})
	if err != nil {
		return nil, err
	}
	pool, err := db.DB()
	if err != nil {
		return nil, err
	}
	pool.SetMaxOpenConns(4)
	pool.SetMaxIdleConns(2)
	pool.SetConnMaxLifetime(30 * time.Minute)
	return db, nil
}

func migrateEvents(db *gorm.DB) error {
	if db.Dialector.Name() == "mysql" {
		db = db.Set("gorm:table_options", "ENGINE=InnoDB DEFAULT CHARSET=ascii COLLATE=ascii_bin")
	}
	return db.AutoMigrate(&receipt{}, &catalogOrder{})
}

var errEventConflict = errors.New("event facts conflict")

func (rec receipt) persist(ctx context.Context, db *gorm.DB) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	db = db.WithContext(ctx)
	insert := db
	// MySQL implements DoNothing with an UPDATE. Keep the writer insert-only.
	if db.Dialector.Name() != "mysql" {
		insert = db.Clauses(clause.OnConflict{DoNothing: true})
	}
	result := insert.Create(&rec)
	if result.Error == nil && result.RowsAffected == 1 {
		return nil
	}
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrDuplicatedKey) {
		return result.Error
	}
	var saved receipt
	if err := db.Where("environment = ? AND account = ? AND event_id = ?", rec.Environment, rec.Account, rec.EventID).Take(&saved).Error; err != nil {
		return err
	}
	rec.ReceivedAt = saved.ReceivedAt
	if saved != rec {
		return errEventConflict
	}
	return nil
}
