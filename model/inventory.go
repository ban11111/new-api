package model

import (
	"errors"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Inventory is independent from the balances used for channel routing.
// Platform IDs survive credential rotation. Scope 0 is reserved for defaults.
type InventoryPlatform struct {
	ID     int
	Origin string `gorm:"size:255;uniqueIndex"`
	Name   string
	Source int
	Mode   string
	Epoch  string `json:"-"`
}
type InventoryTier struct {
	Percent float64
	Repeat  int
}
type InventoryRules struct {
	Cap                                      float64
	Seconds, Days                            int
	Tiers                                    []InventoryTier
	Burn                                     bool
	Hours, UrgentHours, LongDays, UrgentDays float64
	WarnRepeat, UrgentRepeat                 int
}
type InventoryConfig struct {
	Platform  int `gorm:"primaryKey;autoIncrement:false"`
	Revision  int
	Body      string `gorm:"type:text"`
	Actor     int
	UpdatedAt time.Time
}
type InventoryPolicy struct {
	Revision  int
	Overrides []string
	Rules     InventoryRules
}

func DefaultInventoryPolicy() InventoryPolicy {
	return InventoryPolicy{Rules: InventoryRules{Cap: 100, Seconds: 60, Days: 7, Tiers: []InventoryTier{{50, 360}, {30, 60}, {0, 60}}, Burn: true, Hours: 6, UrgentHours: 2, LongDays: 3, UrgentDays: 1, WarnRepeat: 360, UrgentRepeat: 60}}
}

var ErrInventoryPolicy = common.NewMessage("Invalid inventory settings")

func (p InventoryPolicy) Validate() error {
	r := p.Rules
	if r.Cap <= 0 || r.Cap > 1e12 || r.Seconds < 1 || r.Seconds > 86400 || r.Days < 1 || r.Days > 3650 || len(r.Tiers) == 0 || r.UrgentHours <= 0 || r.UrgentHours > r.Hours || r.Hours > 87600 || r.UrgentDays <= 0 || r.UrgentDays > r.LongDays || r.LongDays > 3650 || r.WarnRepeat < 1 || r.WarnRepeat > 525600 || r.UrgentRepeat < 1 || r.UrgentRepeat > 525600 {
		return ErrInventoryPolicy
	}
	seen := map[float64]bool{}
	for _, t := range r.Tiers {
		if t.Percent < 0 || t.Percent > 100 || seen[t.Percent] || t.Repeat < 0 || t.Repeat > 525600 {
			return ErrInventoryPolicy
		}
		seen[t.Percent] = true
	}
	for _, k := range p.Overrides {
		if !slices.Contains([]string{"Seconds", "Days", "Tiers", "Burn"}, k) {
			return ErrInventoryPolicy
		}
	}
	return nil
}
func InventoryPolicies(db *gorm.DB) (map[int]InventoryPolicy, error) {
	var rows []InventoryConfig
	if err := db.Find(&rows).Error; err != nil {
		return nil, err
	}
	out := map[int]InventoryPolicy{0: DefaultInventoryPolicy()}
	for _, row := range rows {
		var p InventoryPolicy
		if common.UnmarshalJsonStr(row.Body, &p) != nil || p.Validate() != nil {
			return nil, ErrInventoryPolicy
		}
		p.Revision = row.Revision
		out[row.Platform] = p
	}
	return out, nil
}
func EffectiveInventoryPolicy(all map[int]InventoryPolicy, id int) InventoryPolicy {
	g := all[0].Rules
	p, ok := all[id]
	if !ok {
		p = DefaultInventoryPolicy()
	}
	if !slices.Contains(p.Overrides, "Seconds") {
		p.Rules.Seconds = g.Seconds
	}
	if !slices.Contains(p.Overrides, "Days") {
		p.Rules.Days = g.Days
	}
	if !slices.Contains(p.Overrides, "Tiers") {
		p.Rules.Tiers = g.Tiers
	}
	if !slices.Contains(p.Overrides, "Burn") {
		p.Rules.Burn = g.Burn
		p.Rules.Hours = g.Hours
		p.Rules.UrgentHours = g.UrgentHours
		p.Rules.LongDays = g.LongDays
		p.Rules.UrgentDays = g.UrgentDays
		p.Rules.WarnRepeat = g.WarnRepeat
		p.Rules.UrgentRepeat = g.UrgentRepeat
	}
	return p
}

var ErrInventoryConflict = common.NewMessage("Inventory settings have changed. Reload and try again.")

func SaveInventoryPolicy(db *gorm.DB, id, actor int, p InventoryPolicy) error {
	if err := p.Validate(); err != nil {
		return err
	}
	body, err := common.Marshal(p)
	if err != nil {
		return err
	}
	row := InventoryConfig{Platform: id, Revision: p.Revision + 1, Body: string(body), Actor: actor}
	return db.Transaction(func(tx *gorm.DB) error {
		if id != 0 {
			var platform InventoryPlatform
			if err := tx.First(&platform, id).Error; err != nil {
				return err
			}
		}
		var res *gorm.DB
		if p.Revision == 0 {
			res = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		} else {
			res = tx.Model(&InventoryConfig{}).Where("platform = ? AND revision = ?", id, p.Revision).Updates(&row)
		}
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrInventoryConflict
		}
		q := tx.Model(&InventoryState{}).Where("next_due > ?", time.Now().Unix())
		if id != 0 {
			q = q.Where("platform = ?", id)
		}
		return q.Update("next_due", 0).Error
	})
}

