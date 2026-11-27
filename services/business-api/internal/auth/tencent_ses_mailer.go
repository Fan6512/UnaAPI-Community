package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	tencenterrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	ses "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ses/v20201002"
)

const tencentSESEndpoint = "ses.tencentcloudapi.com"

type TencentSESConfig struct {
	SecretID                string
	SecretKey               string
	Region                  string
	FromAddress             string
	FromName                string
	ReplyToAddress          string
	VerificationTemplateID  uint64
	PasswordResetTemplateID uint64
	Timeout                 time.Duration
	Logger                  *slog.Logger
}

type tencentSESClient interface {
	SendEmailWithContext(context.Context, *ses.SendEmailRequest) (*ses.SendEmailResponse, error)
}

type TencentSESMailer struct {
	client                  tencentSESClient
	from                    string
	replyTo                 string
	verificationTemplateID  uint64
	passwordResetTemplateID uint64
	timeout                 time.Duration
	logger                  *slog.Logger
}

func NewTencentSESMailer(config TencentSESConfig) (*TencentSESMailer, error) {
	config.SecretID = strings.TrimSpace(config.SecretID)
	config.SecretKey = strings.TrimSpace(config.SecretKey)
	if config.SecretID == "" || config.SecretKey == "" {
		return nil, errors.New("TENCENT_SES_SECRET_ID and TENCENT_SES_SECRET_KEY are required")
	}
	config.Region = strings.TrimSpace(config.Region)
	if config.Region == "" {
		return nil, errors.New("TENCENT_SES_REGION is required")
	}
	credential := common.NewCredential(config.SecretID, config.SecretKey)
	clientProfile := profile.NewClientProfile()
	clientProfile.HttpProfile.Endpoint = tencentSESEndpoint
	client, err := ses.NewClient(credential, config.Region, clientProfile)
	if err != nil {
		return nil, fmt.Errorf("initialize Tencent SES client: %w", err)
	}
	return newTencentSESMailer(config, client)
}

func newTencentSESMailer(config TencentSESConfig, client tencentSESClient) (*TencentSESMailer, error) {
	if client == nil {
		return nil, errors.New("Tencent SES client is required")
	}
	config.FromAddress = strings.TrimSpace(config.FromAddress)
	parsed, err := mail.ParseAddress(config.FromAddress)
	if err != nil || parsed.Address != config.FromAddress {
		return nil, fmt.Errorf("invalid TENCENT_SES_FROM_ADDRESS")
	}
	if config.VerificationTemplateID == 0 || config.PasswordResetTemplateID == 0 {
		return nil, errors.New("Tencent SES template IDs must be positive")
	}
	if config.Timeout == 0 {
		config.Timeout = 10 * time.Second
	}
	if config.Timeout <= 0 {
		return nil, errors.New("TENCENT_SES_TIMEOUT must be positive")
	}
	from := config.FromAddress
	if name := strings.TrimSpace(config.FromName); name != "" {
		from = (&mail.Address{Name: name, Address: config.FromAddress}).String()
	}
	replyTo := strings.TrimSpace(config.ReplyToAddress)
	if replyTo != "" {
		reply, err := mail.ParseAddress(replyTo)
		if err != nil || reply.Address != replyTo {
			return nil, errors.New("invalid TENCENT_SES_REPLY_TO_ADDRESS")
		}
	}
	logger := config.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &TencentSESMailer{
		client: client, from: from, replyTo: replyTo,
		verificationTemplateID:  config.VerificationTemplateID,
		passwordResetTemplateID: config.PasswordResetTemplateID,
		timeout:                 config.Timeout, logger: logger,
	}, nil
}

func (m *TencentSESMailer) SendVerificationCode(ctx context.Context, email, code string, _ time.Duration) error {
	if len(code) != 6 {
		return ErrInvalidVerifyCode
	}
	for _, value := range code {
		if value < '0' || value > '9' {
			return ErrInvalidVerifyCode
		}
	}
	return m.send(ctx, email, "UnaAPI 邮箱验证码", m.verificationTemplateID, map[string]string{"code": code}, "email_verification")
}

func (m *TencentSESMailer) SendPasswordReset(ctx context.Context, email, resetURL string, _ time.Duration) error {
	token, err := passwordResetTokenFromURL(resetURL)
	if err != nil {
		return err
	}
	return m.send(ctx, email, "重置 UnaAPI 登录密码", m.passwordResetTemplateID, map[string]string{"token": token}, "password_reset")
}

