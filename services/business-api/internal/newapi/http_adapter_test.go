package newapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testCredential = "machine-credential-0123456789abcdef"

var testRawKey = "sk-una-" + strings.Repeat("A", rawKeyBodySize)

func TestHTTPAdapterCreateTokenSendsFixedContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != createPath || r.URL.RawQuery != "" {
			t.Errorf("unexpected request target: %s %s", r.Method, r.URL.String())
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testCredential {
			t.Errorf("unexpected authorization header")
		}
		if got := r.Header.Get("Idempotency-Key"); got != "operation-123" {
			t.Errorf("unexpected idempotency key %q", got)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("unexpected content type %q", got)
		}
		if got := r.Header.Get("Accept"); got != "application/json" {
			t.Errorf("unexpected accept %q", got)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("decode body: %v", err)
			return
		}
		if len(payload) != 4 || payload["owner_user_id"] != float64(77) || payload["name"] != "primary key" || payload["quota"] != float64(42) || payload["status"] != float64(1) {
			t.Errorf("unexpected payload: %s", body)
		}
		if _, exists := payload["una_user_id"]; exists || strings.Contains(string(body), "una-user-9") {
			t.Errorf("Una user identity leaked into NewAPI payload: %s", body)
		}
		writeCreateResponse(w, http.StatusCreated, "123", false)
	}))
	defer server.Close()

	adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential, OwnerUserID: 77, Timeout: time.Second})
	token, err := adapter.CreateToken(context.Background(), CreateTokenCommand{IdempotencyKey: " operation-123 ", UnaUserID: " una-user-9 ", Name: " primary key ", Quota: 42})
	if err != nil {
		t.Fatal(err)
	}
	if token.ExternalID != "123" || token.RawKey != testRawKey {
		t.Fatalf("unexpected token: %+v", token)
	}
}

func TestHTTPAdapterCreateTokenAcceptsStrictReplay(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeCreateResponse(w, http.StatusOK, "456", true)
	}))
	defer server.Close()
	adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential, OwnerUserID: 77})
	token, err := adapter.CreateToken(context.Background(), validCreateCommandForTest())
	if err != nil {
		t.Fatal(err)
	}
	if token.ExternalID != "456" || token.RawKey != testRawKey {
		t.Fatalf("unexpected replay token: %+v", token)
	}
}

func TestHTTPAdapterRecoverTokenSendsRecoverOnlyContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != recoverPath {
			t.Errorf("unexpected request target: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Idempotency-Key") != "operation-123" {
			t.Errorf("unexpected idempotency key")
		}
		writeCreateResponse(w, http.StatusOK, "456", true)
	}))
	defer server.Close()
	adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential, OwnerUserID: 77})
	token, err := adapter.RecoverToken(context.Background(), validCreateCommandForTest())
	if err != nil {
		t.Fatal(err)
	}
	if token.ExternalID != "456" || token.RawKey != testRawKey {
		t.Fatalf("unexpected recovered token: %+v", token)
	}
}

func TestHTTPAdapterRecoveryExpiredCarriesValidatedExternalID(t *testing.T) {
	for _, recoverOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("recover_only_%t", recoverOnly), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusGone, fmt.Sprintf(`{"contract_version":%q,"error":"idempotency recovery expired","error_code":"UNA_TOKEN_RECOVERY_EXPIRED","external_id":"789"}`, contractVersion))
			}))
			defer server.Close()
			adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential, OwnerUserID: 77})
			var err error
			if recoverOnly {
				_, err = adapter.RecoverToken(context.Background(), validCreateCommandForTest())
			} else {
				_, err = adapter.CreateToken(context.Background(), validCreateCommandForTest())
			}
			var expired *RecoveryExpiredError
			if !errors.Is(err, ErrRecoveryExpired) || !errors.As(err, &expired) || expired.ExternalID != "789" {
				t.Fatalf("error=%v expired=%+v", err, expired)
			}
		})
	}
}

