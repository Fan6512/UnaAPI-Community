package newapi

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestExecutionPricingRequiresAcknowledgmentAndPreservesReplayIdentity(t *testing.T) {
	command := ApplyChannelCommand{MappingID: "mapping", Model: "manual-text", DesiredVersion: 2, ChannelDesiredVersion: 1, ChannelName: "manual", Provider: "provider", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), Credential: "synthetic", UpstreamModel: "upstream", Weight: 1, CostRatio: "1", Enabled: true}
	before, err := ChannelFingerprint(command)
	if err != nil {
		t.Fatal(err)
	}
	command.ExecutionPricing = &billing.ExecutionPricing{Version: 3, ModelRatio: "1", CompletionRatio: "2", CacheRatio: "1", GroupRatio: "1", QuotaPerUnit: "500000"}
	after, err := ChannelFingerprint(command)
	if err != nil || before == after {
		t.Fatal("price is not bound to immutable operation identity")
	}
	for _, ack := range []uint64{0, 2, 3, 4} {
		t.Run(fmt.Sprint(ack), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload applyChannelRequest
				if json.NewDecoder(r.Body).Decode(&payload) != nil || payload.ExecutionPricing == nil || payload.ExecutionPricing.Version != 3 {
					t.Error("pricing omitted")
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"contract_version":"una-channel-mirror.v2","channel_id":42,"desired_version":2,"execution_pricing_version":%d}`, ack)
			}))
			defer server.Close()
			a, _ := NewChannelHTTPAdapter(ChannelHTTPAdapterConfig{BaseURL: server.URL, MachineCredential: "0123456789abcdef0123456789abcdef"})
			_, err := a.ApplyChannel(context.Background(), command)
			if (err == nil) != (ack >= 3) {
				t.Fatalf("ack=%d err=%v", ack, err)
			}
		})
	}
}
