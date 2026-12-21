package service

import (
	"context"
	"errors"
	"html"
	"net/mail"
	"os"
	"path/filepath"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
)

// Only the master schedules mail. Both gateways advance the same per-key
// timestamp, even if an earlier request finishes recording out of order.
var recordMailActivity = redis.NewScript(`
if tonumber(ARGV[1]) > tonumber(redis.call('HGET', KEYS[1], 'last') or '0') then
    redis.call('HSET', KEYS[1], 'last', ARGV[1])
end
return 1
`)

// Reserve before network I/O. A crash or ambiguous response leaves the
// attempt on hold until a later, confirmed use. Definite failures can retry
// on the next local day. A renewal reminder has its own key per expiry date.
var claimMaintenanceMail = redis.NewScript(`
local key = KEYS[1]
local now, day, days, initial = tonumber(ARGV[1]), ARGV[2], tonumber(ARGV[3]), tonumber(ARGV[4])
local last = tonumber(redis.call('HGET', key, 'last') or '0')
local result = redis.call('HGET', key, 'result')
local attempt = tonumber(redis.call('HGET', key, 'attempt') or '0')
if days > 0 then
    if last == 0 then
        last = initial > 0 and initial or now
        redis.call('HSET', key, 'last', last)
    end
    if result == 'accepted' then last = math.max(last, attempt) end
    if now - last < days * 86400 then return 0 end
elseif result == 'accepted' then
    return 0
end
if redis.call('HGET', key, 'day') == day then return 0 end
if result == 'unknown' and attempt >= last then return -1 end
redis.call('HSET', key, 'attempt', now, 'day', day, 'result', 'unknown')
return 1
`)

var mailZone = time.FixedZone("UTC+8", 8*60*60)

// Optional EMAIL_AUTH_DIR/maintenance.json. Initial Unix times are only for
// migration from an existing sender and can be removed after the first run.
type mailMaintenanceConfig struct {
	To            string `json:"to"`
	Language      string `json:"language"`
	BrevoExpires  string `json:"brevo_expires_on"`
	ResendInitial int64  `json:"resend_initial"`
	BrevoInitial  int64  `json:"brevo_initial"`
}

// RunMailMaintenance catches up after a restart and then runs at 10:00 UTC+8.
func RunMailMaintenance() {
	dir := os.Getenv("EMAIL_AUTH_DIR")
	if !common.IsMasterNode || dir == "" {
		return
	}
	for {
		now := time.Now().In(mailZone)
		check := time.Date(now.Year(), now.Month(), now.Day(), 10, 0, 0, 0, mailZone)
		if now.Before(check) {
			time.Sleep(time.Until(check))
			continue
		}
		if !common.BackgroundJobs.Begin() {
			return
		}
		if err := checkMailMaintenance(filepath.Join(dir, "maintenance.json"), now); err != nil {
			common.SysError(common.LogText("Mail maintenance check failed"))
		}
		common.BackgroundJobs.Done()
		time.Sleep(time.Until(check.AddDate(0, 0, 1)))
	}
}

func checkMailMaintenance(path string, now time.Time) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var cfg mailMaintenanceConfig
	if err != nil || common.Unmarshal(data, &cfg) != nil {
		return ErrRegistrationMailUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	if err := accountMailChannels().maintainMail(ctx, cfg, now); err != nil {
		return err
	}
	common.SysLog(common.LogText("Daily mail maintenance check completed"))
	return nil
}

