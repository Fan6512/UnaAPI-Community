package billing

import (
	"math/big"
	"testing"
)

func TestExecutionPricingCategoryIsImmutableAcrossAdmissionStates(t *testing.T) {
	for _, state := range []V1Status{V1Candidate, V1Enabled, V1Unsupported, V1BlockedByPoC} {
		before := ModelPricing{Type: TypeText, Unit: PerToken, V1Status: state}
		for _, after := range []ModelPricing{{Type: TypeImage, Unit: PerImage}, {Type: TypeText, Unit: PerImage}, {Type: TypeVideo, Unit: PerToken}} {
			if err := ValidateExecutionPricingTransition(before, after); err != ErrExecutionPricingIdentity {
				t.Fatalf("state=%s category=%s/%s err=%v", state, after.Type, after.Unit, err)
			}
		}
		if err := ValidateExecutionPricingTransition(before, before); err != nil {
			t.Fatal(err)
		}
	}
	if err := ValidateExecutionPricingTransition(ModelPricing{Type: TypeImage, Unit: PerImage}, ModelPricing{Type: TypeVideo, Unit: PerToken}); err != nil {
		t.Fatalf("unrelated nontext transition changed: %v", err)
	}
}

func TestExecutionPricingConvertsRMBPerMillionWithoutWalletMutation(t *testing.T) {
	p, err := parseAdminPricingInput(adminPricingTestInput("standard-text"))
	if err != nil {
		t.Fatal(err)
	}
	input, output, cost := Price(14_600_000), Price(29_200_000), Price(5_000_000)
	p.InputPrice, p.OutputPrice, p.CostInputPrice, p.CostOutputPrice = &input, &output, &cost, &cost
	p.CacheHitRatio = Ratio(2500)
	got, err := BuildExecutionPricing(p, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 7 || got.ModelRatio != "1.000000000000000000" || got.CompletionRatio != "2.000000000000000000" || got.CacheRatio != "0.2500" || got.GroupRatio != "1" || got.QuotaPerUnit != "500000" {
		t.Fatalf("wrong units: %+v", got)
	}
	// 1000 uncached + 500 cached + 200 completion -> 1525 quota，不能直接当人民币。
	quota := new(big.Rat).Mul(big.NewRat(1525, 1), mustExecutionRatio(t, got.ModelRatio))
	if quota.Cmp(big.NewRat(1525, 1)) != 0 {
		t.Fatal(quota)
	}
	if *p.InputPrice != input || *p.CostInputPrice != cost {
		t.Fatal("conversion changed source prices")
	}
	for _, invalid := range []string{"unknown-cost", "zero-input", "wrong-unit", "zero-version", "fork-ratio-bound"} {
		q, version := p, uint64(7)
		switch invalid {
		case "unknown-cost":
			q.CostInputPrice = nil
		case "zero-input":
			zero := Price(0)
			q.InputPrice = &zero
		case "wrong-unit":
			q.Unit = PerRequest
		case "zero-version":
			version = 0
		case "fork-ratio-bound":
			minimum, maximum := Price(1), MaxUnitPrice
			q.InputPrice, q.OutputPrice = &minimum, &maximum
		}
		if _, err := BuildExecutionPricing(q, version); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
}

func mustExecutionRatio(t *testing.T, value string) *big.Rat {
	t.Helper()
	r, ok := new(big.Rat).SetString(value)
	if !ok {
		t.Fatal(value)
	}
	return r
}