type InventoryState struct {
	Platform                            int `gorm:"primaryKey;autoIncrement:false"`
	RetryAt                             int64
	NextDue                             int64 `gorm:"index"`
	Lease, Seq, Extra, Attempt, Success int64
	Epoch                               string `json:"-"`
	Unit                                string
	Miss                                int
	Raw, Cost, Balance                  *float64 `gorm:"type:numeric(30,12)"`
	Hour, Daily                         *float64
	Level                               string
	Speed                               int
	Clocks                              string `json:"-" gorm:"type:text"`
}
type InventorySample struct {
	ID                               int64
	Platform                         int    `gorm:"uniqueIndex:inv_claim;index:inv_series"`
	Seq                              int64  `gorm:"uniqueIndex:inv_claim"`
	At                               int64  `gorm:"index:inv_series;index"`
	Epoch                            string `json:"-"`
	Unit, Trigger                    string
	Raw, Cost, Balance, Spent, Added *float64 `gorm:"type:numeric(30,12)"`
	Gap                              bool
}
type InventoryRollup struct {
	ID               int64
	Platform         int      `gorm:"uniqueIndex:inv_bucket"`
	Span             string   `gorm:"size:8;uniqueIndex:inv_bucket"`
	Start            int64    `gorm:"uniqueIndex:inv_bucket;index"`
	Low, High, Close *float64 `gorm:"type:numeric(30,12)"`
	Spent, Added     float64  `gorm:"type:numeric(30,12)"`
	Count            int
	Partial          bool
}
type InventoryRefill struct {
	ID              int64
	Platform        int   `gorm:"index:inv_refills"`
	Sample          int64 `gorm:"uniqueIndex"`
	At              int64 `gorm:"index:inv_refills"`
	Unit            string
	Net             float64  `gorm:"type:numeric(30,12)"`
	Amount, Balance *float64 `gorm:"type:numeric(30,12)"`
}
type InventoryEvent struct {
	ID                 int64
	Platform           int    `gorm:"uniqueIndex:inv_reason;index:inv_activity"`
	Seq                int64  `gorm:"uniqueIndex:inv_reason"`
	Kind               string `gorm:"size:32;uniqueIndex:inv_reason"`
	At                 int64  `gorm:"index:inv_activity;index"`
	Message            string `gorm:"type:text"`
	Status             string `gorm:"size:24;index:inv_pending"`
	Due                int64  `gorm:"index:inv_pending"`
	Attempts, Operator int
	Receipt            int64
	UpdatedAt          time.Time
}

type InventoryDelivery struct {
	ID       int64
	EventID  int64 `gorm:"uniqueIndex:inventory_delivery_attempt"`
	Attempt  int   `gorm:"uniqueIndex:inventory_delivery_attempt"`
	Started  int64 `gorm:"index"`
	Status   string
	Receipt  int64
	Operator int
}

func InventoryModels() []any {
	return []any{&InventoryPlatform{}, &InventoryConfig{}, &InventoryState{}, &InventorySample{}, &InventoryRollup{}, &InventoryRefill{}, &InventoryEvent{}, &InventoryDelivery{}}
}

func ClaimInventory(db *gorm.DB, p InventoryPlatform, now int64, seconds int, burst bool, minimum int) (InventoryState, string, error) {
	st := InventoryState{Platform: p.ID}
	trigger := ""
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&st).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).Where("platform = ?", p.ID).Take(&st).Error; err != nil {
			return err
		}
		if st.RetryAt > now || st.Lease > now || now-st.Attempt < int64(minimum) {
			return nil
		}
		if st.NextDue <= now {
			trigger = "scheduled"
			if st.NextDue == 0 {
				st.NextDue = now
			}
			st.NextDue += ((now-st.NextDue)/int64(seconds) + 1) * int64(seconds)
		} else if burst && now-st.Extra >= 60 && st.NextDue-now >= int64(minimum) {
			trigger = "extra"
			st.Extra = now
		} else {
			return nil
		}
		st.Attempt = now
		st.Seq++
		st.Lease = now + 45
		return tx.Save(&st).Error
	})
	return st, trigger, err
}

var ErrStaleInventory = errors.New("superseded inventory sample")

func LockInventoryHandover(tx *gorm.DB, id int) error {
	var st InventoryState
	return lockForUpdate(tx).Where("platform = ?", id).Limit(1).Find(&st).Error
}

func LockInventory(tx *gorm.DB, id int, seq int64) (InventoryState, error) {
	var st InventoryState
	err := lockForUpdate(tx).Where("platform = ?", id).Take(&st).Error
	if err == nil && (st.Seq != seq || st.Lease == 0) {
		err = ErrStaleInventory
	}
	return st, err
}
func InventoryAmount(v float64) *float64 {
	f, _ := decimal.NewFromFloat(v).Round(12).Float64()
	return &f
}

func ConfirmInventoryClocks(tx *gorm.DB, id int, update func(*InventoryState) error) error {
	var st InventoryState
	if err := lockForUpdate(tx).Where("platform = ?", id).Take(&st).Error; err != nil {
		return err
	}
	if err := update(&st); err != nil {
		return err
	}
	return tx.Model(&st).Update("clocks", st.Clocks).Error
}
