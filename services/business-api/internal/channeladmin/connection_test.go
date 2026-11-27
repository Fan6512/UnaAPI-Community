package channeladmin

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

type staticResolver map[string][]string

func (r staticResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	values, ok := r[host]
	if !ok {
		return nil, errors.New("not found")
	}
	out := make([]net.IPAddr, 0, len(values))
	for _, value := range values {
		out = append(out, net.IPAddr{IP: net.ParseIP(value)})
	}
	return out, nil
}

func TestTargetPolicyRejectsSSRFAndInvalidTargets(t *testing.T) {
	policy := TargetPolicy{AllowedHosts: []string{"api.example.com", "*.trusted.example"}, Resolver: staticResolver{
		"api.example.com":          {"127.0.0.1"},
		"internal.trusted.example": {"10.0.0.1"},
	}}
	cases := []string{
		"http://api.example.com", "https://user:pass@api.example.com", "https://api.example.com?secret=x",
		"https://127.0.0.1", "https://not-allowed.example", "https://api.example.com",
		"https://internal.trusted.example",
	}
	for _, target := range cases {
		if _, _, err := policy.Client(context.Background(), target, time.Second); err == nil {
			t.Fatalf("expected target rejection: %s", target)
		}
	}
}

func TestTargetPolicyWithoutAllowlistPermitsPublicTargetAndRejectsPrivateAddress(t *testing.T) {
	policy := TargetPolicy{Resolver: staticResolver{
		"public.example":  {"93.184.216.34"},
		"private.example": {"10.0.0.1"},
	}}
	if _, _, err := policy.Client(context.Background(), "https://public.example", time.Second); err != nil {
		t.Fatalf("expected public target to be allowed without allowlist: %v", err)
	}
	if _, _, err := policy.Client(context.Background(), "https://private.example", time.Second); !errors.Is(err, ErrTargetForbidden) {
		t.Fatalf("expected private target rejection, got %v", err)
	}
}

func TestConnectionTesterPinsValidatedAddressAndRedactsFailure(t *testing.T) {
	credential := "credential-must-not-leak"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+credential {
			t.Error("missing credential")
		}
		http.Error(w, "upstream echoed "+credential, http.StatusBadGateway)
	}))
	defer server.Close()
	serverAddress := strings.TrimPrefix(server.URL, "http://")
	var dialed string
	policy := TargetPolicy{
		AllowedHosts: []string{"api.example.com"}, AllowHTTP: true,
		Resolver: staticResolver{"api.example.com": {"93.184.216.34"}},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = address
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, serverAddress)
		},
	}
	_, err := (ConnectionTester{Policy: policy, Timeout: time.Second}).Test(context.Background(), "http://api.example.com", credential)
	if !errors.Is(err, ErrConnectionFailed) {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(err.Error(), credential) || strings.Contains(err.Error(), "api.example.com") {
		t.Fatalf("sensitive error: %v", err)
	}
	if dialed != "93.184.216.34:80" {
		t.Fatalf("dialed %q", dialed)
	}
}

func TestConnectionTesterChecksModelDiscoveryResponse(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		wantStatus int
		wantErr    error
	}{
		{name: "empty model list", status: http.StatusOK, body: `{"data":[]}`, wantStatus: http.StatusOK},
		{name: "no content", status: http.StatusNoContent, wantErr: ErrModelDiscoveryUnavailable},
		{name: "HTML", status: http.StatusOK, body: "<html>synthetic credential</html>", wantErr: ErrModelDiscoveryInvalidResponse},
		{name: "invalid JSON", status: http.StatusOK, body: `{"data":`, wantErr: ErrModelDiscoveryInvalidResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				if tc.body != "" {
					_, _ = w.Write([]byte(tc.body))
				}
			}))
			defer server.Close()
			policy := TargetPolicy{
				AllowedHosts: []string{"api.example.com"}, AllowHTTP: true,
				Resolver: staticResolver{"api.example.com": {"93.184.216.34"}},
				DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
					var dialer net.Dialer
					return dialer.DialContext(ctx, network, server.Listener.Addr().String())
				},
			}
			tester := ConnectionTester{Policy: policy, Timeout: time.Second}
			result, err := tester.Test(context.Background(), "http://api.example.com", "synthetic credential")
			if err != tc.wantErr || result.StatusCode != tc.wantStatus {
				t.Fatalf("result=%+v err=%v, want HTTP status %d and error %v", result, err, tc.wantStatus, tc.wantErr)
			}
		})
	}
}