func (m RegistrationMail) remindBrevoExpiry(ctx context.Context, cfg mailMaintenanceConfig, now time.Time) error {
	if cfg.BrevoExpires == "" {
		return nil
	}
	expiry, err := time.ParseInLocation(time.DateOnly, cfg.BrevoExpires, mailZone)
	if err != nil {
		return err
	}
	// Clamp month ends, e.g. March 31 -> February 28.
	prev := time.Date(expiry.Year(), expiry.Month(), 0, 0, 0, 0, 0, mailZone)
	remind := time.Date(prev.Year(), prev.Month(), min(prev.Day(), expiry.Day()), 10, 0, 0, 0, mailZone)
	if now.Before(remind) || !now.Before(expiry.AddDate(0, 0, 1)) {
		return nil
	}
	args := map[string]any{"SystemName": common.SystemName, "Date": cfg.BrevoExpires}
	return m.sendMaintenance(ctx, now, cfg.To, maintenanceMail{
		key:      "mail:expiry:brevo:" + common.GenerateHMAC(cfg.BrevoExpires),
		provider: "resend", channel: m.Resend,
		subject: i18n.Translate(cfg.Language, i18n.MsgMailExpirySubject, args),
		body:    i18n.Translate(cfg.Language, i18n.MsgMailExpiryBody, args),
	})
}

type maintenanceMail struct {
	key, provider, subject, body string
	channel                      RegistrationMailChannel
	days                         int
	initial                      int64
}

func (m RegistrationMail) maintainMail(ctx context.Context, cfg mailMaintenanceConfig, now time.Time) error {
	to, err := mail.ParseAddress(cfg.To)
	if err != nil || to.Address != cfg.To || m.Redis == nil {
		return ErrRegistrationMailUnavailable
	}
	now = now.In(mailZone)
	if now.Hour() < 10 {
		return nil
	}
	day := now.Format(time.DateOnly)
	checkErr := m.remindBrevoExpiry(ctx, cfg, now)
	for _, probe := range []struct {
		name, provider string
		channel        RegistrationMailChannel
		days           int
		initial        int64
	}{
		{"Resend", "resend", m.Resend, 25, cfg.ResendInitial},
		{"Brevo", "backup", m.Backup, 83, cfg.BrevoInitial},
	} {
		if probe.channel.Send == nil || probe.channel.activityKey == "" || probe.initial < 0 || probe.initial > now.Unix() {
			checkErr = ErrRegistrationMailUnavailable
			continue
		}
		args := map[string]any{"SystemName": common.SystemName, "Provider": probe.name, "Days": probe.days, "Date": day}
		err := m.sendMaintenance(ctx, now, cfg.To, maintenanceMail{
			key: probe.channel.activityKey, provider: probe.provider, channel: probe.channel,
			days: probe.days, initial: probe.initial,
			subject: i18n.Translate(cfg.Language, i18n.MsgMailProbeSubject, args),
			body:    i18n.Translate(cfg.Language, i18n.MsgMailProbeBody, args),
		})
		checkErr = errors.Join(checkErr, err)
	}
	return checkErr
}

func (m RegistrationMail) sendMaintenance(ctx context.Context, now time.Time, to string, msg maintenanceMail) error {
	claimed, err := claimMaintenanceMail.Run(ctx, m.Redis, []string{msg.key}, now.Unix(), now.Format(time.DateOnly), msg.days, msg.initial).Int()
	if err != nil || claimed == 0 {
		return err
	}
	if claimed < 0 {
		return ErrRegistrationMailUnavailable
	}
	id := uuid.New()
	content := "<p>" + html.EscapeString(msg.body) + "</p>"
	status, err := m.submit(ctx, "", msg.provider, msg.channel, id, msg.subject, to, content)
	// Only reminders may switch channels, and only on definite failure.
	if msg.days == 0 && err != nil && status != common.EmailSubmissionUnknown && ctx.Err() == nil {
		msg.provider = "backup"
		status, err = m.submit(ctx, "", msg.provider, m.Backup, id, msg.subject, to, content)
	}
	if m.Redis.HSet(ctx, msg.key, "result", string(status)).Err() != nil || err != nil || status != common.EmailAccepted {
		return ErrRegistrationMailUnavailable
	}
	common.SysLog(common.LogText("Mail maintenance message accepted: %s", msg.provider))
	return nil
}
