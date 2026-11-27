package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCaptchaEnforcementRequiresTurnstileProvider(t *testing.T) {
	t.Setenv("CAPTCHA_PROVIDER", "disabled")
	t.Setenv("CAPTCHA_SECRET", "")
	if _, err := openCaptchaProvider(true, true); err == nil {
		t.Fatal("expected enforced CAPTCHA to reject disabled provider")
	}
}

func TestProductionCaptchaRequiresHostnameAllowlist(t *testing.T) {
	t.Setenv("CAPTCHA_PROVIDER", "turnstile")
	t.Setenv("CAPTCHA_SECRET", "test-secret")
	t.Setenv("CAPTCHA_ALLOWED_HOSTNAMES", "")
	if _, err := openCaptchaProvider(true, true); err == nil {
		t.Fatal("expected production CAPTCHA to require hostname allowlist")
	}
}

func TestProductionDisposableDomainFileGate(t *testing.T) {
	if _, err := openDisposableDomains(true, ""); err == nil {
		t.Fatal("expected production to require a disposable-domain file")
	}

	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(empty, []byte("# comments only\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openDisposableDomains(true, empty); err == nil {
		t.Fatal("expected production to reject an empty disposable-domain set")
	}

	populated := filepath.Join(dir, "domains.txt")
	if err := os.WriteFile(populated, []byte("mail.test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	policy, err := openDisposableDomains(true, populated)
	if err != nil {
		t.Fatal(err)
	}
	if policy.Count() != 1 || !policy.IsDisposable("MAIL.TEST") {
		t.Fatal("loaded disposable-domain policy is incomplete")
	}
}
