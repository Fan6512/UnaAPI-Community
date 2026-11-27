package newapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

func TestP22OldForkAckCannotProveExecutionPause(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"contract_version":"una-channel-mirror.v2","channel_id":7,"desired_version":2,"execution_pricing_version":5}`)
	}))
	defer server.Close()
	adapter, err := NewChannelHTTPAdapter(ChannelHTTPAdapterConfig{BaseURL: server.URL, MachineCredential: "0123456789abcdef0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	command := ApplyChannelCommand{MappingID: "mapping", Model: "una-text", DesiredVersion: 2, ChannelDesiredVersion: 1, ChannelName: "primary", Provider: "una", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), Credential: "synthetic", UpstreamModel: "supplier-text", Weight: 1, CostRatio: "1", Enabled: false, ExecutionPricing: &billing.ExecutionPricing{Version: 5, PricingID: "price-1", PricingRevision: 3, OperationID: "pause-operation", IdentityRequired: true, Accepting: false, ModelRatio: "1", CompletionRatio: "1", CacheRatio: "1", GroupRatio: "1", QuotaPerUnit: "500000"}}
	if _, err := adapter.ApplyChannel(context.Background(), command); err == nil {
		t.Fatal("legacy version-only ACK cannot prove identity-aware model gate pause")
	}
}
