package model

import (
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Only the server assigns public identities. Updates cannot change them.
func (u *User) BeforeCreate(_ *gorm.DB) error {
	id, err := uuid.NewRandom()
	if err != nil {
		return err
	}
	u.PublicID = id.String()
	return nil
}

// PostgreSQL's default also covers inserts by older nodes during a rollout.
type postgresUserSchema struct {
	User
	PublicID string `gorm:"type:uuid;not null;unique;default:gen_random_uuid()"`
}

func (postgresUserSchema) TableName() string { return "users" }

func migrateUsers(db *gorm.DB) error {
	postgres := db.Dialector.Name() == "postgres"
	var target any = &User{}
	if postgres {
		target = &postgresUserSchema{}
	}
	if !db.Migrator().HasTable(target) {
		return db.AutoMigrate(target)
	}
	columns, err := db.Migrator().ColumnTypes(target)
	if err != nil {
		return err
	}
	present := false
	for _, column := range columns {
		if column.Name() != "public_id" {
			continue
		}
		if nullable, ok := column.Nullable(); ok && !nullable {
			return db.AutoMigrate(target)
		}
		present = true
		break
	}
	if !present {
		// Adding a volatile default directly rewrites the whole PostgreSQL table.
		if postgres {
			if err := db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("ALTER TABLE users ADD COLUMN IF NOT EXISTS public_id uuid").Error; err != nil {
					return err
				}
				return tx.Exec("ALTER TABLE users ALTER COLUMN public_id SET DEFAULT gen_random_uuid()").Error
			}); err != nil {
				return err
			}
		} else if err := db.Exec("ALTER TABLE users ADD COLUMN public_id varchar(36)").Error; err != nil {
			return err
		}
	}

	// Include soft-deleted users and resume interrupted upgrades without
	// regenerating any UUID that has already been assigned.
	var last int
	for {
		var ids []int
		if err := db.Unscoped().Model(&User{}).Where("id > ? AND public_id IS NULL", last).Order("id").Limit(1000).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		if postgres {
			if err := db.Table("users").Where("id IN ? AND public_id IS NULL", ids).UpdateColumn("public_id", gorm.Expr("gen_random_uuid()")).Error; err != nil {
				return err
			}
		} else {
			if err := db.Transaction(func(tx *gorm.DB) error {
				for _, id := range ids {
					publicID, err := uuid.NewRandom()
					if err != nil {
						return err
					}
					if err := tx.Table("users").Where("id = ? AND public_id IS NULL", id).UpdateColumn("public_id", publicID.String()).Error; err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return err
			}
		}
		last = ids[len(ids)-1]
	}
	if postgres {
		if err := db.Exec("ALTER TABLE users ALTER COLUMN public_id SET NOT NULL").Error; err != nil {
			return err
		}
	}
	return db.AutoMigrate(target)
}
