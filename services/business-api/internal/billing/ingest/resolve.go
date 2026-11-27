package ingest

import (
	"fmt"
	"math/big"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

func BuildRequestLog(id string, row ParsedRow, attribution Attribution, catalog CatalogSnapshot) (billing.RequestLog, error) {
	if row.Raw.IdentityRequired && catalog.Pricing.Unit == billing.PerToken && !hasBillableUsage(row, billing.PerToken) {
		return billing.RequestLog{}, ErrPricingMissing
	}
	if imageContractUnknown(row.Raw) || row.RequestType == billing.RequestImage || catalog.Pricing.Unit == billing.PerImage {
		return billing.RequestLog{}, ErrImageContractUnknown
	}
	if id == "" || attribution.UserID == "" || attribution.APIKeyID == "" || catalog.Model == "" {
		return billing.RequestLog{}, fmt.Errorf("%w: resolved billing identifiers are incomplete", billing.ErrValidation)
	}
	pricing := catalog.Pricing
	if pricing.Status != billing.PricingActive || (pricing.V1Status != billing.V1Candidate && pricing.V1Status != billing.V1Enabled) {
		return billing.RequestLog{}, ErrPricingMissing
	}
	log := billing.RequestLog{
		ID: id, NewAPILogID: row.Raw.ID, UserID: attribution.UserID, APIKeyID: attribution.APIKeyID,
		NewAPITokenID: row.Raw.TokenID, Model: catalog.Model, UpstreamModel: row.Raw.UpstreamModel,
		ChannelID: catalog.ChannelID, ChannelName: catalog.ChannelName, Provider: catalog.Provider,
		RequestType: row.RequestType, PromptTokens: row.Raw.PromptTokens, CachedPromptTokens: row.Raw.CachedPromptTokens,
		CompletionTokens: row.Raw.CompletionTokens, ImageCount: row.Raw.ImageCount, NewAPIQuota: row.Quota,
		LatencyMS: row.Raw.LatencyMS, Status: row.Raw.Status, ErrorCode: row.Raw.ErrorCode,
		ErrorMessage: normalizedErrorMessage(row.Raw.Status), CreatedAt: row.Raw.CreatedAt.UTC(),
	}
	if log.PromptTokens != nil && log.CachedPromptTokens != nil {
		value := *log.PromptTokens - *log.CachedPromptTokens
		log.UncachedPromptTokens = &value
	}
	billableUsage := hasBillableUsage(row, pricing.Unit)
	if row.Raw.Status == billing.RequestSuccess && !billableUsage {
		return billing.RequestLog{}, fmt.Errorf("%w: success row lacks billable usage", billing.ErrValidation)
	}
	if err := applySellingSnapshot(&log, row, pricing, billableUsage); err != nil {
		return billing.RequestLog{}, err
	}
	if err := applyCostSnapshot(&log, row, pricing, catalog.CostRatio, billableUsage); err != nil {
		return billing.RequestLog{}, err
	}
	if err := log.Validate(); err != nil {
		return billing.RequestLog{}, err
	}
	return log, nil
}

func hasBillableUsage(row ParsedRow, unit billing.PricingUnit) bool {
	switch unit {
	case billing.PerToken:
		return row.Raw.PromptTokens != nil && row.Raw.CompletionTokens != nil
	case billing.PerImage:
		return false
	case billing.PerRequest:
		// 成功请求本身就是一次计费单位；失败或超时没有明确 usage 时保持零成本。
		return row.Raw.Status == billing.RequestSuccess
	case billing.PerSecond:
		// 当前固定日志契约没有 duration_seconds，禁止借用 image_count 猜测时长。
		return false
	default:
		return false
	}
}

func applySellingSnapshot(log *billing.RequestLog, row ParsedRow, pricing billing.ModelPricing, billable bool) error {
	if pricing.Unit == billing.PerImage {
		return ErrImageContractUnknown
	}
	switch pricing.Unit {
	case billing.PerToken:
		if pricing.InputPrice == nil || pricing.OutputPrice == nil {
			return ErrPricingMissing
		}
		input, output := *pricing.InputPrice, *pricing.OutputPrice
		cached, err := applyRatio(input, pricing.CacheHitRatio)
		if err != nil {
			return err
		}
		log.InputPriceSnapshot, log.CachedInputPriceSnapshot, log.OutputPriceSnapshot = &input, &cached, &output
		if !billable {
			log.Cost = 0
			return nil
		}
		cachedTokens := int64(0)
		if row.Raw.CachedPromptTokens != nil {
			cachedTokens = *row.Raw.CachedPromptTokens
		}
		cost, err := billing.ComputeTokenCost(billing.TokenUsage{PromptTokens: *row.Raw.PromptTokens, CachedPromptTokens: cachedTokens, CompletionTokens: *row.Raw.CompletionTokens}, billing.TokenPrices{InputPrice: input, OutputPrice: output, CacheHitRatio: pricing.CacheHitRatio})
		if err != nil {
			return err
		}
		log.Cost = cost
	case billing.PerRequest, billing.PerSecond:
		if pricing.UnitPrice == nil {
			return ErrPricingMissing
		}
		unit := *pricing.UnitPrice
		log.UnitPriceSnapshot = &unit
		if !billable {
			log.Cost = 0
			return nil
		}
		cost, err := billing.ComputeUnitCost(1, unit)
		if err != nil {
			return err
		}
		log.Cost = cost
	default:
		return ErrPricingMissing
	}
	return nil
}

func applyCostSnapshot(log *billing.RequestLog, row ParsedRow, pricing billing.ModelPricing, channelRatio billing.Ratio, billable bool) error {
	if pricing.Unit == billing.PerImage {
		return ErrImageContractUnknown
	}
	var base billing.Price
	if !billable {
		zero := billing.Price(0)
		log.UpstreamCost, log.GrossMargin = &zero, &zero
		return nil
	}
	switch pricing.Unit {
	case billing.PerToken:
		if pricing.CostInputPrice == nil || pricing.CostOutputPrice == nil || pricing.CostCacheHitRatio == nil {
			return ErrPricingMissing
		}
		cachedTokens := int64(0)
		if row.Raw.CachedPromptTokens != nil {
			cachedTokens = *row.Raw.CachedPromptTokens
		}
		value, err := billing.ComputeTokenCost(billing.TokenUsage{PromptTokens: *row.Raw.PromptTokens, CachedPromptTokens: cachedTokens, CompletionTokens: *row.Raw.CompletionTokens}, billing.TokenPrices{InputPrice: *pricing.CostInputPrice, OutputPrice: *pricing.CostOutputPrice, CacheHitRatio: *pricing.CostCacheHitRatio})
		if err != nil {
			return err
		}
		base = value
	case billing.PerRequest, billing.PerSecond:
		if pricing.CostUnitPrice == nil {
			return ErrPricingMissing
		}
		value, err := billing.ComputeUnitCost(1, *pricing.CostUnitPrice)
		if err != nil {
			return err
		}
		base = value
	default:
		return ErrPricingMissing
	}
	upstream, err := applyRatio(base, channelRatio)
	if err != nil {
		return err
	}
	margin := log.Cost - upstream
	log.UpstreamCost, log.GrossMargin = &upstream, &margin
	return nil
}

func applyRatio(value billing.Price, ratio billing.Ratio) (billing.Price, error) {
	if value < 0 || ratio < 0 {
		return 0, billing.ErrValidation
	}
	product := new(big.Int).Mul(big.NewInt(int64(value)), big.NewInt(int64(ratio)))
	divisor := big.NewInt(10_000)
	quotient, remainder := new(big.Int).QuoRem(product, divisor, new(big.Int))
	if new(big.Int).Lsh(remainder, 1).Cmp(divisor) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if !quotient.IsInt64() {
		return 0, billing.ErrAmountOverflow
	}
	result := billing.Price(quotient.Int64())
	if result > billing.MaxCost {
		return 0, billing.ErrAmountOverflow
	}
	return result, nil
}

func normalizedErrorMessage(status billing.RequestStatus) string {
	switch status {
	case billing.RequestTimeout:
		return "上游请求超时"
	case billing.RequestFailed:
		return "上游请求失败"
	default:
		return ""
	}
}
