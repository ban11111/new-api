package model

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Aliases stay addressable so evidence never needs to be reparented or deleted.
type UpstreamCandidate struct {
	ID        int
	Origin    string `gorm:"size:191;uniqueIndex:candidate_identity"`
	Identity  string `gorm:"size:255;uniqueIndex:candidate_identity"`
	Aliases   string
	Name      string
	Source    string
	Remark    string `gorm:"type:text"`
	LastSeen  int64
	Archived  bool
	ParentID  int
	Separate  string `gorm:"type:text"`
	ChangedAt int64
}

type CandidateModel struct {
	ID          int
	CandidateID int    `gorm:"uniqueIndex:candidate_model"`
	Model       string `gorm:"size:191;uniqueIndex:candidate_model"`
	Protocols   string
	ChangedAt   int64
	LastSeen    int64
	Manual      bool
}

// An unbind is an explicit revision with ChannelID zero.
type CandidateBinding struct {
	ID         int
	TargetID   int `gorm:"index"`
	ChannelID  int
	LocalModel string
	BoundAt    int64
	Actor      int
}

type CandidateAttempt struct {
	ID           int
	TargetID     int    `gorm:"index:attempt_target"`
	Protocol     string `gorm:"size:32;index:attempt_target"`
	Stream       bool   `gorm:"index:attempt_target"`
	TestedAt     int64  `gorm:"index:attempt_target"`
	Source       string `gorm:"size:24;uniqueIndex:attempt_identity"`
	RequestID    string `gorm:"size:96;uniqueIndex:attempt_identity"`
	Revision     int64
	BindingID    int
	Actor        int
	ReceivedAt   int64
	LatencyMS    int64
	FormatOK     bool
	AnswerOK     bool
	Complete     bool
	Proof        string
	Verification string
	VerifiedBy   int
	VerifiedAt   int64
	Reason       string
	Verdict      string
	Summary      string
	Remark       string `gorm:"type:text"`
	Digest       string `json:"-"`
}

func ResolveCandidatePair(id, parent int, link bool) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var rows []UpstreamCandidate
		if err := lockForUpdate(tx).Where("id IN ?", []int{id, parent}).Order("id").Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != 2 || rows[0].Origin != rows[1].Origin || rows[0].ParentID != 0 || rows[1].ParentID != 0 {
			return errors.New("invalid candidate pair")
		}
		if !link {
			for _, row := range rows {
				other := strconv.Itoa(id)
				if row.ID == id {
					other = strconv.Itoa(parent)
				}
				if !strings.Contains(","+row.Separate+",", ","+other+",") {
					if err := tx.Model(&row).Update("separate", strings.Trim(row.Separate+","+other, ",")).Error; err != nil {
						return err
					}
				}
			}
			return nil
		}
		if strings.HasPrefix(rows[0].Identity, "id:") && strings.HasPrefix(rows[1].Identity, "id:") {
			return errors.New("distinct provider IDs")
		}
		var n int64
		if err := tx.Model(&UpstreamCandidate{}).Where("parent_id = ?", id).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return errors.New("cannot nest aliases")
		}
		return tx.Model(&UpstreamCandidate{}).Where("id = ?", id).Updates(map[string]any{"parent_id": parent, "changed_at": time.Now().UnixMilli()}).Error
	})
}

func RecordCandidateAttempt(a *CandidateAttempt) (string, error) {
	r := DB.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "source"}, {Name: "request_id"}}, DoNothing: true}).Create(a)
	if r.Error != nil {
		return "", r.Error
	}
	if r.RowsAffected == 1 {
		return "created", nil
	}
	var existing CandidateAttempt
	if err := DB.Where("source = ? AND request_id = ?", a.Source, a.RequestID).Take(&existing).Error; err != nil {
		return "", err
	}
	if existing.Digest != a.Digest {
		return "conflict", nil
	}
	*a = existing
	return "duplicate", nil
}