func TestHTTPAdapterRejectsMalformedRecoveryExpiredResponse(t *testing.T) {
	for _, body := range []string{
		`{"contract_version":"una-token-provision.v1","error":"idempotency recovery expired","error_code":"UNA_TOKEN_RECOVERY_EXPIRED"}`,
		`{"contract_version":"una-token-provision.v1","error":"idempotency recovery expired","error_code":"UNA_TOKEN_RECOVERY_EXPIRED","external_id":"01"}`,
		`{"contract_version":"wrong.v1","error":"idempotency recovery expired","error_code":"UNA_TOKEN_RECOVERY_EXPIRED","external_id":"1"}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusGone, body)
		}))
		adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential, OwnerUserID: 77})
		_, err := adapter.RecoverToken(context.Background(), validCreateCommandForTest())
		server.Close()
		if !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("body=%s error=%v", body, err)
		}
		var expired *RecoveryExpiredError
		if errors.As(err, &expired) {
			t.Fatalf("malformed response produced typed expiry: %+v", expired)
		}
	}
}

func TestHTTPAdapterDisableTokenSendsFixedContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != createPath+"/123/disable" {
			t.Errorf("unexpected request target: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testCredential {
			t.Errorf("unexpected authorization header")
		}
		if r.Header.Get("Idempotency-Key") != "" {
			t.Error("disable request must not invent an idempotency header")
		}
		writeJSON(w, http.StatusOK, fmt.Sprintf(`{"contract_version":%q,"external_id":"123","status":"disabled"}`, contractVersion))
	}))
	defer server.Close()
	adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential, OwnerUserID: 77})
	if err := adapter.DisableToken(context.Background(), "123"); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPAdapterMapsStatusWithoutLeakingResponseSecrets(t *testing.T) {
	secretMarker := "response-secret-marker"
	cases := []struct {
		status int
		want   error
	}{
		{http.StatusBadRequest, ErrInvalidRequest},
		{http.StatusUnauthorized, ErrUnauthorized},
		{http.StatusForbidden, ErrUnauthorized},
		{http.StatusNotFound, ErrNotFound},
		{http.StatusConflict, ErrConflict},
		{http.StatusTooManyRequests, ErrRateLimited},
		{http.StatusInternalServerError, ErrUnavailable},
		{http.StatusServiceUnavailable, ErrUnavailable},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("status_%d", tc.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, testCredential+" "+testRawKey+" "+secretMarker)
			}))
			defer server.Close()
			adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential, OwnerUserID: 77})
			_, err := adapter.CreateToken(context.Background(), validCreateCommandForTest())
			if !errors.Is(err, tc.want) {
				t.Fatalf("status %d: got %v, want %v", tc.status, err, tc.want)
			}
			assertErrorRedacted(t, err, testCredential, testRawKey, secretMarker, "Authorization")
		})
	}
}

func TestHTTPAdapterTimeoutAndContextCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(50 * time.Millisecond)
		writeCreateResponse(w, http.StatusCreated, "123", false)
	}))
	defer server.Close()
	adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential, OwnerUserID: 77, Timeout: 5 * time.Millisecond})
	_, err := adapter.CreateToken(context.Background(), validCreateCommandForTest())
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("timeout error = %v", err)
	}
	assertErrorRedacted(t, err, testCredential)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = adapter.CreateToken(ctx, validCreateCommandForTest())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled error = %v", err)
	}
}

func TestHTTPAdapterRejectsInvalidCreateResponses(t *testing.T) {
	valid := fmt.Sprintf(`{"contract_version":%q,"external_id":"123","raw_key":%q,"display_prefix":%q,"last4":%q,"replayed":false}`, contractVersion, testRawKey, testRawKey[:12], testRawKey[len(testRawKey)-4:])
	cases := []struct {
		name        string
		status      int
		contentType string
		body        string
	}{
		{"wrong contract", http.StatusCreated, "application/json", strings.Replace(valid, contractVersion, "wrong.v1", 1)},
		{"zero external id", http.StatusCreated, "application/json", strings.Replace(valid, `"123"`, `"0"`, 1)},
		{"leading zero external id", http.StatusCreated, "application/json", strings.Replace(valid, `"123"`, `"0123"`, 1)},
		{"bad key prefix", http.StatusCreated, "application/json", strings.Replace(valid, testRawKey, "sk-other-"+strings.Repeat("A", 46), 1)},
		{"bad key character", http.StatusCreated, "application/json", strings.Replace(valid, testRawKey, "sk-una-"+strings.Repeat("A", 47)+"!", 1)},
		{"prefix mismatch", http.StatusCreated, "application/json", strings.Replace(valid, testRawKey[:12], "sk-una-WRONG", 1)},
		{"last4 mismatch", http.StatusCreated, "application/json", strings.Replace(valid, testRawKey[len(testRawKey)-4:], "BBBB", 1)},
		{"created replay mismatch", http.StatusCreated, "application/json", strings.Replace(valid, `"replayed":false`, `"replayed":true`, 1)},
		{"ok replay mismatch", http.StatusOK, "application/json", valid},
		{"unknown field", http.StatusCreated, "application/json", strings.TrimSuffix(valid, "}") + `,"secret":"value"}`},
		{"trailing json", http.StatusCreated, "application/json", valid + `{}`},
		{"wrong content type", http.StatusCreated, "text/plain", valid},
		{"empty body", http.StatusCreated, "application/json", ""},
		{"oversized body", http.StatusCreated, "application/json", strings.Repeat("x", maxResponseBody+1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.contentType != "" {
					w.Header().Set("Content-Type", tc.contentType)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential, OwnerUserID: 77})
			_, err := adapter.CreateToken(context.Background(), validCreateCommandForTest())
			if !errors.Is(err, ErrInvalidResponse) {
				t.Fatalf("error = %v", err)
			}
			assertErrorRedacted(t, err, tc.body, testRawKey)
		})
	}
}

func TestHTTPAdapterRejectsInvalidDisableResponses(t *testing.T) {
	valid := fmt.Sprintf(`{"contract_version":%q,"external_id":"123","status":"disabled"}`, contractVersion)
	cases := []struct {
		name string
		body string
	}{
		{"wrong contract", strings.Replace(valid, contractVersion, "wrong.v1", 1)},
		{"id mismatch", strings.Replace(valid, `"123"`, `"124"`, 1)},
		{"status mismatch", strings.Replace(valid, `"disabled"`, `"enabled"`, 1)},
		{"unknown field", strings.TrimSuffix(valid, "}") + `,"extra":true}`},
		{"trailing json", valid + `{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, tc.body)
			}))
			defer server.Close()
			adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential, OwnerUserID: 77})
			err := adapter.DisableToken(context.Background(), "123")
			if !errors.Is(err, ErrInvalidResponse) {
				t.Fatalf("error = %v", err)
			}
			assertErrorRedacted(t, err, tc.body)
		})
	}
}