// 腾讯 SES 模板内固定重置链接域名与路径，变量只承载 token，避免审核拒绝完整链接变量。
func passwordResetTokenFromURL(resetURL string) (string, error) {
	resetURL = strings.TrimSpace(resetURL)
	if resetURL == "" {
		return "", ErrInvalidResetToken
	}
	parsed, err := url.Parse(resetURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", ErrInvalidResetToken
	}
	token := strings.TrimSpace(parsed.Query().Get("token"))
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", ErrInvalidResetToken
	}
	return token, nil
}

func (m *TencentSESMailer) send(ctx context.Context, recipient, subject string, templateID uint64, data map[string]string, purpose string) error {
	parsed, err := mail.ParseAddress(strings.TrimSpace(recipient))
	if err != nil || parsed.Address != strings.TrimSpace(recipient) {
		return fmt.Errorf("%w: invalid recipient", ErrValidation)
	}
	templateData, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("marshal Tencent SES template data: %w", err)
	}
	request := ses.NewSendEmailRequest()
	request.FromEmailAddress = common.StringPtr(m.from)
	request.Subject = common.StringPtr(subject)
	request.Destination = common.StringPtrs([]string{parsed.Address})
	request.Template = &ses.Template{TemplateID: common.Uint64Ptr(templateID), TemplateData: common.StringPtr(string(templateData))}
	request.Unsubscribe = common.StringPtr("0")
	request.TriggerType = common.Uint64Ptr(1)
	if m.replyTo != "" {
		request.ReplyToAddresses = common.StringPtr(m.replyTo)
	}

	started := time.Now()
	callCtx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	response, err := m.client.SendEmailWithContext(callCtx, request)
	latency := time.Since(started).Milliseconds()
	if err != nil {
		providerCode, providerRequestID := tencentSESError(err)
		m.logger.Error("腾讯云邮件发送失败",
			"event", "email_delivery_failed", "provider", "tencent_ses", "purpose", purpose,
			"request_id", requestIDFromContext(ctx), "recipient", maskEmail(parsed.Address),
			"template_id", templateID, "provider_code", providerCode,
			"provider_request_id", providerRequestID, "latency_ms", latency,
		)
		return fmt.Errorf("%w: provider_code=%s", ErrEmailDeliveryUnavailable, providerCode)
	}
	if response == nil || response.Response == nil || response.Response.MessageId == nil || strings.TrimSpace(*response.Response.MessageId) == "" {
		m.logger.Error("腾讯云邮件响应缺少消息标识",
			"event", "email_delivery_failed", "provider", "tencent_ses", "purpose", purpose,
			"request_id", requestIDFromContext(ctx), "recipient", maskEmail(parsed.Address),
			"template_id", templateID, "provider_code", "EMPTY_MESSAGE_ID", "latency_ms", latency,
		)
		return fmt.Errorf("%w: provider_code=EMPTY_MESSAGE_ID", ErrEmailDeliveryUnavailable)
	}
	providerRequestID := ""
	if response.Response.RequestId != nil {
		providerRequestID = strings.TrimSpace(*response.Response.RequestId)
	}
	m.logger.Info("腾讯云邮件发送成功",
		"event", "email_delivery_succeeded", "provider", "tencent_ses", "purpose", purpose,
		"request_id", requestIDFromContext(ctx), "recipient", maskEmail(parsed.Address),
		"template_id", templateID, "message_id", strings.TrimSpace(*response.Response.MessageId),
		"provider_request_id", providerRequestID, "latency_ms", latency,
	)
	return nil
}

func tencentSESError(err error) (string, string) {
	var sdkErr *tencenterrors.TencentCloudSDKError
	if errors.As(err, &sdkErr) {
		return strings.TrimSpace(sdkErr.Code), strings.TrimSpace(sdkErr.RequestId)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "CONTEXT_DEADLINE_EXCEEDED", ""
	}
	if errors.Is(err, context.Canceled) {
		return "CONTEXT_CANCELED", ""
	}
	return "CLIENT_ERROR", ""
}

func maskEmail(value string) string {
	parts := strings.SplitN(value, "@", 2)
	if len(parts) != 2 || parts[0] == "" {
		return "***"
	}
	return string([]rune(parts[0])[0]) + "***@" + parts[1]
}

var _ Mailer = (*TencentSESMailer)(nil)
