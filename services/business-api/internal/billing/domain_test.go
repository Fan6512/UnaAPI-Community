package billing

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParsePriceRoundTripAndBounds(t *testing.T) {
	price, err := ParsePrice("1.000000", MaxUnitPrice)
	if err != nil || price != 1_000_000 {
		t.Fatalf("unexpected parse: %d %v", price, err)
	}
	if price.String() != "1.000000" {
		t.Fatalf("unexpected format: %s", price)
	}
	margin, err := ParsePrice("-0.250000", MaxCost)
	if err != nil || margin != -250_000 {
		t.Fatalf("negative margins must parse for gross_margin: %d %v", margin, err)
	}
	for _, bad := range []string{"", ".", "1.2345678", "10000.000000", "abc", "1..2"} {
		if _, err := ParsePrice(bad, MaxUnitPrice); !errors.Is(err, ErrValidation) {
			t.Errorf("expected ErrValidation for %q, got %v", bad, err)
		}
	}
	if max, err := ParsePrice("9999.999999", MaxUnitPrice); err != nil || max != MaxUnitPrice {
		t.Fatalf("upper bound must parse exactly: %d %v", max, err)
	}
}

func TestParseRatioAndQuotaBounds(t *testing.T) {
	ratio, err := ParseRatio("0.5000")
	if err != nil || ratio != 5_000 || ratio.String() != "0.5000" {
		t.Fatalf("unexpected ratio: %d %v", ratio, err)
	}
	if _, err := ParseRatio("-0.0001"); !errors.Is(err, ErrValidation) {
		t.Fatalf("negative ratio must fail: %v", err)
	}
	if _, err := ParseRatio("100.0000"); !errors.Is(err, ErrValidation) {
		t.Fatalf("ratio above DECIMAL(6,4) must fail: %v", err)
	}
	quota, err := ParseQuota("123456.789012")
	if err != nil || quota.String() != "123456.789012" {
		t.Fatalf("unexpected quota: %s %v", quota, err)
	}
}

func TestCanTransitionV1Matrix(t *testing.T) {
	allowed := [][2]V1Status{
		{V1Candidate, V1Candidate}, {V1Candidate, V1Enabled}, {V1Candidate, V1Unsupported}, {V1Candidate, V1BlockedByPoC},
		{V1Enabled, V1Unsupported}, {V1Enabled, V1BlockedByPoC}, {V1Enabled, V1Enabled},
		{V1Unsupported, V1Candidate}, {V1BlockedByPoC, V1Candidate},
	}
	for _, pair := range allowed {
		if !CanTransitionV1(pair[0], pair[1]) {
			t.Errorf("expected %s -> %s to be allowed", pair[0], pair[1])
		}
	}
	// No path re-enables a model without a fresh candidate admission decision.
	denied := [][2]V1Status{
		{V1Enabled, V1Candidate}, {V1Unsupported, V1Enabled}, {V1BlockedByPoC, V1Enabled}, {V1Unsupported, V1BlockedByPoC},
	}
	for _, pair := range denied {
		if CanTransitionV1(pair[0], pair[1]) {
			t.Errorf("expected %s -> %s to be denied", pair[0], pair[1])
		}
	}
}

func price(v Price) *Price { return &v }

func validTokenPricing() ModelPricing {
	return ModelPricing{
		Model: "deepseek-v3", DisplayName: "DeepSeek V3", Provider: "chinamobile",
		Type: TypeText, Unit: PerToken,
		InputPrice: price(1_000_000), OutputPrice: price(4_000_000),
		CacheHitRatio: FullPrice, V1Status: V1Candidate, Status: PricingActive,
	}
}

func TestModelPricingValidateEnforcesUnitRequirements(t *testing.T) {
	if err := validTokenPricing().Validate(); err != nil {
		t.Fatal(err)
	}
	missingOutput := validTokenPricing()
	missingOutput.OutputPrice = nil
	if err := missingOutput.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatalf("per_token without output_price must fail: %v", err)
	}
	image := validTokenPricing()
	image.Type = TypeImage
	image.Unit = PerImage
	image.UnitPrice = nil
	if err := image.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatalf("per_image without unit_price must fail: %v", err)
	}
	image.UnitPrice = price(500_000)
	if err := image.Validate(); err != nil {
		t.Fatal(err)
	}
	badRatio := validTokenPricing()
	badRatio.CacheHitRatio = FullPrice + 1
	if err := badRatio.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatalf("cache_hit_ratio above 1 must fail: %v", err)
	}
}

