package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenMailerDisabledWhenHostAndFromAreEmpty(t *testing.T) {
	t.Setenv("SMTP_HOST", "")
	t.Setenv("SMTP_FROM", "")
	mailer, err := openMailer()
	if err != nil {
		t.Fatal(err)
	}
	if mailer != nil {
		t.Fatal("expected SMTP mailer to be disabled")
	}
}

func TestOpenMailerRequiresHostAndFromTogether(t *testing.T) {
	for _, testCase := range []struct {
		name string
		host string
		from string
	}{
		{name: "missing host", from: "noreply@unaapi.test"},
		{name: "missing from", host: "smtp.unaapi.test"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv("SMTP_HOST", testCase.host)
			t.Setenv("SMTP_FROM", testCase.from)
			if _, err := openMailer(); err == nil || !strings.Contains(err.Error(), "configured together") {
				t.Fatalf("expected paired SMTP setting validation, got %v", err)
			}
		})
	}
}

func TestOpenMailerUsesSafeDefaults(t *testing.T) {
	t.Setenv("SMTP_HOST", "smtp.unaapi.test")
	t.Setenv("SMTP_FROM", "noreply@unaapi.test")
	t.Setenv("SMTP_PORT", "")
	t.Setenv("SMTP_FROM_NAME", "")
	t.Setenv("SMTP_TLS_MODE", "")
	t.Setenv("SMTP_TIMEOUT", "")
	mailer, err := openMailer()
	if err != nil {
		t.Fatal(err)
	}
	if mailer == nil {
		t.Fatal("expected SMTP mailer")
	}
}

func TestOpenMailerRejectsInvalidTLSMode(t *testing.T) {
	t.Setenv("SMTP_HOST", "smtp.unaapi.test")
	t.Setenv("SMTP_FROM", "noreply@unaapi.test")
	t.Setenv("SMTP_TLS_MODE", "invalid")
	if _, err := openMailer(); err == nil || !strings.Contains(err.Error(), "SMTP_TLS_MODE") {
		t.Fatalf("expected SMTP TLS mode validation, got %v", err)
	}
}

func TestOpenMailerBuildsTencentSESProvider(t *testing.T) {
	t.Setenv("EMAIL_PROVIDER", "tencent-ses")
	t.Setenv("TENCENT_SES_SECRET_ID", "test-secret-id")
	t.Setenv("TENCENT_SES_SECRET_KEY", "test-secret-key")
	t.Setenv("TENCENT_SES_REGION", "ap-guangzhou")
	t.Setenv("TENCENT_SES_FROM_ADDRESS", "noreply@notify.unaapi.test")
	t.Setenv("TENCENT_SES_VERIFICATION_TEMPLATE_ID", "1001")
	t.Setenv("TENCENT_SES_PASSWORD_RESET_TEMPLATE_ID", "1002")
	mailer, err := openMailer()
	if err != nil {
		t.Fatal(err)
	}
	if mailer == nil {
		t.Fatal("expected Tencent SES mailer")
	}
}

func TestOpenMailerReadsTencentSESCredentialsFromFiles(t *testing.T) {
	t.Setenv("EMAIL_PROVIDER", "tencent-ses")
	t.Setenv("TENCENT_SES_SECRET_ID", "")
	t.Setenv("TENCENT_SES_SECRET_KEY", "")
	t.Setenv("TENCENT_SES_FROM_ADDRESS", "noreply@notify.unaapi.test")
	t.Setenv("TENCENT_SES_VERIFICATION_TEMPLATE_ID", "1001")
	t.Setenv("TENCENT_SES_PASSWORD_RESET_TEMPLATE_ID", "1002")

	dir := t.TempDir()
	secretIDFile := filepath.Join(dir, "secret-id")
	secretKeyFile := filepath.Join(dir, "secret-key")
	if err := os.WriteFile(secretIDFile, []byte("test-secret-id\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secretKeyFile, []byte("test-secret-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TENCENT_SES_SECRET_ID_FILE", secretIDFile)
	t.Setenv("TENCENT_SES_SECRET_KEY_FILE", secretKeyFile)

	mailer, err := openMailer()
	if err != nil {
		t.Fatal(err)
	}
	if mailer == nil {
		t.Fatal("expected Tencent SES mailer from Docker Secret files")
	}
}

func TestSecretEnvOrFileRejectsAmbiguousConfiguration(t *testing.T) {
	t.Setenv("TEST_SECRET", "inline")
	t.Setenv("TEST_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	if _, err := secretEnvOrFile("TEST_SECRET", "TEST_SECRET_FILE"); err == nil || !strings.Contains(err.Error(), "cannot both be set") {
		t.Fatalf("expected ambiguous secret configuration validation, got %v", err)
	}
}

func TestOpenMailerRejectsUnknownProvider(t *testing.T) {
	t.Setenv("EMAIL_PROVIDER", "unknown")
	if _, err := openMailer(); err == nil || !strings.Contains(err.Error(), "EMAIL_PROVIDER") {
		t.Fatalf("expected provider validation, got %v", err)
	}
}
