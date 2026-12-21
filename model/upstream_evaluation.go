package model

import (
	"errors"
	"math"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const UpstreamScheduleID = -1

// ClaimUpstreamSchedule is only called through the active generation's private
// socket. Fence both legacy UPDATE predicates atomically with the handoff.
// Row zero must remain present: old binaries recreate it if it disappears.
func ClaimUpstreamSchedule(now int64) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&UpstreamSnapshot{}).Error; err != nil {
			return err
		}
		var old UpstreamSnapshot
		if err := lockForUpdate(tx).Where("channel_id = ?", 0).Take(&old).Error; err != nil {
			return err
		}
		if old.Attempt == math.MaxInt64 && old.QuotesAt == math.MaxInt64 {
			return tx.Select("channel_id").Where("channel_id = ?", UpstreamScheduleID).Take(&UpstreamSnapshot{}).Error
		}
		if old.CatalogAt >= now {
			return errors.New("upstream sync still leased")
		}
		lease := UpstreamSnapshot{ChannelID: UpstreamScheduleID, Attempt: old.Attempt, QuotesAt: old.QuotesAt}
		if err := tx.Create(&lease).Error; err != nil {
			return err
		}
		return tx.Model(&UpstreamSnapshot{}).Where("channel_id = ?", 0).Updates(map[string]any{"attempt": int64(math.MaxInt64), "quotes_at": int64(math.MaxInt64)}).Error
	})
}

// UpstreamSnapshot stores the most recent successful reads. Failures only
// advance Attempt, so a temporary outage never looks like a mass delisting.
type UpstreamSnapshot struct {
	ChannelID    int `gorm:"primaryKey;autoIncrement:false"`
	Attempt      int64
	Balance      *float64
	BalanceUnit  string
	BalanceState string
	CatalogAt    int64
	QuotesAt     int64
	Catalog      string `gorm:"type:text"`
	Quotes       string `gorm:"type:text"`
	Changes      string `gorm:"type:text"`
}

type UpstreamReview struct {
	ChannelID   int    `gorm:"primaryKey;autoIncrement:false" json:"channel_id"`
	Model       string `gorm:"primaryKey;size:191" json:"model"`
	Grade       string `gorm:"size:8" json:"grade"`
	Performance bool   `json:"performance"`
	Capability  bool   `json:"capability"`
	Evidence    string `gorm:"type:text" json:"evidence"`
	Reviewer    int    `json:"reviewer"`
	ReviewedAt  int64  `json:"reviewed_at"`
}
