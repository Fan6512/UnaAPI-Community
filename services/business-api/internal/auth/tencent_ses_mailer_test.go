package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	tencenterrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
	ses "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ses/v20201002"
)

type fakeTencentSESClient struct {
	request  *ses.SendEmailRequest
	response *ses.SendEmailResponse
	err      error
}

func (f *fakeTencentSESClient) SendEmailWithContext(_ context.Context, request *ses.SendEmailRequest) (*ses.SendEmailResponse, error) {
	f.request = request
	return f.response, f.err
}

func TestTencentSESMailerSendsTemplateWithoutLoggingSecrets(t *testing.T) {
	var output bytes.Buffer
	client := &fakeTencentSESClient{response: &ses.SendEmailResponse{Response: &ses.SendEmailResponseParams{
		MessageId: common.StringPtr("message-123"), RequestId: common.StringPtr("request-456"),
	}}}
	mailer, err := newTencentSESMailer(TencentSESConfig{
		FromAddress: "noreply@notify.unaapi.test", FromName: "UnaAPI",
		VerificationTemplateID: 1001, PasswordResetTemplateID: 1002,
		Timeout: time.Second, Logger: slog.New(slog.NewJSONHandler(&output, nil)),
	}, client)
	if err != nil {
		t.Fatal(err)
	}
	ctx := withRequestID(context.Background(), "app-request-1")
	if err := mailer.SendVerificationCode(ctx, "user@example.com", "123456", 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if client.request == nil || client.request.Template == nil {
		t.Fatal("expected Tencent SES template request")
	}
	if client.request.FromEmailAddress == nil {
		t.Fatal("missing sender")
	}
	sender, err := mail.ParseAddress(*client.request.FromEmailAddress)
	if err != nil || sender.Name != "UnaAPI" || sender.Address != "noreply@notify.unaapi.test" {
		t.Fatalf("unexpected sender: value=%q parsed=%+v err=%v", *client.request.FromEmailAddress, sender, err)
	}
	if client.request.Template.TemplateID == nil || *client.request.Template.TemplateID != 1001 {
		t.Fatalf("unexpected template ID: %v", client.request.Template.TemplateID)
	}
	if client.request.Template.TemplateData == nil || *client.request.Template.TemplateData != `{"code":"123456"}` {
		t.Fatalf("unexpected template data: %v", client.request.Template.TemplateData)
	}
	logText := output.String()
	for _, secret := range []string{"123456", "user@example.com"} {
		if strings.Contains(logText, secret) {
			t.Fatalf("sensitive value leaked to log: %q", secret)
		}
	}
	for _, expected := range []string{"email_delivery_succeeded", "app-request-1", "message-123", "request-456", "u***@example.com"} {
		if !strings.Contains(logText, expected) {
			t.Fatalf("missing structured log field %q in %s", expected, logText)
		}
	}
}

func TestTencentSESMailerSendsPasswordResetTokenOnly(t *testing.T) {
	var output bytes.Buffer
	client := &fakeTencentSESClient{response: &ses.SendEmailResponse{Response: &ses.SendEmailResponseParams{
		MessageId: common.StringPtr("message-reset"), RequestId: common.StringPtr("request-reset"),
	}}}
	mailer, err := newTencentSESMailer(TencentSESConfig{
		FromAddress: "noreply@notify.unaapi.test", FromName: "UnaAPI",
		VerificationTemplateID: 1001, PasswordResetTemplateID: 1002,
		Timeout: time.Second, Logger: slog.New(slog.NewJSONHandler(&output, nil)),
	}, client)
	if err != nil {
		t.Fatal(err)
	}

	resetURL := "https://unaapi.com/reset-password?token=pr_abc123"
	if err := mailer.SendPasswordReset(context.Background(), "user@example.com", resetURL, 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	if client.request == nil || client.request.Template == nil {
		t.Fatal("expected Tencent SES template request")
	}
	if client.request.Template.TemplateID == nil || *client.request.Template.TemplateID != 1002 {
		t.Fatalf("unexpected template ID: %v", client.request.Template.TemplateID)
	}
	if client.request.Template.TemplateData == nil || *client.request.Template.TemplateData != `{"token":"pr_abc123"}` {
		t.Fatalf("unexpected template data: %v", client.request.Template.TemplateData)
	}
	if strings.Contains(*client.request.Template.TemplateData, "reset_url") || strings.Contains(*client.request.Template.TemplateData, "https://unaapi.com") {
		t.Fatalf("password reset template data must not contain a full URL: %s", *client.request.Template.TemplateData)
	}

	logText := output.String()
	for _, secret := range []string{"pr_abc123", resetURL, "user@example.com"} {
		if strings.Contains(logText, secret) {
			t.Fatalf("sensitive value leaked to log: %q", secret)
		}
	}
	if !strings.Contains(logText, "password_reset") {
		t.Fatalf("missing password reset purpose in log: %s", logText)
	}
}

func TestTencentSESMailerRejectsPasswordResetURLWithoutToken(t *testing.T) {
	for _, resetURL := range []string{
		"",
		"/reset-password?token=pr_abc123",
		"https://unaapi.com/reset-password",
		"https://unaapi.com/reset-password?token=",
		"https://unaapi.com/reset-password?token=pr_%20abc",
	} {
		t.Run(resetURL, func(t *testing.T) {
			client := &fakeTencentSESClient{}
			mailer, err := newTencentSESMailer(TencentSESConfig{
				FromAddress:            "noreply@notify.unaapi.test",
				VerificationTemplateID: 1001, PasswordResetTemplateID: 1002,
			}, client)
			if err != nil {
				t.Fatal(err)
			}
			if err := mailer.SendPasswordReset(context.Background(), "user@example.com", resetURL, 30*time.Minute); !errors.Is(err, ErrInvalidResetToken) {
				t.Fatalf("expected invalid reset token, got %v", err)
			}
			if client.request != nil {
				t.Fatalf("invalid reset URL must not call Tencent SES")
			}
		})
	}
}

func TestTencentSESMailerMapsProviderFailure(t *testing.T) {
	client := &fakeTencentSESClient{err: &tencenterrors.TencentCloudSDKError{Code: "RequestLimitExceeded", RequestId: "provider-request"}}
	mailer, err := newTencentSESMailer(TencentSESConfig{
		FromAddress: "noreply@notify.unaapi.test", VerificationTemplateID: 1001,
		PasswordResetTemplateID: 1002, Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	}, client)
	if err != nil {
		t.Fatal(err)
	}
	if err := mailer.SendVerificationCode(context.Background(), "user@example.com", "123456", time.Minute); !errors.Is(err, ErrEmailDeliveryUnavailable) {
		t.Fatalf("expected delivery unavailable, got %v", err)
	}
}
