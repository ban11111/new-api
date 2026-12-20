package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"net/mail"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	ErrMailCapacityExhausted       = fmt.Errorf("%w: all sending budgets exhausted", ErrRegistrationMailUnavailable)
	ErrRegistrationMailLimited     = errors.New("registration email limit reached")
)

type RegistrationMailChannel struct {
	activityKey   string
	Send          func(context.Context, uuid.UUID, string, string, string) (common.EmailDeliveryStatus, error)
	DailyLimit    int
	MonthlyLimit  int
	SignupDaily   int
	SignupMonthly int
}

// The credential is mounted separately on each node. Missing configuration
// must not silently select another transport.
func EmailAccountMailer() (RegistrationMail, error) {
	mailer := accountMailChannels()
	if mailer.Resend.Send == nil {
		return RegistrationMail{}, ErrRegistrationMailUnavailable
	}
	return mailer, nil
}

// The maintenance task must still be able to probe a healthy backup when
// the primary key is missing. Account delivery always requires the primary.
func accountMailChannels() RegistrationMail {
	dir := os.Getenv("EMAIL_AUTH_DIR")
	from := os.Getenv("EMAIL_AUTH_FROM")
	if dir == "" || !common.RedisEnabled || common.RDB == nil || !common.SessionCookieSecure {
		return RegistrationMail{}
	}
	mailer := RegistrationMail{Redis: common.RDB}
	key, err := os.ReadFile(filepath.Join(dir, "resend-key"))
	if err == nil && common.ValidateResendConfiguration(string(key), from) == nil {
		token := strings.TrimSpace(string(key))
		sender := common.NewResendMailer(token, from)
		mailer.Resend = RegistrationMailChannel{
			activityKey: "mail:activity:resend:" + common.GenerateHMAC(token),
			Send:        sender.Send, DailyLimit: 90, MonthlyLimit: 2700, SignupDaily: 75, SignupMonthly: 2250,
		}
	}
	// Mount only after verifying the sending domain. A missing backup must
	// never disable Resend or redirect mail to the general SMTP settings.
	raw, err := os.ReadFile(filepath.Join(dir, "brevo-key"))
	if errors.Is(err, os.ErrNotExist) {
		return mailer
	}
	token := strings.TrimSpace(string(raw))
	if err != nil || token == "" || strings.ContainsAny(token, " \t\r\n\x00") {
		common.SysError(common.LogText("Brevo backup configuration unavailable"))
		return mailer
	}
	address, err := mail.ParseAddress(strings.TrimSpace(os.Getenv("EMAIL_AUTH_BREVO_FROM")))
	if err != nil {
		common.SysError(common.LogText("Brevo backup configuration unavailable"))
		return mailer
	}
	if address.Name == "" {
		address.Name = common.SystemName
	}
	backup := brevoMailer{key: token, sender: address, client: brevoClient}
	// Reserve one sixth for non-signup mail. The monthly bounds allow
	// all 31 daily budgets because Brevo only enforces a daily limit.
	mailer.Backup = RegistrationMailChannel{
		activityKey: "mail:activity:brevo:" + common.GenerateHMAC(token),
		Send:        backup.send, DailyLimit: 270, MonthlyLimit: 270 * 31, SignupDaily: 225, SignupMonthly: 225 * 31,
	}
	mailer.SES = sesAccountChannel(dir)
	return mailer
}