func TestHTTPAdapterRejectsRedirectWithoutForwardingCredential(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		targetHits.Add(1)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: redirect.URL, MachineCredential: testCredential, OwnerUserID: 77})
	_, err := adapter.CreateToken(context.Background(), validCreateCommandForTest())
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("redirect error = %v", err)
	}
	if targetHits.Load() != 0 {
		t.Fatal("redirect target was reached with a machine-authenticated request")
	}
}

func TestNewHTTPAdapterValidatesConfigAndCopiesClient(t *testing.T) {
	base := HTTPAdapterConfig{BaseURL: "https://newapi.internal", MachineCredential: testCredential, OwnerUserID: 77}
	cases := []struct {
		name   string
		mutate func(*HTTPAdapterConfig)
	}{
		{"empty URL", func(c *HTTPAdapterConfig) { c.BaseURL = "" }},
		{"bad scheme", func(c *HTTPAdapterConfig) { c.BaseURL = "ftp://newapi.internal" }},
		{"missing host", func(c *HTTPAdapterConfig) { c.BaseURL = "http:///api" }},
		{"base path", func(c *HTTPAdapterConfig) { c.BaseURL = "https://newapi.internal/base" }},
		{"userinfo", func(c *HTTPAdapterConfig) { c.BaseURL = "https://user:pass@newapi.internal" }},
		{"query", func(c *HTTPAdapterConfig) { c.BaseURL = "https://newapi.internal?secret=x" }},
		{"fragment", func(c *HTTPAdapterConfig) { c.BaseURL = "https://newapi.internal#fragment" }},
		{"short credential", func(c *HTTPAdapterConfig) { c.MachineCredential = "short" }},
		{"credential whitespace", func(c *HTTPAdapterConfig) { c.MachineCredential = strings.Repeat("a", 31) + " " + "b" }},
		{"credential comma", func(c *HTTPAdapterConfig) { c.MachineCredential = strings.Repeat("a", 32) + ",b" }},
		{"invalid owner", func(c *HTTPAdapterConfig) { c.OwnerUserID = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := base
			tc.mutate(&config)
			_, err := NewHTTPAdapter(config)
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("error = %v", err)
			}
			assertErrorRedacted(t, err, config.MachineCredential, config.BaseURL)
		})
	}

	shared := &http.Client{Timeout: 19 * time.Second}
	adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: "https://newapi.internal/", MachineCredential: "  " + testCredential + "  ", OwnerUserID: 77, Client: shared})
	if adapter.baseURL != "https://newapi.internal" || adapter.machineCredential != testCredential {
		t.Fatalf("config normalization failed: %+v", adapter)
	}
	if adapter.client == shared || adapter.client.Timeout != defaultTimeout || shared.Timeout != 19*time.Second {
		t.Fatalf("client was not independently copied: adapter=%p shared=%p timeouts=%s/%s", adapter.client, shared, adapter.client.Timeout, shared.Timeout)
	}
}