func TestModelDiscovery(t *testing.T) {
	const target = "http://api.example.com"
	const credential = "synthetic-discovery-credential"
	const modelList = `{"data":[{"id":"model-a"}]}`
	for _, tc := range []struct {
		name, suffix, body string
		status             int
		want               []string
		wantErr            error
	}{
		{name: "root", status: 200, body: modelList, want: []string{"model-a"}},
		{name: "root slash", suffix: "/", status: 200, body: modelList, want: []string{"model-a"}},
		{name: "v1", suffix: "/v1", status: 200, body: modelList, want: []string{"model-a"}},
		{name: "v1 slash", suffix: "/v1/", status: 200, body: modelList, want: []string{"model-a"}},
		{name: "Ark path", suffix: "/api/v3", wantErr: ErrModelDiscoveryUnavailable},
		{name: "custom prefix", suffix: "/proxy/v1", wantErr: ErrModelDiscoveryUnavailable},
		{name: "query", suffix: "/v1?q=synthetic", wantErr: ErrInvalidTarget},
		{name: "fragment", suffix: "/v1#synthetic", wantErr: ErrInvalidTarget},
		{name: "unauthorized", status: 401, wantErr: ErrModelDiscoveryDenied},
		{name: "forbidden", status: 403, wantErr: ErrModelDiscoveryDenied},
		{name: "missing endpoint", status: 404, wantErr: ErrModelDiscoveryUnavailable},
		{name: "method unsupported", status: 405, wantErr: ErrModelDiscoveryUnavailable},
		{name: "not implemented", status: 501, wantErr: ErrModelDiscoveryUnavailable},
		{name: "redirect to private address", status: 307, wantErr: ErrConnectionFailed},
		{name: "timeout", status: 200, wantErr: ErrConnectionFailed},
		{name: "no content", status: 204, wantErr: ErrModelDiscoveryUnavailable},
		{name: "malformed list", status: 200, body: "<html>" + credential + " " + target + "</html>", wantErr: ErrModelDiscoveryInvalidResponse},
		{name: "missing data", status: 200, body: `{}`, wantErr: ErrModelDiscoveryInvalidResponse},
		{name: "oversized response", status: 200, body: strings.Repeat("x", maxModelsResponseBytes+1), wantErr: ErrConnectionFailed},
		{name: "empty list", status: 200, body: `{"data":[]}`, want: []string{}},
		{name: "missing credential", wantErr: ErrCredentialMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dials atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/models" {
					t.Errorf("incorrect discovery request: %s %s", r.Method, r.URL.RequestURI())
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if r.Header.Get("Authorization") != "Bearer "+credential {
					t.Error("missing credential")
				}
				if tc.name == "timeout" {
					<-r.Context().Done()
					return
				}
				if tc.status == http.StatusTemporaryRedirect {
					w.Header().Set("Location", "http://127.0.0.1/redirected")
				}
				w.WriteHeader(tc.status)
				if tc.body != "" {
					_, _ = w.Write([]byte(tc.body))
				}
			}))
			defer server.Close()
			tester := ConnectionTester{
				Timeout: time.Second,
				Policy: TargetPolicy{
					AllowHTTP: true, AllowedHosts: []string{"api.example.com"},
					Resolver: staticResolver{"api.example.com": {"93.184.216.34"}},
					DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
						dials.Add(1)
						var dialer net.Dialer
						return dialer.DialContext(ctx, network, server.Listener.Addr().String())
					},
				},
			}
			if tc.name == "timeout" {
				tester.Timeout = 50 * time.Millisecond
			}
			key := credential
			if tc.name == "missing credential" {
				key = " "
			}
			models, err := tester.ListModels(context.Background(), target+tc.suffix, key)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("want %v, got %v", tc.wantErr, err)
			}
			if err != nil && (strings.Contains(err.Error(), credential) || strings.Contains(err.Error(), target)) {
				t.Fatal("sensitive discovery error")
			}
			if !slices.Equal(models, tc.want) || (models == nil) != (tc.want == nil) {
				t.Fatalf("want %#v, got %#v", tc.want, models)
			}
			wantDials := int32(0)
			if tc.status != 0 {
				wantDials = 1
			}
			if dials.Load() != wantDials {
				t.Fatalf("want %d dials, got %d", wantDials, dials.Load())
			}
		})
	}
}

func TestModelDiscoveryErrorResponse(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{ErrConnectionFailed, http.StatusBadGateway, "CHANNEL_CONNECTION_FAILED"},
		{ErrModelDiscoveryDenied, http.StatusBadGateway, "CHANNEL_MODEL_DISCOVERY_DENIED"},
		{ErrModelDiscoveryUnavailable, http.StatusUnprocessableEntity, "CHANNEL_MODEL_DISCOVERY_UNAVAILABLE"},
		{ErrModelDiscoveryInvalidResponse, http.StatusBadGateway, "CHANNEL_MODEL_DISCOVERY_INVALID_RESPONSE"},
		{ErrCredentialMissing, http.StatusConflict, "CHANNEL_CREDENTIAL_UNAVAILABLE"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			response := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(response)
			writeError(ctx, tc.err)
			var payload struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			if response.Code != tc.status || payload.Code != tc.code {
				t.Fatalf("want %d/%s, got %d/%s", tc.status, tc.code, response.Code, payload.Code)
			}
		})
	}
}

func TestManagedModelDiscoveryRequiresSupportedAdapter(t *testing.T) {
	repo := NewMemory()
	id := strings.Repeat("a", 32)
	repo.channels[id] = Channel{ID: id, Status: "active", AdapterType: "ark"}
	service := Service{repo: repo}
	if _, err := service.TestConnection(context.Background(), id); !errors.Is(err, ErrModelDiscoveryUnavailable) {
		t.Fatalf("connection check: %v", err)
	}
	if _, err := service.ListUpstreamModels(context.Background(), id); !errors.Is(err, ErrModelDiscoveryUnavailable) {
		t.Fatalf("model discovery: %v", err)
	}
}
