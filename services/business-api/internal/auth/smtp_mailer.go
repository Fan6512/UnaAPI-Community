package auth

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"
)

// SMTPConfig configures outbound UnaAPI account emails.
type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	FromName string
	TLSMode  string
	Timeout  time.Duration
}

type SMTPMailer struct{ config SMTPConfig }

func NewSMTPMailer(config SMTPConfig) (*SMTPMailer, error) {
	config.Host = strings.TrimSpace(config.Host)
	config.Username = strings.TrimSpace(config.Username)
	config.From = strings.TrimSpace(config.From)
	config.FromName = strings.TrimSpace(config.FromName)
	config.TLSMode = strings.ToLower(strings.TrimSpace(config.TLSMode))
	if config.Host == "" || config.From == "" {
		return nil, errors.New("SMTP_HOST and SMTP_FROM are required")
	}
	if config.Port < 1 || config.Port > 65535 {
		return nil, errors.New("SMTP_PORT must be between 1 and 65535")
	}
	if config.TLSMode == "" {
		config.TLSMode = "starttls"
	}
	if config.TLSMode != "starttls" && config.TLSMode != "tls" && config.TLSMode != "none" {
		return nil, errors.New("SMTP_TLS_MODE must be starttls, tls, or none")
	}
	if config.Timeout <= 0 {
		config.Timeout = 10 * time.Second
	}
	if config.FromName == "" {
		config.FromName = "UnaAPI"
	}
	for name, value := range map[string]string{"SMTP_HOST": config.Host, "SMTP_USERNAME": config.Username, "SMTP_FROM": config.From, "SMTP_FROM_NAME": config.FromName} {
		if hasHeaderInjection(value) {
			return nil, fmt.Errorf("%s contains a line break", name)
		}
	}
	if _, err := mail.ParseAddress(config.From); err != nil {
		return nil, fmt.Errorf("invalid SMTP_FROM: %w", err)
	}
	return &SMTPMailer{config: config}, nil
}

func (m *SMTPMailer) SendVerificationCode(ctx context.Context, email, code string, expiresIn time.Duration) error {
	subject := "UnaAPI 邮箱验证码"
	plain := fmt.Sprintf("你的 UnaAPI 邮箱验证码是：%s\n\n验证码将在 %s 后失效。若非本人操作，请忽略本邮件。", code, humanDuration(expiresIn))
	html := fmt.Sprintf("<p>你的 UnaAPI 邮箱验证码是：</p><p style=\"font-size:28px;font-weight:700;letter-spacing:6px\">%s</p><p>验证码将在 %s 后失效。若非本人操作，请忽略本邮件。</p>", code, humanDuration(expiresIn))
	return m.send(ctx, email, subject, plain, html)
}

func (m *SMTPMailer) SendPasswordReset(ctx context.Context, email, resetURL string, expiresIn time.Duration) error {
	subject := "重置 UnaAPI 登录密码"
	plain := fmt.Sprintf("请打开下面的链接重置 UnaAPI 登录密码：\n%s\n\n链接将在 %s 后失效且只能使用一次。若非本人操作，请忽略本邮件。", resetURL, humanDuration(expiresIn))
	html := fmt.Sprintf("<p>请点击下方链接重置 UnaAPI 登录密码：</p><p><a href=\"%s\">重置登录密码</a></p><p>链接将在 %s 后失效且只能使用一次。若非本人操作，请忽略本邮件。</p>", htmlEscape(resetURL), humanDuration(expiresIn))
	return m.send(ctx, email, subject, plain, html)
}

