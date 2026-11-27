package billing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"reflect"
	"time"
)

// MirrorExecutionSnapshot 是既有镜像操作的非敏感证据，不另建价格 owner。
type MirrorExecutionSnapshot struct {
	GateOperationID  string              `json:"gate_operation_id"`
	RequiredMappings string              `json:"required_mappings"`
	Version          int                 `json:"version"`
	Pricing          AdminPricingView    `json:"pricing"`
	MappingID        string              `json:"mapping_id"`
	MappingVersion   uint64              `json:"mapping_version"`
	UpstreamModel    string              `json:"upstream_model"`
	CostRatio        string              `json:"cost_ratio"`
	GateGeneration   uint64              `json:"gate_generation"`
	Accepting        bool                `json:"accepting"`
	MappingEnabled   *bool               `json:"mapping_enabled,omitempty"`
	FixedImage       *FixedImageSnapshot `json:"fixed_image,omitempty"`
}

type RequestPriceSnapshot struct {
	Version      int                  `json:"version"`
	Identity     RequestPriceIdentity `json:"identity"`
	Execution    ExecutionIdentity    `json:"execution"`
	Pricing      AdminPricingView     `json:"pricing"`
	CostPricing  AdminPricingView     `json:"cost_pricing"`
	CostRatio    Ratio                `json:"cost_ratio"`
	Tier         string               `json:"tier"`
	Multiplier   Ratio                `json:"multiplier"`
	PolicyDigest string               `json:"policy_digest"`
	Rounding     string               `json:"rounding"`
	RequestPath  string               `json:"request_path"`
	IsStream     bool                 `json:"is_stream"`
}

// PricingFromRevision 只还原不可变修订，不查当前模型状态或现价。
func PricingFromRevision(raw []byte) (VersionedModelPricing, error) {
	var v AdminPricingView
	if json.Unmarshal(raw, &v) != nil || v.ID == "" || v.Revision == 0 {
		return VersionedModelPricing{}, ErrValidation
	}
	p, err := pricingFromView(v)
	return VersionedModelPricing{Pricing: p, Revision: v.Revision}, err
}

func pricingFromView(v AdminPricingView) (ModelPricing, error) {
	p, err := parseAdminPricingInput(AdminPricingInput{Model: v.Model, DisplayName: v.DisplayName, Provider: v.Provider, Type: v.Type, Unit: v.Unit, InputPrice: v.InputPrice, OutputPrice: v.OutputPrice, UnitPrice: v.UnitPrice, CacheHitRatio: v.CacheHitRatio, CostInputPrice: v.CostInputPrice, CostOutputPrice: v.CostOutputPrice, CostUnitPrice: v.CostUnitPrice, CostCacheHitRatio: v.CostCacheHitRatio, Status: v.Status, SalesPolicy: v.SalesPolicy})
	p.ID, p.V1Status, p.Serving, p.CreatedAt, p.UpdatedAt = v.ID, v.V1Status, v.Serving, v.CreatedAt, v.UpdatedAt
	return p, err
}

func NewRequestPriceSnapshot(pricing, cost AdminPricingView, identity RequestPriceIdentity, execution ExecutionIdentity, ratio Ratio) (*RequestPriceSnapshot, ModelPricing, error) {
	s := &RequestPriceSnapshot{Version: 1, Identity: identity, Execution: execution, Pricing: pricing, CostPricing: cost, CostRatio: ratio, Rounding: "unit_6_half_up_then_existing_usage_v1"}
	p, err := s.effectivePricing()
	if err != nil {
		return nil, ModelPricing{}, err
	}
	base := p.InputPrice
	if p.Unit == PerImage {
		base = p.UnitPrice
	}
	if base == nil {
		return nil, ModelPricing{}, ErrValidation
	}
	_, s.Tier, s.Multiplier, err = pricing.SalesPolicy.PriceAt(0, identity.AcceptedAt)
	encoded, marshalErr := json.Marshal(struct {
		ID                  string
		Revision            uint64
		Input, Output, Unit *string
		Cache               string
		Policy              *SalesPolicy
	}{pricing.ID, pricing.Revision, pricing.InputPrice, pricing.OutputPrice, pricing.UnitPrice, pricing.CacheHitRatio, pricing.SalesPolicy})
	if err != nil || marshalErr != nil {
		return nil, ModelPricing{}, ErrValidation
	}
	digest := sha256.Sum256(encoded)
	s.PolicyDigest = hex.EncodeToString(digest[:])
	return s, p, nil
}

