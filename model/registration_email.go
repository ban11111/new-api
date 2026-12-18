package model

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AuthFlowPurposeRegistrationEmail = "registration_email"
	RegistrationEmailTTL             = 5 * time.Minute
	RegistrationEmailCooldown        = time.Minute
	registrationEmailAttempts        = 5
)

// The browser keeps the opaque token separately from the code sent by email.
// Neither value is persisted. Only the transaction which reserves this delivery
// receives the plaintext necessary to submit it to the provider.
type RegistrationEmail struct {
	Token      string `json:"-"`
	Code       string `json:"-"`
	DeliveryID uuid.UUID
	ExpiresAt  time.Time
}

type registrationEmailState struct {
	DeliveryID uuid.UUID                  `json:"delivery_id"`
	Digest     string                     `json:"digest"`
	Attempts   int                        `json:"attempts"`
	Primary    common.EmailDeliveryStatus `json:"primary"`
	Backup     common.EmailDeliveryStatus `json:"backup,omitempty"`
}

func registrationEmailKey(email string) string {
	// Reserve one unique, keyed mailbox slot per purpose, even across a
	// Redis restart. A separate HMAC in session_id binds the browser.
	return authFlowTokenHash("registration-mailbox\x00" + email)
}

func registrationCodeDigest(email, token, code string) string {
	return common.GenerateHMAC("registration-code-v1\x00" + email + "\x00" + token + "\x00" + code)
}

func ReserveRegistrationEmail(ctx context.Context, email string) (*RegistrationEmail, error) {
	if email == "" || email != NormalizeEmail(email) {
		return nil, ErrAuthFlowInvalid
	}
	number, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		return nil, err
	}
	var secret [AuthFlowTokenBytes]byte
	if _, err = rand.Read(secret[:]); err != nil {
		return nil, err
	}
	now := time.Now()
	letter := &RegistrationEmail{
		Token:      base64.RawURLEncoding.EncodeToString(secret[:]),
		Code:       fmt.Sprintf("%08d", number),
		DeliveryID: uuid.New(),
		ExpiresAt:  now.Add(RegistrationEmailTTL),
	}
	state := registrationEmailState{
		DeliveryID: letter.DeliveryID,
		Digest:     registrationCodeDigest(email, letter.Token, letter.Code),
		// A crashed sender must never leave a retryable delivery.
		Primary: common.EmailSubmissionUnknown,
	}
	payload, err := common.Marshal(state)
	if err != nil {
		return nil, err
	}
	key := registrationEmailKey(email)
	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Retire the previous slot in the same transaction as insertion.
		// A concurrent or premature reservation hits the unique token_hash
		// constraint and cannot send. The first statement is a write on SQLite.
		err := tx.Model(&AuthFlow{}).
			Where("token_hash = ? AND purpose = ? AND created_at <= ?", key, AuthFlowPurposeRegistrationEmail, now.Add(-RegistrationEmailCooldown)).
			Updates(map[string]any{
				"token_hash":  authFlowTokenHash("retired-registration\x00" + letter.DeliveryID.String()),
				"consumed_at": gorm.Expr("COALESCE(consumed_at, ?)", now),
			}).Error
		if err != nil {
			return err
		}
		insert := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "token_hash"}}, DoNothing: true}).Create(&AuthFlow{
			TokenHash: key, Purpose: AuthFlowPurposeRegistrationEmail,
			SessionId: authFlowTokenHash(letter.Token), Provider: "resend", Intent: "register",
			CreatedAt: now, ExpiresAt: letter.ExpiresAt, Payload: string(payload),
		})
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected != 1 {
			return ErrAuthFlowInvalid
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return letter, nil
}

// A delayed response must not change a newer code or reset failed attempts.
// The browser may already have redeemed an email while its HTTP response was in flight.
func RecordRegistrationDelivery(ctx context.Context, letter *RegistrationEmail, primary, backup common.EmailDeliveryStatus) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var flow AuthFlow
		if err := lockForUpdate(tx).Where("purpose = ? AND session_id = ?", AuthFlowPurposeRegistrationEmail, authFlowTokenHash(letter.Token)).First(&flow).Error; err != nil {
			return err
		}
		var state registrationEmailState
		if common.UnmarshalJsonStr(flow.Payload, &state) != nil || state.DeliveryID != letter.DeliveryID {
			return ErrAuthFlowInvalid
		}
		state.Primary, state.Backup = primary, backup
		result := primary
		if backup != "" {
			result = backup
		}
		if result != common.EmailAccepted && result != common.EmailSubmissionUnknown {
			state.Digest = ""
		}
		payload, err := common.Marshal(state)
		if err != nil {
			return err
		}
		return tx.Model(&flow).Update("payload", string(payload)).Error
	})
}

// ConsumeRegistrationEmail commits failed guesses even when verification
// fails. An existing address ends the flow without linking the account.
// A failed account write rolls back the consumption.
func ConsumeRegistrationEmail(ctx context.Context, email, token, code string, create func(*gorm.DB, string) error) error {
	if create == nil || email == "" || email != NormalizeEmail(email) || token == "" {
		return ErrAuthFlowInvalid
	}
	var verificationErr error
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockNormalizedEmail(tx, email); err != nil {
			return err
		}
		match := AuthFlow{
			Purpose: AuthFlowPurposeRegistrationEmail, TokenHash: registrationEmailKey(email),
			SessionId: authFlowTokenHash(token), Intent: "register",
		}
		var flow AuthFlow
		result := lockForUpdate(tx).Where(&match).Limit(1).Find(&flow)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 || flow.ConsumedAt != nil || !flow.ExpiresAt.After(time.Now()) {
			return ErrAuthFlowInvalid
		}
		var state registrationEmailState
		if common.UnmarshalJsonStr(flow.Payload, &state) != nil || state.Digest == "" || state.Attempts >= registrationEmailAttempts {
			return ErrAuthFlowInvalid
		}
		if len(code) != 8 || !hmac.Equal([]byte(state.Digest), []byte(registrationCodeDigest(email, token, code))) {
			state.Attempts++
			verificationErr = ErrAuthFlowInvalid
			payload, err := common.Marshal(state)
			if err != nil {
				return err
			}
			return tx.Model(&flow).Update("payload", string(payload)).Error
		}
		if err := tx.Model(&flow).Update("consumed_at", time.Now()).Error; err != nil {
			return err
		}
		if err := ensureEmailAvailableWithTx(tx, email, 0); err != nil {
			if errors.Is(err, ErrEmailAlreadyTaken) {
				verificationErr = err
				return nil
			}
			return err
		}
		return create(tx, email)
	})
	if err != nil {
		return err
	}
	return verificationErr
}