func TestHTTPAdapterValidatesCommandsBeforeNetwork(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer server.Close()
	adapter := mustHTTPAdapter(t, HTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential, OwnerUserID: 77})
	valid := validCreateCommandForTest()
	cases := []struct {
		name   string
		mutate func(*CreateTokenCommand)
	}{
		{"short idempotency", func(c *CreateTokenCommand) { c.IdempotencyKey = "short" }},
		{"long idempotency", func(c *CreateTokenCommand) { c.IdempotencyKey = strings.Repeat("a", 129) }},
		{"header injection", func(c *CreateTokenCommand) { c.IdempotencyKey = "operation\r\nX: bad" }},
		{"empty user", func(c *CreateTokenCommand) { c.UnaUserID = "" }},
		{"control user", func(c *CreateTokenCommand) { c.UnaUserID = "user\n2" }},
		{"empty name", func(c *CreateTokenCommand) { c.Name = "" }},
		{"long name", func(c *CreateTokenCommand) { c.Name = strings.Repeat("名", 51) }},
		{"control name", func(c *CreateTokenCommand) { c.Name = "key\nname" }},
		{"negative quota", func(c *CreateTokenCommand) { c.Quota = -1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			command := valid
			tc.mutate(&command)
			_, err := adapter.CreateToken(context.Background(), command)
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("error = %v", err)
			}
		})
	}
	for _, externalID := range []string{"", "0", "01", "-1", "1/disable", "abc"} {
		if err := adapter.DisableToken(context.Background(), externalID); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("external id %q: error = %v", externalID, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("invalid commands reached network %d times", hits.Load())
	}
}

func TestDisabledAndNilAdaptersFailExplicitly(t *testing.T) {
	var disabled DisabledAdapter
	if _, err := disabled.CreateToken(context.Background(), validCreateCommandForTest()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("disabled create error = %v", err)
	}
	if _, err := disabled.RecoverToken(context.Background(), validCreateCommandForTest()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("disabled recover error = %v", err)
	}
	if err := disabled.DisableToken(context.Background(), "123"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("disabled disable error = %v", err)
	}
	var adapter *HTTPAdapter
	if _, err := adapter.CreateToken(context.Background(), validCreateCommandForTest()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("nil create error = %v", err)
	}
	if _, err := adapter.RecoverToken(context.Background(), validCreateCommandForTest()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("nil recover error = %v", err)
	}
	if err := adapter.DisableToken(context.Background(), "123"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("nil disable error = %v", err)
	}
}

func mustHTTPAdapter(t *testing.T, config HTTPAdapterConfig) *HTTPAdapter {
	t.Helper()
	adapter, err := NewHTTPAdapter(config)
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}

func validCreateCommandForTest() CreateTokenCommand {
	return CreateTokenCommand{IdempotencyKey: "operation-123", UnaUserID: "una-user-9", Name: "primary key", Quota: 0}
}

func writeCreateResponse(w http.ResponseWriter, status int, externalID string, replayed bool) {
	writeJSON(w, status, fmt.Sprintf(`{"contract_version":%q,"external_id":%q,"raw_key":%q,"display_prefix":%q,"last4":%q,"replayed":%t}`, contractVersion, externalID, testRawKey, testRawKey[:12], testRawKey[len(testRawKey)-4:], replayed))
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func assertErrorRedacted(t *testing.T, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error")
	}
	message := err.Error()
	for _, secret := range secrets {
		if secret != "" && strings.Contains(message, secret) {
			t.Fatalf("error leaked secret %q: %q", secret, message)
		}
	}
}
