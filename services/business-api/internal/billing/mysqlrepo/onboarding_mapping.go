package mysqlrepo

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
)

var onboardingCostDecimal = regexp.MustCompile(`^\d{1,4}(?:\.\d{1,6})?$`)

// 只验证首次严格上架写入；调用方必须先恢复 receipt，再锁定模型价格并完成 revision CAS。
func validateOnboardingMapping(pricing billing.ModelPricing, mutation channeladmin.MappingMutation) error {
	if pricing.Type == billing.TypeImage {
		mapping := mutation.Mapping
		if pricing.Unit != billing.PerImage || mutation.ExpectedPricingRevision == 0 {
			return channeladmin.ErrValidation
		}
		if mapping.DeclaresImageCapabilities() {
			revision, err := mapping.ImageEvidencePricingRevision()
			if pricing.Status != billing.PricingActive ||
				(pricing.V1Status != billing.V1Candidate && pricing.V1Status != billing.V1Enabled) ||
				(pricing.Serving && mapping.Status != billing.MappingDisabled) ||
				err != nil || revision != mutation.ExpectedPricingRevision {
				return channeladmin.ErrValidation
			}
			if _, err := mapping.PlannedImageContract(); err == nil {
				if mapping.Status != billing.MappingDisabled {
					return channeladmin.ErrValidation
				}
				return nil
			}
		} else if pricing.V1Status != billing.V1Enabled {
			return channeladmin.ErrValidation
		}
		_, err := billing.ParseFixedImageContract(mapping.VerificationEvidence)
		return err
	}
	var evidence struct {
		PriceSource struct {
			Kind       string `json:"kind"`
			Reference  string `json:"reference"`
			Currency   string `json:"currency"`
			Unit       string `json:"unit"`
			ChannelID  string `json:"channel_id"`
			ObservedAt string `json:"observed_at"`
			Input      string `json:"input"`
			Output     string `json:"output"`
		} `json:"price_source"`
		CompatibilityConfirmed bool   `json:"compatibility_confirmed"`
		UpstreamCallVerified   *bool  `json:"upstream_call_verified"`
		PricingRevision        uint64 `json:"pricing_revision"`
	}
	decoder := json.NewDecoder(bytes.NewReader(mutation.Mapping.VerificationEvidence))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&evidence) != nil || decoder.Decode(new(any)) != io.EOF {
		return channeladmin.ErrValidation
	}
	source := evidence.PriceSource
	if pricing.Model != mutation.Mapping.Model || pricing.Type != billing.TypeText || pricing.Unit != billing.PerToken ||
		pricing.Status != billing.PricingActive || pricing.V1Status != billing.V1Enabled ||
		pricing.CostInputPrice == nil || pricing.CostOutputPrice == nil || pricing.CostCacheHitRatio == nil || *pricing.CostCacheHitRatio != billing.FullPrice ||
		mutation.ExpectedPricingRevision == 0 || evidence.PricingRevision != mutation.ExpectedPricingRevision ||
		source.Kind != "manual_account" || strings.TrimSpace(source.Reference) == "" || utf8.RuneCountInString(source.Reference) > 500 ||
		source.Currency != "CNY" || source.Unit != "per_million_tokens" || source.ChannelID != mutation.Mapping.ChannelID ||
		!evidence.CompatibilityConfirmed || evidence.UpstreamCallVerified == nil || *evidence.UpstreamCallVerified {
		return channeladmin.ErrValidation
	}
	if _, err := time.Parse(time.RFC3339Nano, source.ObservedAt); err != nil {
		return channeladmin.ErrValidation
	}
	ratio := mutation.Mapping.CostRatio
	if ratio <= 0 || ratio > 999999 {
		return channeladmin.ErrValidation
	}
	nonzero := false
	for _, pair := range []struct {
		base   billing.Price
		actual string
	}{
		{*pricing.CostInputPrice, source.Input}, {*pricing.CostOutputPrice, source.Output},
	} {
		if pair.base < 0 || pair.base > billing.MaxUnitPrice || !onboardingCostDecimal.MatchString(pair.actual) {
			return channeladmin.ErrValidation
		}
		actual, err := billing.ParsePrice(pair.actual, billing.MaxUnitPrice)
		if err != nil {
			return channeladmin.ErrValidation
		}
		// 两侧先限制到 DECIMAL(10,6)，乘积至多 10^16，int64 不溢出且不做金额舍入。
		if int64(pair.base)*int64(ratio) != int64(actual)*int64(billing.FullPrice) {
			return channeladmin.ErrValidation
		}
		nonzero = nonzero || pair.base != 0
	}
	if !nonzero && ratio != billing.FullPrice {
		return channeladmin.ErrValidation
	}
	return nil
}
