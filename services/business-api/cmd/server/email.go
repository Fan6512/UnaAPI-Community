package main

import (
	"errors"
	"log"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
)

func openMailer() (auth.Mailer, error) {
	provider := strings.ToLower(strings.TrimSpace(os.Getenv("EMAIL_PROVIDER")))
	if provider == "" {
		// 兼容既有本地 SMTP 配置；生产环境应显式选择邮件供应商。
		if strings.TrimSpace(os.Getenv("SMTP_HOST")) != "" || strings.TrimSpace(os.Getenv("SMTP_FROM")) != "" {
			provider = "smtp"
		} else {
			provider = "disabled"
		}
	}
	switch provider {
	case "disabled":
		return nil, nil
	case "smtp":
		return openSMTPMailer()
	case "tencent-ses":
		verificationTemplateID, err := requiredUint64Env("TENCENT_SES_VERIFICATION_TEMPLATE_ID")
		if err != nil {
			return nil, err
		}
		passwordResetTemplateID, err := requiredUint64Env("TENCENT_SES_PASSWORD_RESET_TEMPLATE_ID")
		if err != nil {
			return nil, err
		}
		secretID, err := secretEnvOrFile("TENCENT_SES_SECRET_ID", "TENCENT_SES_SECRET_ID_FILE")
		if err != nil {
			return nil, err
		}
		secretKey, err := secretEnvOrFile("TENCENT_SES_SECRET_KEY", "TENCENT_SES_SECRET_KEY_FILE")
		if err != nil {
			return nil, err
		}
		return auth.NewTencentSESMailer(auth.TencentSESConfig{
			SecretID:                secretID,
			SecretKey:               secretKey,
			Region:                  env("TENCENT_SES_REGION", "ap-guangzhou"),
			FromAddress:             strings.TrimSpace(os.Getenv("TENCENT_SES_FROM_ADDRESS")),
			FromName:                env("TENCENT_SES_FROM_NAME", "UnaAPI"),
			ReplyToAddress:          strings.TrimSpace(os.Getenv("TENCENT_SES_REPLY_TO_ADDRESS")),
			VerificationTemplateID:  verificationTemplateID,
			PasswordResetTemplateID: passwordResetTemplateID,
			Timeout:                 durationEnv("TENCENT_SES_TIMEOUT", 10*time.Second),
			Logger:                  slog.Default(),
		})
	default:
		return nil, errors.New("EMAIL_PROVIDER must be disabled, smtp, or tencent-ses")
	}
}

func openSMTPMailer() (auth.Mailer, error) {
	host := strings.TrimSpace(os.Getenv("SMTP_HOST"))
	from := strings.TrimSpace(os.Getenv("SMTP_FROM"))
	if host == "" || from == "" {
		return nil, errors.New("SMTP_HOST and SMTP_FROM must be configured together")
	}
	return auth.NewSMTPMailer(auth.SMTPConfig{
		Host:     host,
		Port:     intEnv("SMTP_PORT", 587),
		Username: strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
		Password: os.Getenv("SMTP_PASSWORD"),
		From:     from,
		FromName: env("SMTP_FROM_NAME", "UnaAPI"),
		TLSMode:  env("SMTP_TLS_MODE", "starttls"),
		Timeout:  durationEnv("SMTP_TIMEOUT", 10*time.Second),
	})
}

func secretEnvOrFile(valueKey, fileKey string) (string, error) {
	value := strings.TrimSpace(os.Getenv(valueKey))
	file := strings.TrimSpace(os.Getenv(fileKey))
	if value != "" && file != "" {
		return "", errors.New(valueKey + " and " + fileKey + " cannot both be set")
	}
	if file == "" {
		return value, nil
	}
	content, err := os.ReadFile(file)
	if err != nil {
		return "", errors.New("read " + fileKey + ": " + err.Error())
	}
	return strings.TrimSpace(string(content)), nil
}

func requiredUint64Env(key string) (uint64, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return 0, errors.New(key + " is required")
	}
	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil || parsed == 0 {
		return 0, errors.New(key + " must be a positive integer")
	}
	return parsed, nil
}

func boolEnv(key string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		log.Fatalf("invalid %s: %v", key, err)
	}
	return parsed
}