func validMapping() ChannelMapping {
	return ChannelMapping{
		Model: "deepseek-v3", ChannelName: "chinamobile-primary", UpstreamModel: "upstream-deepseek-v3",
		Priority: 10, Weight: 1, CostRatio: FullPrice, Status: MappingActive,
	}
}

func TestChannelMappingValidate(t *testing.T) {
	if err := validMapping().Validate(); err != nil {
		t.Fatal(err)
	}
	zeroWeight := validMapping()
	zeroWeight.Weight = 0
	if err := zeroWeight.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatalf("weight 0 must fail: %v", err)
	}
	zeroRatio := validMapping()
	zeroRatio.CostRatio = 0
	if err := zeroRatio.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatalf("cost_ratio 0 must fail: %v", err)
	}
	badEvidence := validMapping()
	badEvidence.VerificationEvidence = []byte("{not json")
	if err := badEvidence.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatalf("invalid evidence JSON must fail: %v", err)
	}
}

func count(v int64) *int64 { return &v }

func validLog(newapiLogID string) RequestLog {
	return RequestLog{
		NewAPILogID: newapiLogID, UserID: "user-a", APIKeyID: "key-a",
		Model: "deepseek-v3", RequestType: RequestChat, Status: RequestSuccess,
		PromptTokens: count(100), CachedPromptTokens: count(20), CompletionTokens: count(10),
		Cost: 120,
	}
}

func TestRequestLogValidate(t *testing.T) {
	if err := validLog("log-1").Validate(); err != nil {
		t.Fatal(err)
	}
	cachedOverflow := validLog("log-2")
	cachedOverflow.CachedPromptTokens = count(101)
	if err := cachedOverflow.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatalf("cached > prompt must fail: %v", err)
	}
	inconsistent := validLog("log-3")
	inconsistent.UncachedPromptTokens = count(99)
	if err := inconsistent.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatalf("inconsistent uncached tokens must fail: %v", err)
	}
	negativeCost := validLog("log-4")
	negativeCost.Cost = -1
	if err := negativeCost.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatalf("negative cost must fail: %v", err)
	}
	longError := validLog("log-5")
	longError.ErrorMessage = strings.Repeat("x", 256)
	if err := longError.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatalf("oversized error_message must fail: %v", err)
	}
	missingID := validLog("")
	if err := missingID.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatalf("missing newapi_log_id must fail: %v", err)
	}
}

func TestMemoryUpsertPricingEnforcesV1Transitions(t *testing.T) {
	repo := NewMemory()
	ctx := context.Background()
	created, err := repo.UpsertPricing(ctx, validTokenPricing())
	if err != nil {
		t.Fatal(err)
	}
	enabled := created
	enabled.V1Status = V1Enabled
	if _, err := repo.UpsertPricing(ctx, enabled); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateMapping(ctx, validMapping()); err != nil {
		t.Fatal(err)
	}
	backToCandidate := enabled
	backToCandidate.V1Status = V1Candidate
	if _, err := repo.UpsertPricing(ctx, backToCandidate); !errors.Is(err, ErrStateTransition) {
		t.Fatalf("enabled -> candidate must be rejected, got %v", err)
	}
	listed, err := repo.ListEnabledPricing(ctx)
	if err != nil || len(listed) != 1 || listed[0].V1Status != V1Enabled {
		t.Fatalf("unexpected enabled list: %+v %v", listed, err)
	}
}

