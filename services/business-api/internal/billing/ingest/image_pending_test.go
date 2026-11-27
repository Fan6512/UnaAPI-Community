package ingest

import (
	"context"
	"errors"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"testing"
	"time"
)

type img002FixedRepository struct{ *safetyRepository }

func (r *img002FixedRepository) ResolveFixedImage(context.Context, RawRow) (billing.FixedImageSnapshot, error) {
	return billing.FixedImageSnapshot{Contract: billing.FixedImageContract{Scope: "real"}}, nil
}

func TestIMG002RealImageCannotDowngradeWithoutAcceptedPrice(t *testing.T) {
	repo := &img002FixedRepository{safetyRepository: &safetyRepository{}}
	s, err := NewService(&safetySource{}, repo, Config{Overlap: time.Second, PageSize: 10, HoldMaxRetry: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.buildResolved(context.Background(), ParsedRow{RequestType: billing.RequestImage, Raw: RawRow{RequestPath: "/v1/images/generations"}})
	if !errors.Is(err, ErrPricingMissing) {
		t.Fatalf("missing accepted price error=%v", err)
	}
}

func TestImagePendingUsesExactOperationWithoutModelAllowlist(t *testing.T) {
	for _, path := range []string{"/v1/images/generations", "/v1/images/edits"} {
		for _, model := range []string{"sensenova-u1.5-fast", "sensenova-u1.5-lite", "arbitrary-new-model", "sensenvoa-u1.5-ltie"} {
			row := RawRow{RequestPath: path, UpstreamModel: model}
			if !IsImageRow(row) || inferRequestType(path) != billing.RequestImage {
				t.Fatalf("image missed: %s", path)
			}
			if !imageContractUnknown(row) {
				t.Fatalf("missing facts contract accepted: %s %s", path, model)
			}
		}
	}
	for _, path := range []string{"/v1/images", "/V1/images/generations", "/other/images/generations", "/v1/images/generations-extra", "/v1/chat/completions"} {
		if IsImageRow(RawRow{RequestPath: path}) || inferRequestType(path) == billing.RequestImage {
			t.Fatalf("non-image misclassified: %s", path)
		}
	}
	if !IsImageRow(RawRow{ImageFacts: &billing.ImageFacts{}}) {
		t.Fatal("image facts lost")
	}
}

func TestRetryHeldNeverConsumesImagePendingOrLegacyImageBudget(t *testing.T) {
	now := time.Now().UTC()
	row := RawRow{ID: "image", CreatedAt: now, TokenID: "1", UpstreamModel: "any", RequestPath: "/v1/images/edits", Status: billing.RequestTimeout}
	payload, err := RedactLogRow(row)
	if err != nil {
		t.Fatal(err)
	}
	repo := &resolvedDriftRepository{safetyRepository: &safetyRepository{}, retry: []Hold{{ID: "legacy", Reason: HoldCapabilitiesMissing, RedactedPayload: payload}, {ID: "pending", Reason: HoldImageContractPending, RedactedPayload: []byte("invalid")}}}
	s, err := NewService(&safetySource{}, repo, Config{Overlap: time.Second, PageSize: 10, HoldMaxRetry: 1, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	n, d, err := s.RetryHeld(context.Background(), 10)
	if err != nil || n != 0 || d != 2 {
		t.Fatalf("resolved=%d deferred=%d err=%v", n, d, err)
	}
}

func TestPerImagePricingCannotUseLegacyImageCount(t *testing.T) {
	count := int64(2)
	_, err := BuildRequestLog("id", ParsedRow{RequestType: billing.RequestOther, Raw: RawRow{ImageCount: &count}}, Attribution{UserID: "u", APIKeyID: "k"}, CatalogSnapshot{Model: "m", Pricing: billing.ModelPricing{Unit: billing.PerImage}})
	if !errors.Is(err, ErrImageContractUnknown) {
		t.Fatalf("legacy count priced: %v", err)
	}
	row := ParsedRow{Raw: RawRow{ImageCount: &count}}
	pricing := billing.ModelPricing{Unit: billing.PerImage}
	if hasBillableUsage(row, billing.PerImage) {
		t.Fatal("legacy image count is billable")
	}
	for _, billable := range []bool{false, true} {
		if !errors.Is(applySellingSnapshot(&billing.RequestLog{}, row, pricing, billable), ErrImageContractUnknown) {
			t.Fatal("legacy image selling helper accepted")
		}
		if !errors.Is(applyCostSnapshot(&billing.RequestLog{}, row, pricing, billing.FullPrice, billable), ErrImageContractUnknown) {
			t.Fatal("legacy image cost helper accepted")
		}
	}
}