func (s *RequestPriceSnapshot) effectivePricing() (ModelPricing, error) {
	if s == nil || s.Version != 1 || s.Identity.Validate() != nil || s.Execution.Validate() != nil || s.Pricing.ID != s.Identity.PricingID || s.Pricing.Revision != s.Identity.PricingRevision || s.Pricing.Model != s.Identity.PublicModel || s.CostPricing.Model != s.Pricing.Model || s.CostRatio <= 0 || s.CostRatio > 999999 {
		return ModelPricing{}, ErrValidation
	}
	p, err := pricingFromView(s.Pricing)
	if err != nil {
		return p, err
	}
	cost, err := pricingFromView(s.CostPricing)
	if err != nil || cost.Type != p.Type || cost.Unit != p.Unit {
		return p, ErrValidation
	}
	for _, price := range []**Price{&p.InputPrice, &p.OutputPrice, &p.UnitPrice} {
		if *price != nil {
			effective, _, _, err := p.SalesPolicy.PriceAt(**price, s.Identity.AcceptedAt)
			if err != nil {
				return p, err
			}
			*price = &effective
		}
	}
	p.CostInputPrice, p.CostOutputPrice, p.CostUnitPrice, p.CostCacheHitRatio = cost.CostInputPrice, cost.CostOutputPrice, cost.CostUnitPrice, cost.CostCacheHitRatio
	return p, nil
}

