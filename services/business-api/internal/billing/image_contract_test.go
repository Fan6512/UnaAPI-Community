package billing

import (
	"encoding/json"
	"testing"
	"time"
)

func imageFixtureContract() ImagePricingContract {
	sell, buy := Price(300000), Price(100000)
	return ImagePricingContract{Version: 1, FixtureOnly: true, Revision: 1, PricingID: "fixture-pricing", EvidenceRef: "fixture:isolated-contract-v1", Currency: "CNY", Unit: PerImage, SellingPrice: &sell, ProcurementPrice: &buy, CostRatio: FullPrice, Operation: "generation", Size: "NOT_APPLICABLE", SuccessRule: "final_output", ZeroOutputRule: "confirmed_zero", InputImageRule: "NOT_APPLICABLE", FailureRule: "hold", TimeoutRule: "hold", PartialRule: "hold"}
}

func imageFixtureFacts() *ImageFacts {
	n := int64(2)
	return &ImageFacts{Version: 1, Operation: "generation", RequestedCount: 4, RequestedSize: "1024x1024", OutputCount: &n, ObservedItems: &n, Source: "response_data", State: "complete", Submission: "responded"}
}

func TestImageChargeDecisionUsesOnlyConfirmedFinalFacts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*ImageFacts, *ImagePricingContract, *RequestStatus)
		want   ImageDecisionState
	}{
		{"complete", func(*ImageFacts, *ImagePricingContract, *RequestStatus) {}, ImageBillable},
		{"zero", func(f *ImageFacts, _ *ImagePricingContract, _ *RequestStatus) {
			n := int64(0)
			f.OutputCount = &n
			f.ObservedItems = &n
		}, ImageConfirmedZero},
		{"zero-rule-missing", func(f *ImageFacts, c *ImagePricingContract, _ *RequestStatus) {
			n := int64(0)
			f.OutputCount = &n
			f.ObservedItems = &n
			c.ZeroOutputRule = ""
		}, ImageHold},
		{"zero-with-output-size-conflict", func(f *ImageFacts, _ *ImagePricingContract, _ *RequestStatus) {
			n := int64(0)
			f.OutputCount = &n
			f.ObservedItems = &n
			f.OutputSizes = []string{"1024x1024"}
			f.OutputSpecSource = "decoded_payload"
		}, ImageHold},
		{"some-output-sizes-are-observed", func(f *ImageFacts, _ *ImagePricingContract, _ *RequestStatus) {
			f.OutputSizes = []string{"1024x1024"}
			f.OutputSpecSource = "decoded_payload"
		}, ImageBillable},
		{"missing", func(f *ImageFacts, _ *ImagePricingContract, _ *RequestStatus) { f.OutputCount = nil }, ImageHold},
		{"conflict", func(f *ImageFacts, _ *ImagePricingContract, _ *RequestStatus) { n := int64(1); f.DeclaredCount = &n }, ImageHold},
		{"incomplete", func(f *ImageFacts, _ *ImagePricingContract, _ *RequestStatus) { f.State = "incomplete" }, ImageHold},
		{"timeout", func(_ *ImageFacts, _ *ImagePricingContract, s *RequestStatus) { *s = RequestTimeout }, ImageHold},
		{"failure", func(_ *ImageFacts, _ *ImagePricingContract, s *RequestStatus) { *s = RequestFailed }, ImageHold},
		{"submit-unknown", func(f *ImageFacts, _ *ImagePricingContract, _ *RequestStatus) { f.Submission = "unknown" }, ImageHold},
		{"unknown-rule", func(_ *ImageFacts, c *ImagePricingContract, _ *RequestStatus) { c.SuccessRule = "reserved_n" }, ImageHold},
		{"missing-price", func(_ *ImageFacts, c *ImagePricingContract, _ *RequestStatus) { c.ProcurementPrice = nil }, ImageHold},
		{"unknown-facts-version", func(f *ImageFacts, _ *ImagePricingContract, _ *RequestStatus) { f.Version = 2 }, ImageHold},
		{"url-size-unverified", func(_ *ImageFacts, c *ImagePricingContract, _ *RequestStatus) { c.Size = "1024x1024" }, ImageHold},
		{"decoded-size", func(f *ImageFacts, c *ImagePricingContract, _ *RequestStatus) {
			c.Size = "1024x1024"
			f.OutputSizes = []string{"1024x1024", "1024x1024"}
			f.OutputSpecSource = "decoded_payload"
		}, ImageBillable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, stream := range []bool{false, true} {
				f, c, s := imageFixtureFacts(), imageFixtureContract(), RequestSuccess
				tc.mutate(f, &c, &s)
				d := DecideImageCharge(f, s, stream, "/v1/images/generations", c)
				if d.State != tc.want {
					t.Fatalf("stream=%v decision=%+v want=%s", stream, d, tc.want)
				}
				if d.State == ImageBillable && d.Quantity != 2 {
					t.Fatal("request n became billable quantity")
				}
			}
		})
	}
}