// A nil backup sender disables fallback. Limits are shared by all nodes.
type RegistrationMail struct {
	Redis  *redis.Client
	Resend RegistrationMailChannel
	Backup RegistrationMailChannel
	SES    RegistrationMailChannel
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

func (l registrationLimit) key() string { return "auth:registration:" + common.GenerateHMAC(l.scope) }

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
		keys = append(keys, limit.key())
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

func (m RegistrationMail) AllowPassword(ctx context.Context, identifier string, ip netip.Addr) error {
	if !ip.IsValid() {
		return ErrRegistrationMailUnavailable
	}
	return m.reserve(ctx, registrationLimit{"password:" + strings.ToLower(strings.TrimSpace(identifier)), 15, 15 * time.Minute}, registrationLimit{"password-ip:" + ip.Unmap().String(), 60, 15 * time.Minute})
}

func (channel RegistrationMailChannel) limits(now time.Time, intent, provider string) []registrationLimit {
	day := now.Truncate(24 * time.Hour)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	dayKey, monthKey := provider+":day:"+day.Format(time.DateOnly), provider+":month:"+month.Format("2006-01")
	untilDay, untilMonth := day.AddDate(0, 0, 1).Sub(now), month.AddDate(0, 1, 0).Sub(now)
	limits := []registrationLimit{{dayKey, channel.DailyLimit, untilDay}, {monthKey, channel.MonthlyLimit, untilMonth}}
	if intent == model.EmailSignup && channel.SignupDaily > 0 && channel.SignupMonthly > 0 {
		limits = append(limits, registrationLimit{"signup:" + dayKey, channel.SignupDaily, untilDay}, registrationLimit{"signup:" + monthKey, channel.SignupMonthly, untilMonth})
	}
	return limits
}

// Check the same shared budgets for every address before issuing a code.
// This snapshot must neither spend quota on unknown accounts nor disclose
// whether recovery is allowed. submit still reserves atomically at dispatch.
func (m RegistrationMail) checkCapacity(ctx context.Context, intent string) error {
	if m.Redis == nil {
		return ErrRegistrationMailUnavailable
	}
	now := time.Now().UTC()
	budgets := [][]registrationLimit{m.Resend.limits(now, intent, "resend")}
	if m.Backup.Send != nil {
		budgets = append(budgets, m.Backup.limits(now, intent, "backup"))
		if m.SES.Send != nil {
			budgets = append(budgets, m.SES.limits(now, intent, "ses"))
		}
	}
	var keys []string
	for _, budget := range budgets {
		for _, limit := range budget {
			keys = append(keys, limit.key())
		}
	}
	counters, err := m.Redis.MGet(ctx, keys...).Result()
	if err != nil {
		return ErrRegistrationMailUnavailable
	}
	for _, budget := range budgets {
		available := true
		for i, limit := range budget {
			if counters[i] == nil {
				continue
			}
			raw, ok := counters[i].(string)
			if !ok {
				return ErrRegistrationMailUnavailable
			}
			used, err := strconv.Atoi(raw)
			if err != nil {
				return ErrRegistrationMailUnavailable
			}
			if used >= limit.max {
				available = false
				break
			}
		}
		if available {
			return nil
		}
		counters = counters[len(budget):]
	}
	return ErrMailCapacityExhausted
}

func (m RegistrationMail) submit(ctx context.Context, intent, provider string, channel RegistrationMailChannel, id uuid.UUID, subject, email, content string) (common.EmailDeliveryStatus, error) {
	if channel.Send == nil {
		return common.EmailNotSubmitted, ErrRegistrationMailUnavailable
	}
	limits := channel.limits(time.Now().UTC(), intent, provider)
	err := m.reserve(ctx, limits...)
	if err != nil {
		return common.EmailNotSubmitted, err
	}
	status, err := channel.Send(ctx, id, subject, email, content)
	if status == common.EmailAccepted && channel.activityKey != "" {
		// Once the provider has accepted mail, an accounting failure must
		// never trigger another delivery or invalidate the issued code.
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		if err := recordMailActivity.Run(recordCtx, m.Redis, []string{channel.activityKey}, time.Now().Unix()).Err(); err != nil {
			common.SysError(common.LogText("Failed to record %s mail activity", provider))
		}
	}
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
	return m.StartFor(ctx, model.EmailCodeTarget{Intent: model.EmailSignup}, address, ip, lang)
}

func (m RegistrationMail) StartFor(ctx context.Context, target model.EmailCodeTarget, address string, ip netip.Addr, lang string) (string, error) {
	email, err := ValidateAccountEmail(address)
	if err != nil {
		return "", err
	}
	if !ip.IsValid() || m.Resend.Send == nil {
		return "", ErrRegistrationMailUnavailable
	}
	if err := m.checkCapacity(ctx, target.Intent); err != nil {
		return "", err
	}
	if err := m.reserve(ctx,
		registrationLimit{"cooldown:" + target.Intent + ":" + email, 1, model.RegistrationEmailCooldown},
		registrationLimit{"send:" + email, 5, 15 * time.Minute},
		registrationLimit{"send-ip:" + ip.Unmap().String(), 10, 15 * time.Minute},
	); err != nil {
		return "", err
	}
	letter, err := model.ReserveEmailCode(ctx, email, target)
	if err != nil {
		return "", ErrRegistrationMailUnavailable
	}
	subjectKey, greeting := i18n.MsgEmailVerificationSubject, i18n.MsgEmailVerificationGreeting
	if target.Intent == model.EmailPassword {
		subjectKey, greeting = i18n.MsgEmailPasswordResetSubject, i18n.MsgEmailPasswordResetGreeting
	}
	subject := i18n.Translate(lang, subjectKey, map[string]any{"SystemName": common.SystemName})
	content := fmt.Sprintf("<p>%s</p><p>%s</p><p>%s</p>",
		i18n.Translate(lang, greeting, map[string]any{"SystemName": html.EscapeString(common.SystemName)}),
		i18n.Translate(lang, i18n.MsgEmailVerificationCode, map[string]any{"Code": letter.Code}),
		i18n.Translate(lang, i18n.MsgEmailVerificationValidity, map[string]any{"Minutes": int(model.RegistrationEmailTTL.Minutes())}))
	if target.Intent == model.EmailPassword {
		// The public response cannot reveal account eligibility via a provider
		// round trip. Unregistered, privileged and unverified addresses get no mail.
		if target.Identity.UserID > 0 {
			go func() {
				sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
				defer cancel()
				if err := m.deliver(sendCtx, letter, target.Intent, subject, email, content); err != nil {
					common.SysError(common.LogText("Password reset email submission failed"))
				}
			}()
		}
		return letter.Token, nil
	}
	if err := m.deliver(ctx, letter, target.Intent, subject, email, content); err != nil {
		return "", err
	}
	return letter.Token, nil
}

// A timeout, a missing credential or a rate limit never authorizes another send.
func mailQuotaExhausted(status common.EmailDeliveryStatus, err error) bool {
	return status == common.EmailQuotaExceeded ||
		(status == common.EmailNotSubmitted && errors.Is(err, ErrRegistrationMailLimited))
}

func (m RegistrationMail) deliver(ctx context.Context, letter *model.RegistrationEmail, intent, subject, email, content string) error {
	primary, err := m.submit(ctx, intent, "resend", m.Resend, letter.DeliveryID, subject, email, content)
	var backup, ses common.EmailDeliveryStatus
	if m.Backup.Send != nil && ctx.Err() == nil && mailQuotaExhausted(primary, err) {
		backup, err = m.submit(ctx, intent, "backup", m.Backup, letter.DeliveryID, subject, email, content)
		if m.SES.Send != nil && ctx.Err() == nil && mailQuotaExhausted(backup, err) {
			ses, err = m.submit(ctx, intent, "ses", m.SES, letter.DeliveryID, subject, email, content)
		}
	}
	// Even a disconnected browser must leave a durable submission outcome.
	audit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if recordErr := model.RecordRegistrationDelivery(audit, letter, primary, backup, ses); recordErr != nil {
		return ErrRegistrationMailUnavailable
	}
	if mailQuotaExhausted(cmp.Or(ses, backup, primary), err) {
		return ErrMailCapacityExhausted
	}
	if err != nil {
		return ErrRegistrationMailUnavailable
	}
	return nil
}

// Confirm binds the code to the original browser and address. The caller
// must create the account for the verified address using the supplied tx.
func (m RegistrationMail) Confirm(ctx context.Context, address string, ip netip.Addr, token, code string, create func(*gorm.DB, string) error) error {
	return m.ConfirmFor(ctx, model.EmailCodeTarget{Intent: model.EmailSignup}, address, ip, token, code, create)
}
func (m RegistrationMail) ConfirmFor(ctx context.Context, target model.EmailCodeTarget, address string, ip netip.Addr, token, code string, create func(*gorm.DB, string) error) error {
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
	return model.ConsumeEmailCode(ctx, target, email, token, code, create)
}
