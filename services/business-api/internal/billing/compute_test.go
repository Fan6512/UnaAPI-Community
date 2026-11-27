package billing

import (
	"errors"
	"testing"
)

// Section 9.4 worked example: 100k prompt tokens with 80k cached, 10k output,
// input 1 yuan/M, output 4 yuan/M, cache ratio 0.5 => exactly 0.10 yuan.
func TestComputeTokenCostMatchesSection94Example(t *testing.T) {
	cost, err := ComputeTokenCost(
		TokenUsage{PromptTokens: 100_000, CachedPromptTokens: 80_000, CompletionTokens: 10_000},
		TokenPrices{InputPrice: 1_000_000, OutputPrice: 4_000_000, CacheHitRatio: 5_000},
	)
	if err != nil {
		t.Fatal(err)
	}
	if cost.String() != "0.100000" {
		t.Fatalf("unexpected cost: %s", cost)
	}
}

// cache_hit_ratio 1.0000 (the V1 default) must degenerate to full price.
func TestComputeTokenCostFullPriceRatioChargesAllInputTokens(t *testing.T) {
	usage := TokenUsage{PromptTokens: 100_000, CachedPromptTokens: 80_000, CompletionTokens: 10_000}
	discounted, err := ComputeTokenCost(usage, TokenPrices{InputPrice: 1_000_000, OutputPrice: 4_000_000, CacheHitRatio: FullPrice})
	if err != nil {
		t.Fatal(err)
	}
	flat, err := ComputeTokenCost(TokenUsage{PromptTokens: 100_000, CompletionTokens: 10_000}, TokenPrices{InputPrice: 1_000_000, OutputPrice: 4_000_000, CacheHitRatio: FullPrice})
	if err != nil {
		t.Fatal(err)
	}
	if discounted != flat || discounted.String() != "0.140000" {
		t.Fatalf("full-price ratio must not discount: %s vs %s", discounted, flat)
	}
}

func TestComputeTokenCostRoundsHalfUpPerTerm(t *testing.T) {
	// 1 token at 0.5 yuan/M is exactly half a micro-yuan: rounds up to 1.
	up, err := ComputeTokenCost(TokenUsage{PromptTokens: 1}, TokenPrices{InputPrice: 500_000, CacheHitRatio: FullPrice})
	if err != nil || up != 1 {
		t.Fatalf("expected half to round up to 1 micro-yuan, got %d err %v", up, err)
	}
	// 1 token at 0.499999 yuan/M is just below half: rounds down to 0.
	down, err := ComputeTokenCost(TokenUsage{PromptTokens: 1}, TokenPrices{InputPrice: 499_999, CacheHitRatio: FullPrice})
	if err != nil || down != 0 {
		t.Fatalf("expected below-half to round down to 0, got %d err %v", down, err)
	}
}

func TestComputeTokenCostZeroUsageIsFree(t *testing.T) {
	cost, err := ComputeTokenCost(TokenUsage{}, TokenPrices{InputPrice: MaxUnitPrice, OutputPrice: MaxUnitPrice, CacheHitRatio: FullPrice})
	if err != nil || cost != 0 {
		t.Fatalf("zero usage must cost zero, got %d err %v", cost, err)
	}
}

func TestComputeTokenCostFailsClosedOnCachedExceedingPrompt(t *testing.T) {
	_, err := ComputeTokenCost(TokenUsage{PromptTokens: 10, CachedPromptTokens: 11}, TokenPrices{InputPrice: 1, CacheHitRatio: FullPrice})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation, got %v", err)
	}
}

func TestComputeTokenCostRejectsNegativeAndOversizedInputs(t *testing.T) {
	cases := []struct {
		usage  TokenUsage
		prices TokenPrices
	}{
		{TokenUsage{PromptTokens: -1}, TokenPrices{CacheHitRatio: FullPrice}},
		{TokenUsage{CompletionTokens: maxTokens + 1}, TokenPrices{CacheHitRatio: FullPrice}},
		{TokenUsage{}, TokenPrices{InputPrice: -1, CacheHitRatio: FullPrice}},
		{TokenUsage{}, TokenPrices{InputPrice: MaxUnitPrice + 1, CacheHitRatio: FullPrice}},
		{TokenUsage{}, TokenPrices{CacheHitRatio: FullPrice + 1}},
		{TokenUsage{}, TokenPrices{CacheHitRatio: -1}},
	}
	for i, tc := range cases {
		if _, err := ComputeTokenCost(tc.usage, tc.prices); !errors.Is(err, ErrValidation) {
			t.Errorf("case %d: expected ErrValidation, got %v", i, err)
		}
	}
}

func TestComputeTokenCostOverflowFailsClosed(t *testing.T) {
	_, err := ComputeTokenCost(TokenUsage{PromptTokens: maxTokens}, TokenPrices{InputPrice: MaxUnitPrice, CacheHitRatio: FullPrice})
	if !errors.Is(err, ErrAmountOverflow) {
		t.Fatalf("expected ErrAmountOverflow, got %v", err)
	}
}

func TestComputeUnitCostMultipliesCountByUnitPrice(t *testing.T) {
	cost, err := ComputeUnitCost(3, 500_000) // 3 images at 0.5 yuan each
	if err != nil {
		t.Fatal(err)
	}
	if cost.String() != "1.500000" {
		t.Fatalf("unexpected unit cost: %s", cost)
	}
}

func TestComputeUnitCostBounds(t *testing.T) {
	if _, err := ComputeUnitCost(-1, 1); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation for negative count, got %v", err)
	}
	if _, err := ComputeUnitCost(1, MaxUnitPrice+1); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation for oversized price, got %v", err)
	}
	if _, err := ComputeUnitCost(maxTokens, MaxUnitPrice); !errors.Is(err, ErrAmountOverflow) {
		t.Fatalf("expected ErrAmountOverflow, got %v", err)
	}
}
