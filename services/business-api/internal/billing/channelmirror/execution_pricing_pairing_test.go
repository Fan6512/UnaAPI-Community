package channelmirror

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

func TestOldForkMissingPricingAckCannotConfirmAndRecoversWithPairedFork(t *testing.T) {
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	channelID := "11111111111111111111111111111111"
	sealed, err := ring.Seal([]byte("synthetic-only"), channeladmin.CredentialAAD(channelID))
	if err != nil {
		t.Fatal(err)
	}
	input, output, cost := billing.Price(14_600_000), billing.Price(29_200_000), billing.Price(5_000_000)
	pricing := billing.ModelPricing{Model: "una-standard", DisplayName: "Standard", Provider: "una", Type: billing.TypeText, Unit: billing.PerToken, InputPrice: &input, OutputPrice: &output, CostInputPrice: &cost, CostOutputPrice: &cost, CacheHitRatio: billing.FullPrice, V1Status: billing.V1Enabled, Status: billing.PricingActive, Serving: true}
	repo := &mirrorRepoStub{projection: channeladmin.MirrorProjection{
		Mapping:  billing.ChannelMapping{ID: "map-1", ChannelID: channelID, Model: pricing.Model, UpstreamModel: "manual/provider-id", Weight: 1, CostRatio: billing.FullPrice, Status: billing.MappingActive, DesiredVersion: 2},
		Channel:  channeladmin.Channel{ID: channelID, Name: "Synthetic", Provider: "una", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), Status: "active", DesiredVersion: 3},
		Envelope: channeladmin.SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext}, Serving: true, Pricing: &billing.VersionedModelPricing{Pricing: pricing, Revision: 4},
	}}
	paired := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var command struct {
			ExecutionPricing *billing.ExecutionPricing `json:"execution_pricing"`
		}
		if err := json.NewDecoder(r.Body).Decode(&command); err != nil || command.ExecutionPricing == nil || command.ExecutionPricing.Version != 4 {
			t.Error("missing model pricing revision")
		}
		w.Header().Set("Content-Type", "application/json")
		// 七补丁合同没有计价确认字段；不能借渠道成功响应推进 synced_version。
		if !paired {
			fmt.Fprint(w, `{"contract_version":"una-channel-mirror.v2","channel_id":99,"desired_version":2}`)
			return
		}
		fmt.Fprint(w, `{"contract_version":"una-channel-mirror.v2","channel_id":99,"desired_version":2,"execution_pricing_version":4}`)
	}))
	defer server.Close()
	adapter, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: server.URL, MachineCredential: "0123456789abcdef0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(Requested{MappingID: "map-1", DesiredVersion: 2})
	event := outbox.Event{AggregateType: "channel_mapping", AggregateID: "map-1", EventType: EventTypeRequested, Payload: payload}
	handler := Handler{Repository: repo, Adapter: adapter, Keyring: ring}
	if err := handler.Handle(context.Background(), event); !errors.Is(err, newapi.ErrInvalidResponse) || repo.confirmed {
		t.Fatalf("old fork accepted: confirmed=%v err=%v", repo.confirmed, err)
	}
	paired = true
	if err := handler.Handle(context.Background(), event); err != nil || !repo.confirmed {
		t.Fatalf("paired retry failed: confirmed=%v err=%v", repo.confirmed, err)
	}
}