func (m *SMTPMailer) send(ctx context.Context, recipient, subject, plain, html string) error {
	if hasHeaderInjection(recipient) || hasHeaderInjection(subject) {
		return errors.New("mail header contains a line break")
	}
	if _, err := mail.ParseAddress(recipient); err != nil {
		return fmt.Errorf("invalid recipient: %w", err)
	}
	address := net.JoinHostPort(m.config.Host, fmt.Sprintf("%d", m.config.Port))
	connection, err := m.dial(ctx, address)
	if err != nil {
		return fmt.Errorf("connect smtp: %w", err)
	}
	defer connection.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = connection.SetDeadline(deadline)
	} else {
		_ = connection.SetDeadline(time.Now().Add(m.config.Timeout))
	}
	client, err := smtp.NewClient(connection, m.config.Host)
	if err != nil {
		return fmt.Errorf("initialize smtp client: %w", err)
	}
	defer client.Close()
	if m.config.TLSMode == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("smtp server does not advertise STARTTLS")
		}
		if err := client.StartTLS(m.tlsConfig()); err != nil {
			return fmt.Errorf("start smtp tls: %w", err)
		}
	}
	if m.config.Username != "" {
		if ok, _ := client.Extension("AUTH"); !ok {
			return errors.New("smtp server does not advertise AUTH")
		}
		if err := client.Auth(smtp.PlainAuth("", m.config.Username, m.config.Password, m.config.Host)); err != nil {
			return fmt.Errorf("authenticate smtp: %w", err)
		}
	}
	if err := client.Mail(m.config.From); err != nil {
		return fmt.Errorf("set smtp sender: %w", err)
	}
	if err := client.Rcpt(recipient); err != nil {
		return fmt.Errorf("set smtp recipient: %w", err)
	}
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("start smtp body: %w", err)
	}
	message := buildMIMEMessage(m.config.FromName, m.config.From, recipient, subject, plain, html)
	if _, err := writer.Write([]byte(message)); err != nil {
		_ = writer.Close()
		return fmt.Errorf("write smtp body: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("finish smtp body: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("quit smtp: %w", err)
	}
	return nil
}

func (m *SMTPMailer) dial(ctx context.Context, address string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: m.config.Timeout}
	if m.config.TLSMode == "tls" {
		return (&tls.Dialer{NetDialer: dialer, Config: m.tlsConfig()}).DialContext(ctx, "tcp", address)
	}
	return dialer.DialContext(ctx, "tcp", address)
}
func (m *SMTPMailer) tlsConfig() *tls.Config {
	return &tls.Config{ServerName: m.config.Host, MinVersion: tls.VersionTLS12}
}

func buildMIMEMessage(fromName, from, recipient, subject, plain, html string) string {
	boundary := "unaapi-alternative-boundary"
	var value strings.Builder
	headers := textproto.MIMEHeader{}
	headers.Set("From", (&mail.Address{Name: fromName, Address: from}).String())
	headers.Set("To", recipient)
	headers.Set("Subject", mime.QEncoding.Encode("UTF-8", subject))
	headers.Set("MIME-Version", "1.0")
	headers.Set("Content-Type", "multipart/alternative; boundary="+boundary)
	writer := bufio.NewWriter(&value)
	for _, key := range []string{"From", "To", "Subject", "MIME-Version", "Content-Type"} {
		fmt.Fprintf(writer, "%s: %s\r\n", key, headers.Get(key))
	}
	fmt.Fprint(writer, "\r\n")
	fmt.Fprintf(writer, "--%s\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s\r\n", boundary, normalizeBody(plain))
	fmt.Fprintf(writer, "--%s\r\nContent-Type: text/html; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s\r\n", boundary, normalizeBody(html))
	fmt.Fprintf(writer, "--%s--\r\n", boundary)
	_ = writer.Flush()
	return value.String()
}
func hasHeaderInjection(value string) bool { return strings.ContainsAny(value, "\r\n") }
func normalizeBody(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\n", "\r\n")
}
func htmlEscape(value string) string {
	return strings.NewReplacer("&", "&amp;", "\"", "&quot;", "'", "&#39;", "<", "&lt;", ">", "&gt;").Replace(value)
}
func humanDuration(value time.Duration) string {
	if value%time.Hour == 0 && value >= time.Hour {
		return fmt.Sprintf("%d 小时", int(value/time.Hour))
	}
	return fmt.Sprintf("%d 分钟", int(value/time.Minute))
}

var _ Mailer = (*SMTPMailer)(nil)
