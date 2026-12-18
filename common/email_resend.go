package common

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
)

// EmailDeliveryStatus records submission to a provider, not delivery to an inbox.
type EmailDeliveryStatus string

const (
	EmailNotSubmitted      EmailDeliveryStatus = "not_submitted"
	EmailAccepted          EmailDeliveryStatus = "accepted"
	EmailQuotaExceeded     EmailDeliveryStatus = "quota_exceeded"
	EmailRejected          EmailDeliveryStatus = "rejected"
	EmailSubmissionUnknown EmailDeliveryStatus = "unknown"
)

type ResendMailer struct {
	apiKey string
	from   string
}

func NewResendMailer(apiKey, from string) ResendMailer {
	return ResendMailer{apiKey: apiKey, from: from}
}

var resendEmailClient = &http.Client{
	Timeout: 20 * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// ValidateResendConfiguration is shared by provider activation and delivery.
// It checks local configuration only; saving settings never sends an email.
func ValidateResendConfiguration(apiKey, from string) error {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" || strings.ContainsAny(apiKey, "\r\n\x00") {
		return NewMessage("Resend API key is not configured or invalid")
	}
	if strings.ContainsAny(from, "\r\n\x00") {
		return NewMessage("Resend sender address is not configured or invalid")
	}
	if _, err := mail.ParseAddress(strings.TrimSpace(from)); err != nil {
		return NewMessage("Resend sender address is not configured or invalid")
	}
	return nil
}

// API contract: https://resend.com/docs/api-reference/emails/send-email
// OWASP Authentication / Session Management / Forgot Password cheat sheets:
// do not expose credentials, verification codes or reset links in errors/logs.
// This transport does not change token expiry, single-use or session rules.
func (m ResendMailer) Send(ctx context.Context, deliveryID uuid.UUID, subject, receiver, content string) (EmailDeliveryStatus, error) {
	if deliveryID == uuid.Nil {
		return EmailNotSubmitted, NewMessage("Resend request failed")
	}
	if err := ValidateResendConfiguration(m.apiKey, m.from); err != nil {
		return EmailNotSubmitted, err
	}
	sender, _ := mail.ParseAddress(strings.TrimSpace(m.from))
	if sender.Name == "" {
		sender.Name = SystemName
	}
	to := make([]string, 0)
	for address := range strings.SplitSeq(receiver, ";") {
		recipient, err := mail.ParseAddress(strings.TrimSpace(address))
		if err != nil || len(to) >= 50 {
			return EmailRejected, NewMessage("Invalid email address")
		}
		to = append(to, recipient.Address)
	}
	payload, err := Marshal(struct {
		From    string   `json:"from"`
		To      []string `json:"to"`
		Subject string   `json:"subject"`
		HTML    string   `json:"html"`
	}{sender.String(), to, subject, content})
	if err != nil {
		return EmailNotSubmitted, NewMessage("Resend request failed")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.resend.com/emails", bytes.NewReader(payload))
	if err != nil {
		return EmailNotSubmitted, NewMessage("Resend request failed")
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(m.apiKey))
	req.Header.Set("Idempotency-Key", deliveryID.String())
	req.Header.Set("Content-Type", "application/json")
	resp, err := resendEmailClient.Do(req)
	if err != nil {
		// Transport errors and provider bodies can echo credentials or content.
		SysError(LogText("Resend submission outcome unknown"))
		return EmailSubmissionUnknown, NewMessage("Resend request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		status := EmailSubmissionUnknown
		switch {
		case resp.StatusCode == http.StatusTooManyRequests:
			// Rate limiting also returns 429. Only explicit sending-quota errors
			// are eligible for a separately authorized backup.
			var failure struct {
				Name string `json:"name"`
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
			if err == nil && len(body) <= 4096 && Unmarshal(body, &failure) == nil {
				switch failure.Name {
				case "daily_quota_exceeded", "monthly_quota_exceeded":
					status = EmailQuotaExceeded
				case "rate_limit_exceeded":
					status = EmailRejected
				}
			}
		case resp.StatusCode >= 400 && resp.StatusCode < 500 &&
			resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusConflict:
			status = EmailRejected
		}
		SysError(LogText("Resend submission failed (HTTP %d, outcome %s)", resp.StatusCode, status))
		return status, NewMessage("Resend email delivery failed (HTTP {{status}})", map[string]any{"status": resp.StatusCode})
	}
	var result struct {
		ID string `json:"id"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(body) > 4096 || Unmarshal(body, &result) != nil || strings.TrimSpace(result.ID) == "" {
		return EmailSubmissionUnknown, NewMessage("Invalid Resend delivery response")
	}
	return EmailAccepted, nil
}