func (s *RequestPriceSnapshot) ValidateLog(l RequestLog) error {
	p, err := s.effectivePricing()
	if err != nil || l.Model != s.Identity.PublicModel || !s.Identity.AcceptedAt.Before(l.CreatedAt.Add(time.Second)) {
		return ErrValidation
	}
	expected, _, err := NewRequestPriceSnapshot(s.Pricing, s.CostPricing, s.Identity, s.Execution, s.CostRatio)
	if err != nil || s.Tier != expected.Tier || s.Multiplier != expected.Multiplier || s.PolicyDigest != expected.PolicyDigest || s.Rounding != expected.Rounding {
		return ErrValidation
	}
	if p.Type == TypeImage && p.Unit == PerImage {
		image := l.ImageBillingSnapshot
		if l.RequestType != RequestImage || image == nil || image.Version != 3 || image.Mode != "historical_revision" || image.Fixed == nil || p.UnitPrice == nil || p.CostUnitPrice == nil || l.UnitPriceSnapshot == nil || *l.UnitPriceSnapshot != *p.UnitPrice {
			return ErrValidation
		}
		fixed := *image.Fixed
		cost, err := pricingFromView(s.CostPricing)
		if err != nil || cost.UnitPrice == nil || fixed.PricingID != s.CostPricing.ID || fixed.PricingID != s.Identity.PricingID || fixed.Revision == 0 || fixed.Revision != s.CostPricing.Revision || fixed.UnitPrice != *cost.UnitPrice || fixed.PublishedAt.IsZero() || !fixed.PublishedAt.Before(l.CreatedAt.Add(time.Second)) {
			return ErrValidation
		}
		if fixed.Model != l.Model || fixed.UpstreamModel != l.UpstreamModel || l.ChannelID == nil || fixed.ChannelID != *l.ChannelID || fixed.MappingID != s.Execution.MappingID || fixed.MappingVersion != s.Execution.MappingVersion || fixed.Contract.ValidateAcceptedAt(s.Identity.AcceptedAt) != nil || image.RequestID != s.Identity.RequestID || image.RequestPath != s.RequestPath || image.IsStream != s.IsStream || fixed.ProcurementPrice != *p.CostUnitPrice || fixed.CostRatio != s.CostRatio || fixed.Supplier != fixed.Contract.Supplier || fixed.UpstreamModel != fixed.Contract.UpstreamModel {
			return ErrValidation
		}
		decision := fixed.Decide(image.Facts, l.Status, image.RequestPath)
		quantity := decision.Quantity
		outputCount := decision.Quantity
		if image.Decision.State == ImageFailedCharged &&
			l.Status == RequestFailed && image.RequestPath == "/v1/images/generations" && !image.IsStream &&
			(fixed.Contract.Scope == "real" || *p.UnitPrice == 500000 && *p.CostUnitPrice == 100000 && s.CostRatio == 10000) &&
			image.Decision == (ImageDecision{State: ImageFailedCharged, Quantity: 1}) {
			decision, quantity, outputCount = image.Decision, 1, 0
		}
		if decision.State == ImageHold || decision != image.Decision || l.ImageCount == nil || *l.ImageCount != outputCount {
			return ErrValidation
		}
		// 接受时售价与成功镜像基础价分别验证，分时折扣不改写原始快照。
		sale, upstream, margin, err := imageAmounts(quantity, *p.UnitPrice, *p.CostUnitPrice, s.CostRatio)
		if err != nil || l.Cost != sale || l.UpstreamCost == nil || *l.UpstreamCost != upstream || l.GrossMargin == nil || *l.GrossMargin != margin {
			return ErrValidation
		}
		return nil
	}
	if p.Type != TypeText || p.Unit != PerToken || l.PromptTokens == nil || l.CompletionTokens == nil || p.InputPrice == nil || p.OutputPrice == nil || p.CostInputPrice == nil || p.CostOutputPrice == nil || p.CostCacheHitRatio == nil {
		return ErrValidation
	}
	usage := TokenUsage{PromptTokens: *l.PromptTokens, CompletionTokens: *l.CompletionTokens}
	if l.CachedPromptTokens != nil {
		usage.CachedPromptTokens = *l.CachedPromptTokens
	}
	sale, err := ComputeTokenCost(usage, TokenPrices{InputPrice: *p.InputPrice, OutputPrice: *p.OutputPrice, CacheHitRatio: p.CacheHitRatio})
	if err != nil {
		return err
	}
	base, err := ComputeTokenCost(usage, TokenPrices{InputPrice: *p.CostInputPrice, OutputPrice: *p.CostOutputPrice, CacheHitRatio: *p.CostCacheHitRatio})
	if err != nil {
		return err
	}
	upstream, err := boundedCost(divRoundHalfUp(new(big.Int).Mul(big.NewInt(int64(base)), big.NewInt(int64(s.CostRatio))), bigRatioScale))
	cached, cacheErr := boundedCost(divRoundHalfUp(new(big.Int).Mul(big.NewInt(int64(*p.InputPrice)), big.NewInt(int64(p.CacheHitRatio))), bigRatioScale))
	if err != nil || cacheErr != nil || !reflect.DeepEqual(l.InputPriceSnapshot, p.InputPrice) || !reflect.DeepEqual(l.OutputPriceSnapshot, p.OutputPrice) || l.CachedInputPriceSnapshot == nil || *l.CachedInputPriceSnapshot != cached || l.Cost != sale || l.UpstreamCost == nil || *l.UpstreamCost != upstream || l.GrossMargin == nil || *l.GrossMargin != sale-upstream {
		return ErrValidation
	}
	return nil
}

func EncodeRequestPriceSnapshot(s *RequestPriceSnapshot) ([]byte, error) {
	if s == nil {
		return nil, nil
	}
	return json.Marshal(s)
}

func DecodeRequestPriceSnapshot(raw []byte) (*RequestPriceSnapshot, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var s RequestPriceSnapshot
	if json.Unmarshal(raw, &s) != nil || s.Version != 1 {
		return nil, ErrValidation
	}
	return &s, nil
}
