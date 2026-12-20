package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
)

var brevoClient = &http.Client{
	Timeout:       20 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type brevoMailer struct {
	key    string
	sender *mail.Address
	client *http.Client
}

// https://developers.brevo.com/reference/send-transac-email
// Never log request/response bodies or transport errors containing secrets.
func (m brevoMailer) send(ctx context.Context, id uuid.UUID, subject, receiver, content string) (common.EmailDeliveryStatus, error) {
	if id == uuid.Nil || ctx.Err() != nil {
		return common.EmailNotSubmitted, ErrRegistrationMailUnavailable
	}
	payload, err := common.Marshal(map[string]any{
		"sender":  map[string]string{"email": m.sender.Address, "name": m.sender.Name},
		"to":      []map[string]string{{"email": receiver}},
		"subject": subject, "htmlContent": content,
	})
	if err != nil {
		return common.EmailNotSubmitted, ErrRegistrationMailUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.brevo.com/v3/smtp/email", bytes.NewReader(payload))
	if err != nil {
		return common.EmailNotSubmitted, ErrRegistrationMailUnavailable
	}
	req.Header.Set("api-key", m.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.client.Do(req)
	if err != nil {
		common.SysError(common.LogText("Brevo submission outcome unknown"))
		return common.EmailSubmissionUnknown, ErrRegistrationMailUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusPaymentRequired {
		var failure struct {
			Code string `json:"code"`
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
		if err == nil && len(body) <= 4096 && common.Unmarshal(body, &failure) == nil && failure.Code == "not_enough_credits" {
			return common.EmailQuotaExceeded, ErrRegistrationMailUnavailable
		}
	}
	if resp.StatusCode == http.StatusCreated {
		var result struct {
			MessageID string `json:"messageId"`
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
		if err == nil && len(body) <= 4096 && common.Unmarshal(body, &result) == nil && strings.TrimSpace(result.MessageID) != "" {
			return common.EmailAccepted, nil
		}
	}
	common.SysError(common.LogText("Brevo submission failed or unconfirmed (HTTP %d)", resp.StatusCode))
	if resp.StatusCode >= 300 && resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusConflict {
		return common.EmailRejected, ErrRegistrationMailUnavailable
	}
	return common.EmailSubmissionUnknown, ErrRegistrationMailUnavailable
}
