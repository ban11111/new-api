package service

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/netip"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var (
	ErrRegistrationMailUnavailable = errors.New("registration email unavailable")
	ErrRegistrationMailLimited     = errors.New("registration email limit reached")
)

type RegistrationMailChannel struct {
	Send         func(context.Context, uuid.UUID, string, string, string) (common.EmailDeliveryStatus, error)
	DailyLimit   int
	MonthlyLimit int
}

// A nil backup sender disables fallback. Limits are shared by all nodes.
type RegistrationMail struct {
	Redis  *redis.Client
	Resend RegistrationMailChannel
	Backup RegistrationMailChannel
}

// Reserve every applicable counter or none. A rejected request cannot keep
// extending another user's cooldown. Only keyed identifiers reach Redis.
var reserveMailLimits = redis.NewScript(`
for i,key in ipairs(KEYS) do
    if tonumber(redis.call('GET', key) or '0') >= tonumber(ARGV[2*i-1]) then return 0 end
end
for i,key in ipairs(KEYS) do
    if redis.call('INCR', key) == 1 then redis.call('EXPIRE', key, ARGV[2*i]) end
end
return 1
`)

type registrationLimit struct {
	scope  string
	max    int
	window time.Duration
}

func (m RegistrationMail) reserve(ctx context.Context, limits ...registrationLimit) error {
	if m.Redis == nil {
		return ErrRegistrationMailUnavailable
	}
	keys := make([]string, 0, len(limits))
	args := make([]any, 0, len(limits)*2)
	for _, limit := range limits {
		if limit.max <= 0 {
			return ErrRegistrationMailUnavailable
		}
		keys = append(keys, "auth:registration:"+common.GenerateHMAC(limit.scope))
		args = append(args, limit.max, int((limit.window+time.Second-1)/time.Second))
	}
	accepted, err := reserveMailLimits.Run(ctx, m.Redis, keys, args...).Int()
	if err != nil {
		return ErrRegistrationMailUnavailable
	}
	if accepted != 1 {
		return ErrRegistrationMailLimited
	}
	return nil
}

func (m RegistrationMail) submit(ctx context.Context, provider string, channel RegistrationMailChannel, id uuid.UUID, subject, email, content string) (common.EmailDeliveryStatus, error) {
	if channel.Send == nil {
		return common.EmailNotSubmitted, ErrRegistrationMailUnavailable
	}
	now := time.Now().UTC()
	day := now.Truncate(24 * time.Hour)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	err := m.reserve(ctx,
		registrationLimit{provider + ":day:" + day.Format(time.DateOnly), channel.DailyLimit, day.AddDate(0, 0, 1).Sub(now)},
		registrationLimit{provider + ":month:" + month.Format("2006-01"), channel.MonthlyLimit, month.AddDate(0, 1, 0).Sub(now)},
	)
	if err != nil {
		return common.EmailNotSubmitted, err
	}
	status, err := channel.Send(ctx, id, subject, email, content)
	if status == common.EmailAccepted || status == common.EmailSubmissionUnknown {
		// A lost HTTP response can still result in mail. Do not invalidate
		// that code or try another channel.
		return status, nil
	}
	if err == nil {
		err = ErrRegistrationMailUnavailable
	}
	return status, err
}

// Start issues a browser secret for a future HttpOnly cookie. It never
// looks up account existence and never returns the emailed code.
func (m RegistrationMail) Start(ctx context.Context, address string, ip netip.Addr, lang string) (string, error) {
	email, err := ValidateAccountEmail(address)
	if err != nil {
		return "", err
	}
	if !ip.IsValid() || m.Resend.Send == nil {
		return "", ErrRegistrationMailUnavailable
	}
	if err := m.reserve(ctx,
		registrationLimit{"cooldown:" + email, 1, model.RegistrationEmailCooldown},
		registrationLimit{"send:" + email, 5, 15 * time.Minute},
		registrationLimit{"send-ip:" + ip.Unmap().String(), 10, 15 * time.Minute},
	); err != nil {
		return "", err
	}
	letter, err := model.ReserveRegistrationEmail(ctx, email)
	if err != nil {
		return "", ErrRegistrationMailUnavailable
	}
	subject := i18n.Translate(lang, i18n.MsgEmailVerificationSubject, map[string]any{"SystemName": common.SystemName})
	content := fmt.Sprintf("<p>%s</p><p>%s</p><p>%s</p>",
		i18n.Translate(lang, i18n.MsgEmailVerificationGreeting, map[string]any{"SystemName": html.EscapeString(common.SystemName)}),
		i18n.Translate(lang, i18n.MsgEmailVerificationCode, map[string]any{"Code": letter.Code}),
		i18n.Translate(lang, i18n.MsgEmailVerificationValidity, map[string]any{"Minutes": int(model.RegistrationEmailTTL.Minutes())}))
	primary, err := m.submit(ctx, "resend", m.Resend, letter.DeliveryID, subject, email, content)
	var backup common.EmailDeliveryStatus
	quotaDenied := primary == common.EmailQuotaExceeded ||
		(primary == common.EmailNotSubmitted && errors.Is(err, ErrRegistrationMailLimited))
	if m.Backup.Send != nil && ctx.Err() == nil && quotaDenied {
		backup, err = m.submit(ctx, "backup", m.Backup, letter.DeliveryID, subject, email, content)
	}
	// Even a disconnected browser must leave a durable submission outcome.
	audit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if recordErr := model.RecordRegistrationDelivery(audit, letter, primary, backup); recordErr != nil || err != nil {
		return "", ErrRegistrationMailUnavailable
	}
	return letter.Token, nil
}

// Confirm binds the code to the original browser and address. The caller
// must create the account for the verified address using the supplied tx.
func (m RegistrationMail) Confirm(ctx context.Context, address string, ip netip.Addr, token, code string, create func(*gorm.DB, string) error) error {
	email, err := ValidateAccountEmail(address)
	if err != nil || !ip.IsValid() || token == "" {
		return model.ErrAuthFlowInvalid
	}
	if err := m.reserve(ctx,
		registrationLimit{"check:" + email, 10, 15 * time.Minute},
		registrationLimit{"check-ip:" + ip.Unmap().String(), 50, 15 * time.Minute},
	); err != nil {
		return err
	}
	return model.ConsumeRegistrationEmail(ctx, email, token, code, create)
}
