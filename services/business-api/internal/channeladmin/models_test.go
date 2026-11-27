package channeladmin

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagedModelDiscoveryPreservesCredentialAndPublicationChecks(t *testing.T) {
	credential := "synthetic-managed-secret"
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+credential {
			t.Error("incorrect managed request")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"text-a"}]}`))
	}))
	defer server.Close()
	policy := TargetPolicy{AllowHTTP: true, AllowedHosts: []string{"api.example.com"}, Resolver: staticResolver{"api.example.com": {"93.184.216.34"}}, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, strings.TrimPrefix(server.URL, "http://"))
	}}
	service, err := NewService(NewMemory(), testKeyring(t, "v1"), ConnectionTester{Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	input := testChannelInput()
	input.BaseURL = "http://api.example.com"
	channel, err := service.Create(context.Background(), testActor(), input, credential, "创建渠道", "model-discovery-0001")
	if err != nil {
		t.Fatal(err)
	}
	models, err := service.ListUpstreamModels(context.Background(), channel.ID)
	if err != nil || len(models) != 1 || models[0] != "text-a" {
		t.Fatalf("discovery: %v %v", models, err)
	}
	encoded, _ := json.Marshal(models)
	if strings.Contains(string(encoded), credential) {
		t.Fatal("credential leaked")
	}
	if _, err = service.VerifyUpstreamModel(context.Background(), channel.ID, "missing"); !errors.Is(err, ErrUpstreamModelMissing) {
		t.Fatalf("publication bypass: %v", err)
	}
	if name, err := service.VerifyUpstreamModel(context.Background(), channel.ID, "text-a"); err != nil || name != channel.Name {
		t.Fatalf("verification: %s %v", name, err)
	}
	before := calls
	if _, err = service.ListUpstreamModels(context.Background(), "https://evil.invalid"); !errors.Is(err, ErrValidation) || calls != before {
		t.Fatal("arbitrary target accepted")
	}
	input.Status = "disabled"
	input.Name = "Disabled Channel"
	disabled, err := service.Create(context.Background(), testActor(), input, credential, "停用渠道", "model-discovery-0002")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.ListUpstreamModels(context.Background(), disabled.ID); !errors.Is(err, ErrValidation) || calls != before {
		t.Fatal("disabled channel queried")
	}
}

func TestManualModelConfigurationDoesNotDiscoverOrCallUpstream(t *testing.T) {
	for _, tc := range []struct {
		name   string
		model  string
		mutate func(*Memory, string)
		want   error
	}{
		{name: "explicit model absent from discovery", model: "vendor/model:latest"},
		{name: "empty model", model: " ", want: ErrValidation},
		{name: "oversized model", model: strings.Repeat("x", 151), want: ErrValidation},
		{name: "control character", model: "model\nother", want: ErrValidation},
		{name: "model list injection", model: "model,other", want: ErrValidation},
		{name: "disabled channel", model: "model", mutate: func(repo *Memory, id string) { c := repo.channels[id]; c.Status = "disabled"; repo.channels[id] = c }, want: ErrValidation},
		{name: "custom adapter", model: "model", mutate: func(repo *Memory, id string) { c := repo.channels[id]; c.AdapterType = "custom"; repo.channels[id] = c }, want: ErrValidation},
		{name: "forbidden target", model: "model", mutate: func(repo *Memory, id string) {
			c := repo.channels[id]
			c.BaseURL = "https://private.example.com"
			repo.channels[id] = c
		}, want: ErrTargetForbidden},
		{name: "unlisted host", model: "model", mutate: func(repo *Memory, id string) {
			c := repo.channels[id]
			c.BaseURL = "https://evil.invalid"
			repo.channels[id] = c
		}, want: ErrTargetForbidden},
		{name: "missing credential", model: "model", mutate: func(repo *Memory, id string) { delete(repo.envelopes, id) }, want: ErrCredentialMissing},
		{name: "invalid credential", model: "model", mutate: func(repo *Memory, id string) { e := repo.envelopes[id]; e.Ciphertext[0] ^= 1; repo.envelopes[id] = e }, want: ErrCredentialMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := NewMemory()
			dials := 0
			policy := TargetPolicy{AllowedHosts: []string{"api.example.com", "private.example.com"}, Resolver: staticResolver{"api.example.com": {"93.184.216.34"}, "private.example.com": {"127.0.0.1"}}, DialContext: func(context.Context, string, string) (net.Conn, error) {
				dials++
				return nil, errors.New("unexpected upstream call")
			}}
			service, err := NewService(repo, testKeyring(t, "v1"), ConnectionTester{Policy: policy})
			if err != nil {
				t.Fatal(err)
			}
			channel, err := service.Create(context.Background(), testActor(), testChannelInput(), "synthetic-secret", "配置渠道", "manual-model-channel-0001")
			if err != nil {
				t.Fatal(err)
			}
			if tc.mutate != nil {
				tc.mutate(repo, channel.ID)
			}
			name, err := service.ValidateUpstreamModelConfiguration(context.Background(), channel.ID, tc.model)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if tc.want == nil && name != channel.Name {
				t.Fatalf("channel name=%q", name)
			}
			if dials != 0 {
				t.Fatalf("configuration validation made %d upstream calls", dials)
			}
			if repo.channels[channel.ID].DesiredVersion != channel.DesiredVersion {
				t.Fatal("configuration validation mutated channel")
			}
		})
	}
}
