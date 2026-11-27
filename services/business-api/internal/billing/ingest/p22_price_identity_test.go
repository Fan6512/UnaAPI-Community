package ingest

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

func TestP22NewLogContractRequiresPriceIdentity(t *testing.T) {
	var row RawRow
	err := json.Unmarshal([]byte(`{"id":"p22-new","created_at":"2026-10-25T08:00:01Z","token_id":"77","upstream_model":"text","public_model":"una-text","request_id":"server-request","request_path":"/v1/chat/completions","prompt_tokens":1,"completion_tokens":1,"status":"success","identity_required":true}`), &row)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseLogRow(row); err == nil {
		t.Fatal("new-format fixed-price text without price identity was accepted as legacy")
	}
}

func TestP22SameSecondPriceIdentityIsValid(t *testing.T) {
	var row RawRow
	err := json.Unmarshal([]byte(`{"id":"p22-same-second","created_at":"2026-10-25T08:00:01Z","token_id":"77","upstream_model":"text","public_model":"una-text","request_id":"server-request","request_path":"/v1/chat/completions","prompt_tokens":0,"completion_tokens":0,"status":"success","identity_required":true,"request_price_identity":{"version":1,"request_id":"server-request","accepted_at":"2026-10-25T08:00:01.100000Z","public_model":"una-text","pricing_id":"price-1","pricing_revision":1,"acceptance_operation_id":"op-1","gate_generation":1}}`), &row)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseLogRow(row); err != nil {
		t.Fatalf("source completion timestamp truncates same-second accepted microseconds: %v", err)
	}
}

func TestP22NewTextMissingUsageCannotBecomeZeroCharge(t *testing.T) {
	unit, ratio := billing.Price(1_000_000), billing.FullPrice
	pricing := billing.ModelPricing{Model: "una-text", Provider: "una", Type: billing.TypeText, Unit: billing.PerToken, InputPrice: &unit, OutputPrice: &unit, CostInputPrice: &unit, CostOutputPrice: &unit, CacheHitRatio: ratio, CostCacheHitRatio: &ratio, V1Status: billing.V1Enabled, Status: billing.PricingActive}
	row := ParsedRow{RequestType: billing.RequestChat, Raw: RawRow{ID: "p22-missing-usage", TokenID: "77", UpstreamModel: "text", PublicModel: "una-text", RequestID: "server-request", RequestPath: "/v1/chat/completions", Status: billing.RequestFailed, CreatedAt: time.Now().UTC(), IdentityRequired: true}}
	if _, err := BuildRequestLog("log-1", row, Attribution{UserID: "user", APIKeyID: "key"}, CatalogSnapshot{Model: "una-text", Pricing: pricing, CostRatio: ratio}); err == nil {
		t.Fatal("new text fact without trusted usage must Hold, not settle a fabricated zero")
	}
}

func TestP22PriceIdentitySurvivesRedactionAndRejectsDrift(t *testing.T) {
	base := map[string]any{
		"id": "p22-identity", "created_at": "2026-10-25T08:00:01Z", "token_id": "77", "upstream_model": "text", "public_model": "una-text", "request_id": "server-request", "request_path": "/v1/chat/completions", "prompt_tokens": 1, "completion_tokens": 1, "status": "success", "identity_required": true,
	}
	identity := map[string]any{"version": 1, "request_id": "server-request", "accepted_at": "2026-10-25T07:59:59.123456Z", "public_model": "una-text", "pricing_id": "price-1", "pricing_revision": 1, "acceptance_operation_id": "acceptance-op-1", "gate_generation": 3}
	base["request_price_identity"] = identity
	raw, _ := json.Marshal(base)
	var row RawRow
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseLogRow(row)
	if err != nil {
		t.Fatal(err)
	}
	redacted, err := RedactLogRow(parsed.Raw)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]json.RawMessage
	_ = json.Unmarshal(redacted, &saved)
	if len(saved["request_price_identity"]) == 0 {
		t.Fatal("redaction discarded immutable accepted price identity")
	}
	for _, field := range []string{"request_id", "public_model", "pricing_revision", "accepted_at", "gate_generation"} {
		t.Run(field, func(t *testing.T) {
			changed := make(map[string]any)
			for k, v := range identity {
				changed[k] = v
			}
			switch field {
			case "pricing_revision", "gate_generation":
				changed[field] = 0
			case "accepted_at":
				changed[field] = "2026-10-25T08:00:02Z"
			default:
				changed[field] = "different"
			}
			base["request_price_identity"] = changed
			raw, _ := json.Marshal(base)
			var invalid RawRow
			_ = json.Unmarshal(raw, &invalid)
			if _, err := ParseLogRow(invalid); err == nil {
				t.Fatal("accepted invalid or conflicting immutable price identity")
			}
		})
	}
}