func TestMemoryEnabledCatalogRequiresServingAndActiveMapping(t *testing.T) {
	repo := NewMemory()
	ctx := context.Background()
	pricing, err := repo.UpsertPricing(ctx, validTokenPricing())
	if err != nil {
		t.Fatal(err)
	}
	pricing.V1Status = V1Enabled
	pricing, err = repo.UpsertPricing(ctx, pricing)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetEnabledPricing(ctx, pricing.Model); !errors.Is(err, ErrNotFound) {
		t.Fatalf("model without active mapping must stay hidden, got %v", err)
	}
	if _, err := repo.CreateMapping(ctx, validMapping()); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetEnabledPricing(ctx, pricing.Model); err != nil {
		t.Fatalf("serving model with active mapping must be visible: %v", err)
	}
	pricing.Serving = false
	if _, err := repo.UpsertPricing(ctx, pricing); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetEnabledPricing(ctx, pricing.Model); !errors.Is(err, ErrNotFound) {
		t.Fatalf("serving=false model must stay hidden, got %v", err)
	}
}

func TestMemoryInsertIdempotentKeepsFirstFact(t *testing.T) {
	repo := NewMemory()
	ctx := context.Background()
	first, inserted, err := repo.InsertIdempotent(ctx, validLog("newapi-1"))
	if err != nil || !inserted {
		t.Fatalf("first insert must succeed: %v inserted=%v", err, inserted)
	}
	replay := validLog("newapi-1")
	replay.Cost = 999_999 // a replay must never mutate the stored fact
	stored, inserted, err := repo.InsertIdempotent(ctx, replay)
	if err != nil || inserted {
		t.Fatalf("replay must be a no-op: %v inserted=%v", err, inserted)
	}
	if stored.ID != first.ID || stored.Cost != first.Cost {
		t.Fatalf("replay mutated the stored row: %+v vs %+v", stored, first)
	}
}

func TestMemoryMarkBilledIsSingleShotCAS(t *testing.T) {
	repo := NewMemory()
	ctx := context.Background()
	stored, _, err := repo.InsertIdempotent(ctx, validLog("newapi-2"))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkBilled(ctx, stored.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkBilled(ctx, stored.ID, time.Now()); !errors.Is(err, ErrAlreadyBilled) {
		t.Fatalf("second MarkBilled must fail with ErrAlreadyBilled, got %v", err)
	}
	if err := repo.MarkBilled(ctx, "missing", time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing log must fail with ErrNotFound, got %v", err)
	}
}

func TestMemoryMappingVersionGuards(t *testing.T) {
	repo := NewMemory()
	ctx := context.Background()
	created, err := repo.CreateMapping(ctx, validMapping())
	if err != nil || created.DesiredVersion != 1 || created.SyncedVersion != nil {
		t.Fatalf("unexpected created mapping: %+v %v", created, err)
	}
	updated, err := repo.UpdateMappingDesired(ctx, created)
	if err != nil || updated.DesiredVersion != 2 {
		t.Fatalf("desired_version must bump to 2: %+v %v", updated, err)
	}
	stale := created // still carries desired_version 1
	if _, err := repo.UpdateMappingDesired(ctx, stale); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale update must conflict, got %v", err)
	}
	if err := repo.MarkMappingSynced(ctx, created.ID, 1); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale sync confirmation must not overwrite newer intent, got %v", err)
	}
	if err := repo.MarkMappingSynced(ctx, created.ID, 2); err != nil {
		t.Fatal(err)
	}
	listed, err := repo.ListMappingsByModel(ctx, created.Model)
	if err != nil || len(listed) != 1 || listed[0].SyncedVersion == nil || *listed[0].SyncedVersion != 2 {
		t.Fatalf("unexpected mapping list: %+v %v", listed, err)
	}
}

