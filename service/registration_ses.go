package service

import (
	"context"
	"errors"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"
	"github.com/aws/smithy-go/logging"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/google/uuid"
)

var sesHTTPClient = &http.Client{
	Timeout:       15 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type sesMailer struct {
	client *sesv2.Client
	from   string
}

// Mount ses.json only on nodes authorized for paid delivery. Never inherit
// ambient AWS credentials or endpoints from unrelated gateway providers.
func sesAccountChannel(dir string) RegistrationMailChannel {
	raw, err := os.ReadFile(filepath.Join(dir, "ses.json"))
	if errors.Is(err, os.ErrNotExist) {
		return RegistrationMailChannel{}
	}
	cfg := struct {
		Key     string `json:"access_key_id"`
		Secret  string `json:"secret_access_key"`
		From    string `json:"from"`
		Daily   int    `json:"daily_limit"`
		Monthly int    `json:"monthly_limit"`
	}{Daily: 1000, Monthly: 30000}
	if err != nil || common.Unmarshal(raw, &cfg) != nil ||
		cfg.Key == "" || cfg.Secret == "" || strings.ContainsAny(cfg.Key+cfg.Secret, " \t\r\n\x00") ||
		cfg.Daily < 1 || cfg.Monthly < 1 {
		common.SysError(common.LogText("SES backup configuration unavailable"))
		return RegistrationMailChannel{}
	}
	sender, err := mail.ParseAddress(cfg.From)
	if err != nil || !strings.HasSuffix(strings.ToLower(sender.Address), "@starlace-ai.com") {
		common.SysError(common.LogText("SES backup configuration unavailable"))
		return RegistrationMailChannel{}
	}
	if sender.Name == "" {
		sender.Name = common.SystemName
	}
	client := sesv2.New(sesv2.Options{
		Region:      "ap-southeast-1",
		Credentials: credentials.NewStaticCredentialsProvider(cfg.Key, cfg.Secret, ""),
		HTTPClient:  sesHTTPClient,
		// SendEmail has no idempotency token. A lost response may mean delivery.
		Retryer: aws.NopRetryer{},
		Logger:  logging.Nop{},
	})
	m := sesMailer{from: sender.String(), client: client}
	return RegistrationMailChannel{
		Send:       m.send,
		DailyLimit: cfg.Daily, MonthlyLimit: cfg.Monthly,
		SignupDaily: cfg.Daily - cfg.Daily/6, SignupMonthly: cfg.Monthly - cfg.Monthly/6,
	}
}

func (m sesMailer) send(ctx context.Context, id uuid.UUID, subject, receiver, content string) (common.EmailDeliveryStatus, error) {
	if id == uuid.Nil || ctx.Err() != nil {
		return common.EmailNotSubmitted, ErrRegistrationMailUnavailable
	}
	result, err := m.client.SendEmail(ctx, &sesv2.SendEmailInput{
		FromEmailAddress: aws.String(m.from),
		Destination:      &types.Destination{ToAddresses: []string{receiver}},
		Content: &types.EmailContent{Simple: &types.Message{
			Subject: &types.Content{Charset: aws.String("UTF-8"), Data: aws.String(subject)},
			Body:    &types.Body{Html: &types.Content{Charset: aws.String("UTF-8"), Data: aws.String(content)}},
		}},
	})
	if err == nil && result != nil && strings.TrimSpace(aws.ToString(result.MessageId)) != "" {
		return common.EmailAccepted, nil
	}
	// SDK errors may include addresses or submitted content.
	var resp *smithyhttp.ResponseError
	if errors.As(err, &resp) {
		if code := resp.HTTPStatusCode(); code >= 400 && code < 500 && code != http.StatusRequestTimeout && code != http.StatusConflict {
			common.SysError(common.LogText("SES submission rejected"))
			return common.EmailRejected, ErrRegistrationMailUnavailable
		}
	}
	common.SysError(common.LogText("SES submission outcome unknown"))
	return common.EmailSubmissionUnknown, ErrRegistrationMailUnavailable
}
