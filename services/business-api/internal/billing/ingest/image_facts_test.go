package ingest

import (
	"encoding/json"
	"errors"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"testing"
	"time"
)

func TestImageFactsRetainedButNeverPriced(t *testing.T) {
	zero := int64(0)
	row := RawRow{ID: "image-1", CreatedAt: time.Now(), TokenID: "1", UpstreamModel: "sensenova-u1.5-lite", RequestPath: "/v1/images/generations", Status: billing.RequestSuccess,
		ImageFacts: &billing.ImageFacts{Version: 1, RequestedCount: 2, OutputCount: &zero, Source: "response_data", State: "complete", Submission: "responded", Operation: "generation"}}
	parsed, err := ParseLogRow(row)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := RedactLogRow(parsed.Raw)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeRedactedLogRow(payload)
	if err != nil {
		t.Fatal(err)
	}
	if restored.ImageFacts == nil || restored.ImageFacts.OutputCount == nil || *restored.ImageFacts.OutputCount != 0 {
		t.Fatalf("lost zero: %s", payload)
	}
	_, err = BuildRequestLog("id", parsed, Attribution{UserID: "u", APIKeyID: "k"}, CatalogSnapshot{Model: "public"})
	if !errors.Is(err, ErrImageContractUnknown) {
		t.Fatalf("image fact reached pricing: %v", err)
	}
	row.ImageFacts.RequestedSize = "https://secret/prompt"
	if _, err := RedactLogRow(row); err == nil {
		t.Fatal("unsafe fact persisted")
	}
	_ = json.Valid(payload)
}
