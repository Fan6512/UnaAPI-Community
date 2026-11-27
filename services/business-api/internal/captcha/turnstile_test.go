package captcha

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTurnstileProviderValidatesActionAndHostname(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s", r.Method)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.Form.Get("secret") != "server-secret" || r.Form.Get("response") != "token" || r.Form.Get("remoteip") != "203.0.113.1" || (r.Form.Get("idempotency_key") != "req-1" && r.Form.Get("idempotency_key") != "req-2") {
			t.Fatalf("unexpected form: %#v", r.Form)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"hostname":"console.unaapi.com","action":"login"}`))
	}))
	defer server.Close()
	provider, err := NewTurnstileProvider(TurnstileConfig{Secret: "server-secret", VerifyURL: server.URL, AllowedHostnames: []string{"console.unaapi.com"}, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.Verify(context.Background(), "token", "203.0.113.1", "login", "req-1"); err != nil {
		t.Fatal(err)
	}
	if err := provider.Verify(context.Background(), "token", "203.0.113.1", "register", "req-2"); err == nil {
		t.Fatal("action mismatch accepted")
	}
}

func TestTurnstileProviderRejectsOversizedToken(t *testing.T) {
	provider, err := NewTurnstileProvider(TurnstileConfig{Secret: "server-secret", VerifyURL: "http://127.0.0.1/verify"})
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.Verify(context.Background(), strings.Repeat("x", 4097), "", "login", "req"); err == nil {
		t.Fatal("oversized token accepted")
	}
}
