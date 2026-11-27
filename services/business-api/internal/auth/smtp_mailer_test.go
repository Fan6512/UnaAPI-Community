package auth

import (
	"strings"
	"testing"
	"time"
)

func TestNewSMTPMailerValidatesSecuritySettings(t *testing.T) {
	base := SMTPConfig{Host: "smtp.example.com", Port: 587, From: "noreply@example.com", TLSMode: "starttls"}
	mailer, err := NewSMTPMailer(base)
	if err != nil {
		t.Fatal(err)
	}
	if mailer.config.Timeout != 10*time.Second || mailer.config.FromName != "UnaAPI" {
		t.Fatalf("defaults not applied: %+v", mailer.config)
	}
	badMode := base
	badMode.TLSMode = "insecure"
	if _, err := NewSMTPMailer(badMode); err == nil {
		t.Fatal("expected invalid TLS mode rejection")
	}
	injected := base
	injected.FromName = "UnaAPI\r\nBcc: attacker@example.com"
	if _, err := NewSMTPMailer(injected); err == nil {
		t.Fatal("expected header injection rejection")
	}
}

func TestBuildMIMEMessageUsesUnaBrandAndEscapesResetURL(t *testing.T) {
	message := buildMIMEMessage("UnaAPI", "noreply@example.com", "user@example.com", "重置 UnaAPI 登录密码", "plain", "<a href=\"https://example.com/?a=&amp;b=1\">reset</a>")
	for _, expected := range []string{"From: \"UnaAPI\" <noreply@example.com>", "To: user@example.com", "Subject: =?UTF-8?q?", "multipart/alternative", "text/plain", "text/html"} {
		if !strings.Contains(message, expected) {
			t.Fatalf("MIME message missing %q: %s", expected, message)
		}
	}
	if strings.Contains(message, "new-api") || strings.Contains(message, "sub2api") {
		t.Fatal("reference-project brand leaked into email")
	}
}

func TestHTMLAndHeaderHelpers(t *testing.T) {
	if got := htmlEscape(`https://example.com/?token=a&next="x"`); got != "https://example.com/?token=a&amp;next=&quot;x&quot;" {
		t.Fatalf("unexpected escape %q", got)
	}
	if !hasHeaderInjection("ok\nBcc: bad") || hasHeaderInjection("normal") {
		t.Fatal("header injection detection failed")
	}
}
