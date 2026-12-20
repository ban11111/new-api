package model

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// FDE uses its own database and credentials. Never fall back to the wallet DB.
func OpenFDEReports(dsn string) (*gorm.DB, error) {
	if dsn == "" {
		return nil, errors.New("FDE reporting is disabled")
	}
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, err
	}
	pool, err := db.DB()
	if err != nil {
		return nil, err
	}
	pool.SetMaxOpenConns(3)
	pool.SetMaxIdleConns(1)
	pool.SetConnMaxIdleTime(2 * time.Minute)
	pool.SetConnMaxLifetime(30 * time.Minute)
	return db, nil
}

type FDEOrderFilter struct {
	Currency, Status, Prefix string
	From, Until              int64
	Page, PageSize           int
}

type FDEItem struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Quantity  int64  `json:"quantity"`
	UnitMinor int64  `json:"unit_minor"`
}

type FDEOrder struct {
	ID           string    `json:"id"`
	Status       string    `json:"status"`
	Currency     string    `json:"currency"`
	AmountMinor  int64     `json:"amount_minor"`
	CreatedAt    int64     `json:"created_at"`
	PaidAt       int64     `json:"paid_at"`
	ContactEmail string    `json:"contact_email"`
	Snapshot     string    `gorm:"column:items" json:"-"`
	Items        []FDEItem `gorm:"-" json:"items"`
}

type FDEOrderDetail struct {
	FDEOrder
	SessionID          string     `json:"session_id"`
	PaymentIntent      string     `json:"payment_intent"`
	FeeMinor           *int64     `json:"fee_minor"`
	NetMinor           *int64     `json:"net_minor"`
	SettlementCurrency string     `json:"settlement_currency"`
	Events             []FDEEvent `gorm:"-" json:"events"`
}

type FDEEvent struct {
	EventID       string `json:"event_id"`
	Type          string `json:"type"`
	Created       int64  `json:"created"`
	PaymentStatus string `json:"payment_status"`
}

type FDEReceipts struct {
	Today int64 `json:"today"`
	Month int64 `json:"month"`
	Total int64 `json:"total"`
}

type FDEOrderPage struct {
	Items    []FDEOrder `json:"items"`
	Total    int64      `json:"total"`
	Page     int        `json:"p"`
	PageSize int        `json:"page_size"`
	Summary  struct {
		CNY     FDEReceipts `json:"cny"`
		SGD     FDEReceipts `json:"sgd"`
		Pending int64       `json:"pending"`
	} `json:"summary"`
}

var FDETimeZone = time.FixedZone("SGT", 8*3600)

// Use one read-only snapshot so a concurrent payment cannot change totals
// between the list and its count, or separate a receipt from its order.
func ReadFDEOrders(ctx context.Context, db *gorm.DB, f FDEOrderFilter, now time.Time) (FDEOrderPage, error) {
	page := FDEOrderPage{Page: f.Page, PageSize: f.PageSize, Items: []FDEOrder{}}
	local := now.In(FDETimeZone)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, FDETimeZone)
	month := day.AddDate(0, 0, 1-day.Day())
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var totals []struct {
			Currency string
			FDEReceipts
			Pending int64
		}
		// Payment totals use the Stripe payment timestamp and are independent of
		// the creation-date filters on the order list. All amounts are minor units.
		if err := tx.Table("fde_reporting.orders").Select(`
 currency,
 COALESCE(sum(amount_minor) FILTER (WHERE status='paid' AND paid_at>=?),0) AS today,
 COALESCE(sum(amount_minor) FILTER (WHERE status='paid' AND paid_at>=?),0) AS month,
 COALESCE(sum(amount_minor) FILTER (WHERE status='paid'),0) AS total,
 count(*) FILTER (WHERE status IN ('pending','processing')) AS pending`, day.Unix(), month.Unix()).Group("currency").Scan(&totals).Error; err != nil {
			return err
		}
		for _, row := range totals {
			switch row.Currency {
			case "cny":
				page.Summary.CNY = row.FDEReceipts
			case "sgd":
				page.Summary.SGD = row.FDEReceipts
			}
			page.Summary.Pending += row.Pending
		}
		q := tx.Table("fde_reporting.orders")
		if f.Currency != "" {
			q = q.Where("currency = ?", f.Currency)
		}
		if f.Status != "" {
			q = q.Where("status = ?", f.Status)
		}
		if f.Prefix != "" {
			q = q.Where("id LIKE ?", f.Prefix+"%")
		}
		if f.From != 0 {
			q = q.Where("created_at >= ?", f.From)
		}
		if f.Until != 0 {
			q = q.Where("created_at < ?", f.Until)
		}
		if err := q.Count(&page.Total).Error; err != nil {
			return err
		}
		if err := q.Order("created_at DESC, id DESC").Offset((f.Page - 1) * f.PageSize).Limit(f.PageSize).Find(&page.Items).Error; err != nil {
			return err
		}
		for i := range page.Items {
			row := &page.Items[i]
			if err := common.UnmarshalJsonStr(row.Snapshot, &row.Items); err != nil {
				return err
			}
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return page, err
}

func ReadFDEOrder(ctx context.Context, db *gorm.DB, id string) (FDEOrderDetail, error) {
	var detail FDEOrderDetail
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("fde_reporting.details").Where("id = ?", id).Take(&detail).Error; err != nil {
			return err
		}
		if err := common.UnmarshalJsonStr(detail.Snapshot, &detail.Items); err != nil {
			return err
		}
		return tx.Table("fde_reporting.events").Where("order_id = ?", id).Order("created DESC, event_id DESC").Find(&detail.Events).Error
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return detail, err
}
