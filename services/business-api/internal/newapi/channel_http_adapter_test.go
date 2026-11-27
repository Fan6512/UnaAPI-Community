package newapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestChannelHTTPAdapterSendsVersionedManagedChannelContract(t *testing.T) {
	var captured applyChannelRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != channelPath || r.Header.Get("Authorization") != "Bearer 0123456789abcdef0123456789abcdef" {
			t.Fatalf("unexpected request: %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"contract_version":"una-channel-mirror.v2","channel_id":42,"desired_version":2}`))
	}))
	defer server.Close()
	adapter, err := NewChannelHTTPAdapter(ChannelHTTPAdapterConfig{BaseURL: server.URL, MachineCredential: "0123456789abcdef0123456789abcdef", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	result, err := adapter.ApplyChannel(context.Background(), ApplyChannelCommand{MappingID: "map-1", Model: "deepseek-v3", DesiredVersion: 2, ChannelDesiredVersion: 3, ChannelName: "CMCC", Provider: "cmcc", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), Credential: "upstream-secret", UpstreamModel: "DeepSeek-V3.1", Priority: 10, Weight: 2, CostRatio: "1.0000", Enabled: true})
	if err != nil || result.ChannelID != 42 {
		t.Fatalf("apply: %+v %v", result, err)
	}
	if captured.ContractVersion != "una-channel-mirror.v2" || captured.ChannelDesiredVersion != 3 || captured.Credential != "upstream-secret" || captured.BaseURL != "https://api.example.com" {
		t.Fatalf("unexpected payload: %+v", captured)
	}
}
