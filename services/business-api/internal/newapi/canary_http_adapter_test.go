package newapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

func TestCanaryHTTPAdapterVerify(t *testing.T) {
	check := billing.CompatibilityCheck{Model: "deepseek-chat", Key: billing.CompatibilityKey{ChannelID: "42", AdapterProtocol: "openai", CapabilityClass: billing.CapabilityTextOnly, RequestType: billing.RequestChat, BillingUnit: billing.PerToken, LogSchemaVersion: "una-billing-logs.v1"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != canaryPath || r.Header.Get("Authorization") != "Bearer "+testCredential {
			t.Fatalf("unexpected request method=%s path=%s authorization=%q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"contract_version":"una-canary.v1","billing_log_contract_version":"una-billing-logs.v1","evidence_ref":"newapi-canary-log:99","billing_log_id":"99","price_snapshot":{"quota":"2","prompt_tokens":1,"completion_tokens":1,"channel_id":42,"model":"deepseek-chat","model_price":1,"model_ratio":1,"completion_ratio":1,"cache_ratio":1}}`))
	}))
	defer server.Close()
	adapter, err := NewCanaryHTTPAdapter(CanaryHTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := adapter.Verify(context.Background(), check)
	if err != nil || evidence != "newapi-canary-log:99" {
		t.Fatalf("evidence=%q err=%v", evidence, err)
	}
}

func TestCanaryHTTPAdapterFailsClosedOnContractDrift(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"contract_version":"una-canary.v1","billing_log_contract_version":"wrong","evidence_ref":"newapi-canary-log:99","billing_log_id":"99","price_snapshot":{"quota":"2","prompt_tokens":1,"completion_tokens":1,"channel_id":42,"model":"deepseek-chat","model_price":1,"model_ratio":1,"completion_ratio":1,"cache_ratio":1}}`))
	}))
	defer server.Close()
	adapter, err := NewCanaryHTTPAdapter(CanaryHTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential})
	if err != nil {
		t.Fatal(err)
	}
	check := billing.CompatibilityCheck{Model: "deepseek-chat", Key: billing.CompatibilityKey{ChannelID: "42", AdapterProtocol: "openai", CapabilityClass: billing.CapabilityTextOnly, RequestType: billing.RequestChat, BillingUnit: billing.PerToken, LogSchemaVersion: "una-billing-logs.v1"}}
	if _, err := adapter.Verify(context.Background(), check); err != ErrInvalidResponse {
		t.Fatalf("err=%v, want invalid response", err)
	}
}
