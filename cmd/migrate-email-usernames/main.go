// One-time PostgreSQL migration. Preview by default, require the reviewed
// count when applying, and never print account identifiers or connection data.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	expected := flag.Int("apply-count", -1, "commit only if exactly this many accounts match")
	flag.Parse()
	common.CryptoSecret = os.Getenv("CRYPTO_SECRET")
	if common.CryptoSecret == "" {
		common.CryptoSecret = os.Getenv("SESSION_SECRET")
	}
	if common.CryptoSecret == "" || os.Getenv("SQL_DSN") == "" || !common.EmailAuthEnabled() {
		log.Fatal("missing email account configuration")
	}
	db, err := gorm.Open(postgres.Open(os.Getenv("SQL_DSN")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		log.Fatal("database connection failed")
	}
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	if err = common.InitRedisClient(); err != nil {
		log.Fatal("cache connection failed")
	}
	var ids []int
	preview := errors.New("preview")
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout = '2s'").Error; err != nil {
			return err
		}
		if err := tx.Exec("LOCK TABLE users, external_identity_claims IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
			return err
		}
		var err error
		ids, err = model.MigrateEmailUsernames(tx)
		if err != nil {
			return err
		}
		if *expected < 0 {
			return preview
		}
		if len(ids) != *expected {
			return errors.New("unexpected migration count")
		}
		return nil
	})
	if errors.Is(err, preview) {
		fmt.Println("eligible:", len(ids))
		return
	}
	if err != nil {
		log.Fatal("migration aborted")
	}
	fmt.Println("migrated:", len(ids))
	for _, id := range ids {
		if err := model.PublishUserAuthCache(id); err != nil {
			log.Fatal("migration committed, cache refresh failed")
		}
	}
}