func TestImageAmountsPreservesMicroyuanRatioRoundingAndOverflow(t *testing.T) {
	c := imageFixtureContract()
	buy := Price(1)
	c.ProcurementPrice = &buy
	c.CostRatio = 15000
	_, upstream, _, err := ImageAmounts(1, c)
	if err != nil || upstream != 2 {
		t.Fatalf("half-up=%d err=%v", upstream, err)
	}
	buy = MaxUnitPrice
	c.CostRatio = 999999
	if _, _, _, err := ImageAmounts(maxTokens, c); err == nil {
		t.Fatal("overflow accepted")
	}
}

func fixtureImageLog(t *testing.T) RequestLog {
	t.Helper()
	now := time.Date(2026, 10, 24, 1, 0, 0, 0, time.UTC)
	channel := uint64(7)
	c := imageFixtureContract()
	f := imageFixtureFacts()
	d := DecideImageCharge(f, RequestSuccess, false, "/v1/images/generations", c)
	cost, upstream, margin, err := ImageAmounts(d.Quantity, c)
	if err != nil {
		t.Fatal(err)
	}
	return RequestLog{ID: "stored", NewAPILogID: "image-log", UserID: "u", APIKeyID: "k", NewAPITokenID: "1", Model: "public", UpstreamModel: "up", ChannelID: &channel, RequestType: RequestImage, Status: RequestSuccess, ImageCount: &d.Quantity, UnitPriceSnapshot: c.SellingPrice, Cost: cost, UpstreamCost: &upstream, GrossMargin: &margin, CreatedAt: now,
		ImageBillingSnapshot: &ImageBillingSnapshot{Version: 1, Binding: ImageRequestBinding{RequestID: "request", NewAPITokenID: "1", UserID: "u", APIKeyID: "k", PublicModel: "public", UpstreamModel: "up", ChannelID: 7, AcceptedAt: now.Add(-time.Second), RequestedCount: 4, RequestedSize: "1024x1024", Contract: c}, Facts: f, RequestPath: "/v1/images/generations", Decision: d}}
}

func TestImageSnapshotRoundTripRecomputesMoneyAndProtectsIdentity(t *testing.T) {
	original := fixtureImageLog(t)
	if err := original.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*RequestLog){
		func(l *RequestLog) { l.Cost = 0 }, func(l *RequestLog) { l.APIKeyID = "other" }, func(l *RequestLog) { l.ImageBillingSnapshot.Binding.Contract.Revision = 0 }, func(l *RequestLog) { l.ImageBillingSnapshot.Binding.Contract.CostRatio = 0 }, func(l *RequestLog) { l.ImageBillingSnapshot.Facts.OutputCount = nil }, func(l *RequestLog) { l.ImageBillingSnapshot = nil },
	} {
		raw, _ := json.Marshal(original)
		var l RequestLog
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatal(err)
		}
		mutate(&l)
		if l.Validate() == nil {
			t.Fatal("corrupt image snapshot accepted")
		}
	}
	raw, err := EncodeImageSnapshot(original.ImageBillingSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeImageSnapshot(raw)
	if err != nil || !SameImageSnapshot(restored, original.ImageBillingSnapshot) {
		t.Fatalf("roundtrip: %v", err)
	}
	for _, raw := range [][]byte{[]byte(`{"version":3}`), []byte(`{"version":2}`), []byte(`{"version":2,"mode":"fixed_contract"}`), []byte(`{"version":1,"secret":"unexpected"}`), []byte(`{"version":1} {}`)} {
		if _, err := DecodeImageSnapshot(raw); err == nil {
			t.Fatal("unknown snapshot accepted")
		}
	}
}
