package model

import (
	"errors"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const SyncTopicRuntime = "runtime_config"

// Each revision is a complete snapshot. Credentials stay on the sending host.
type RuntimeRevision struct {
	Revision  int64  `gorm:"primaryKey;autoIncrement:false"`
	Actor     int    `gorm:"not null"`
	CreatedAt int64  `gorm:"not null"`
	Body      string `gorm:"type:text;not null"`
}

type InventorySource struct {
	Channel                   int
	Account, Unit, Mode, Name string
	MinSeconds                int
}
type AlertDestination struct {
	ChatID   int64 `json:"chat_id"`
	ThreadID int64 `json:"message_thread_id"`
}
type RuntimeConfig struct {
	Commerce                  *bool
	Inventory                 *bool
	Sources                   map[string]InventorySource
	InventoryTopic, TextTopic AlertDestination
}
type RuntimeSnapshot struct {
	Revision int64
	Config   RuntimeConfig
}

// Published snapshots, including their maps, are immutable.
var ActiveRuntime atomic.Pointer[RuntimeSnapshot]

func (r RuntimeRevision) Decode() (RuntimeConfig, error) {
	var cfg RuntimeConfig
	err := common.UnmarshalJsonStr(r.Body, &cfg)
	return cfg, err
}

func SaveRuntimeConfig(db *gorm.DB, expected int64, actor int, cfg RuntimeConfig) error {
	body, err := common.Marshal(cfg)
	if err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var head RuntimeRevision
		if err := lockForUpdate(tx).Last(&head).Error; err != nil {
			return err
		}
		if head.Revision != expected || actor <= 0 {
			return errors.New("runtime revision conflict")
		}
		// A concurrent insert after the SELECT also conflicts on the primary key.
		next := RuntimeRevision{Revision: expected + 1, Actor: actor, Body: string(body)}
		if err := tx.Create(&next).Error; err != nil {
			return err
		}
		return bumpSyncTopic(tx, SyncTopicRuntime)
	})
}
