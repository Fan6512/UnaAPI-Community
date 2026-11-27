package billing

import (
	"fmt"
	"math/big"
)

// TokenUsage is the per-request token breakdown parsed from a NewAPI log.
type TokenUsage struct {
	PromptTokens       int64
	CachedPromptTokens int64
	CompletionTokens   int64
}

// TokenPrices is the selling-price snapshot applied to one request.
// CacheHitRatio FullPrice (1.0000) is the V1 default: no cache discount.
type TokenPrices struct {
	InputPrice    Price // yuan per million tokens, DECIMAL(10,6)
	OutputPrice   Price // yuan per million tokens, DECIMAL(10,6)
	CacheHitRatio Ratio
}

var (
	bigPriceScale = big.NewInt(priceScale)
	bigRatioScale = big.NewInt(ratioScale)
)

// divRoundHalfUp divides value by divisor rounding half away from zero for
// non-negative inputs. Rounding is a fixed billing contract: changing it
// would silently re-price history.
func divRoundHalfUp(value, divisor *big.Int) *big.Int {
	quotient, remainder := new(big.Int).QuoRem(value, divisor, new(big.Int))
	doubled := new(big.Int).Lsh(remainder, 1)
	if doubled.Cmp(divisor) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	return quotient
}

func boundedCost(value *big.Int) (Price, error) {
	if !value.IsInt64() {
		return 0, ErrAmountOverflow
	}
	cost := Price(value.Int64())
	if cost < 0 || cost > MaxCost {
		return 0, ErrAmountOverflow
	}
	return cost, nil
}

// ComputeTokenCost implements the section 9.3 formula in integer micro-yuan:
//
//	uncached/1e6*input + cached/1e6*input*cache_hit_ratio + completion/1e6*output
//
// Each of the three terms rounds half-up independently to one micro-yuan.
// cached > prompt fails closed instead of silently truncating.
func ComputeTokenCost(usage TokenUsage, prices TokenPrices) (Price, error) {
	if usage.PromptTokens < 0 || usage.CachedPromptTokens < 0 || usage.CompletionTokens < 0 ||
		usage.PromptTokens > maxTokens || usage.CachedPromptTokens > maxTokens || usage.CompletionTokens > maxTokens {
		return 0, fmt.Errorf("%w: token counts must be within [0, 2^31]", ErrValidation)
	}
	if usage.CachedPromptTokens > usage.PromptTokens {
		return 0, fmt.Errorf("%w: cached_prompt_tokens exceeds prompt_tokens", ErrValidation)
	}
	if prices.InputPrice < 0 || prices.InputPrice > MaxUnitPrice || prices.OutputPrice < 0 || prices.OutputPrice > MaxUnitPrice {
		return 0, fmt.Errorf("%w: prices must be within [0, %s]", ErrValidation, MaxUnitPrice)
	}
	if !validCacheRatio(prices.CacheHitRatio) {
		return 0, fmt.Errorf("%w: cache_hit_ratio must be within [0,1]", ErrValidation)
	}
	uncached := usage.PromptTokens - usage.CachedPromptTokens

	uncachedCost := divRoundHalfUp(new(big.Int).Mul(big.NewInt(uncached), big.NewInt(int64(prices.InputPrice))), bigPriceScale)

	cachedProduct := new(big.Int).Mul(big.NewInt(usage.CachedPromptTokens), big.NewInt(int64(prices.InputPrice)))
	cachedProduct.Mul(cachedProduct, big.NewInt(int64(prices.CacheHitRatio)))
	cachedCost := divRoundHalfUp(cachedProduct, new(big.Int).Mul(bigPriceScale, bigRatioScale))

	completionCost := divRoundHalfUp(new(big.Int).Mul(big.NewInt(usage.CompletionTokens), big.NewInt(int64(prices.OutputPrice))), bigPriceScale)

	total := new(big.Int).Add(uncachedCost, cachedCost)
	total.Add(total, completionCost)
	cost, err := boundedCost(total)
	if err != nil {
		return 0, fmt.Errorf("token cost: %w", err)
	}
	return cost, nil
}

// ComputeUnitCost bills per_image / per_second / per_request models:
// count units at unitPrice micro-yuan each.
func ComputeUnitCost(count int64, unitPrice Price) (Price, error) {
	if count < 0 || count > maxTokens {
		return 0, fmt.Errorf("%w: unit count must be within [0, 2^31]", ErrValidation)
	}
	if unitPrice < 0 || unitPrice > MaxUnitPrice {
		return 0, fmt.Errorf("%w: unit_price must be within [0, %s]", ErrValidation, MaxUnitPrice)
	}
	total := new(big.Int).Mul(big.NewInt(count), big.NewInt(int64(unitPrice)))
	cost, err := boundedCost(total)
	if err != nil {
		return 0, fmt.Errorf("unit cost: %w", err)
	}
	return cost, nil
}