func TestMemoryListByUserIsOwnerScopedWithStableCursor(t *testing.T) {
	repo := NewMemory()
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Second)
	for i, spec := range []struct {
		logID string
		user  string
		at    time.Time
	}{
		{"a-1", "user-a", base.Add(-3 * time.Second)},
		{"a-2", "user-a", base.Add(-2 * time.Second)},
		{"a-3", "user-a", base.Add(-1 * time.Second)},
		{"b-1", "user-b", base},
	} {
		log := validLog(spec.logID)
		log.UserID = spec.user
		log.CreatedAt = spec.at
		if _, _, err := repo.InsertIdempotent(ctx, log); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}
	page, err := repo.ListByUser(ctx, "user-a", 2, nil)
	if err != nil || len(page) != 2 {
		t.Fatalf("unexpected first page: %d %v", len(page), err)
	}
	for _, item := range page {
		if item.UserID != "user-a" {
			t.Fatalf("cross-user leak: %+v", item)
		}
	}
	rest, err := repo.ListByUser(ctx, "user-a", 2, &LogCursor{CreatedAt: page[1].CreatedAt, ID: page[1].ID})
	if err != nil || len(rest) != 1 || rest[0].NewAPILogID != "a-1" {
		t.Fatalf("unexpected cursor page: %+v %v", rest, err)
	}
}

func TestImageCapabilitiesV1Validation(t *testing.T) {
	source := `{"version":1,"operation":"generation","request_profile":"openai_images","size_mode":"choices","default_size":"1024x1024","allowed_sizes":["1024x1024","1024x1536"],"custom_size":null,"max_n":1,"streaming":false,"quality_values":[],"style_values":["natural"],"output_formats":["png"],"supports_watermark":false,"rules_source":"rules","confirmed":true}`
	cases := []struct {
		name, from, to string
		valid          bool
	}{
		{"choices", "", "", true},
		{"tiers", `"size_mode":"choices","default_size":"1024x1024","allowed_sizes":["1024x1024","1024x1536"]`, `"size_mode":"tiers","default_size":"2K","allowed_sizes":["2K","4K"]`, true},
		{"provider default", `"size_mode":"choices","default_size":"1024x1024","allowed_sizes":["1024x1024","1024x1536"]`, `"size_mode":"provider_default","default_size":null,"allowed_sizes":[]`, true},
		{"valid range", `"size_mode":"choices","default_size":"1024x1024","allowed_sizes":["1024x1024","1024x1536"],"custom_size":null`, `"size_mode":"custom_range","default_size":"1024x1024","allowed_sizes":[],"custom_size":{"min_width":512,"max_width":1536,"min_height":512,"max_height":1536,"step":256}`, true},
		{"missing range", `"size_mode":"choices"`, `"size_mode":"custom_range"`, false},
		{"malformed size", "1024x1536", "0x1536", false},
		{"wrong default", `"default_size":"1024x1024"`, `"default_size":"4K"`, false},
		{"wrong size mode", `"size_mode":"choices"`, `"size_mode":"tiers"`, false},
		{"duplicate serialized size", "1024x1536", " 1024x1024 ", false},
		{"missing source", `"rules_source":"rules"`, `"rules_source":"  "`, false},
		{"multi-output", `"max_n":1`, `"max_n":2`, false},
		{"streaming", `"streaming":false`, `"streaming":true`, false},
		{"null flag", `"streaming":false`, `"streaming":null`, false},
		{"unknown field", `"confirmed":true`, `"confirmed":true,"header":"extra"`, false},
		{"missing nullable field", `"custom_size":null,`, "", false},
		{"unknown profile", "openai_images", "arbitrary", false},
		{"unknown format", "png", "gif", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := validateImageCapabilities(json.RawMessage(strings.Replace(source, tc.from, tc.to, 1)))
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%t, got err=%v", tc.valid, err)
			}
		})
	}
	legacy := ChannelMapping{
		Model: "old-image", ChannelName: "old-channel", UpstreamModel: "old-upstream", Weight: 1, CostRatio: FullPrice,
		Status: MappingActive, VerificationEvidence: json.RawMessage(`{"legacy":true}`),
	}
	if err := legacy.Validate(); err != nil {
		t.Fatalf("legacy mapping rejected: %v", err)
	}
	for _, malformed := range []string{`{"image_capabilities":null}`, `{"image_capabilities":` + source + "}"} {
		legacy.VerificationEvidence = json.RawMessage(malformed)
		if err := legacy.Validate(); !errors.Is(err, ErrValidation) {
			t.Fatalf("malformed new evidence accepted: %v", err)
		}
	}
}
