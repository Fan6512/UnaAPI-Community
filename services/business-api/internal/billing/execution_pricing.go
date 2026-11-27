package billing

import "math/big"

// ValidateExecutionPricingTransition keeps retained mirror requests meaningful across status changes and mapping renames.
func ValidateExecutionPricingTransition(before, after ModelPricing) error {
	if before.Type == TypeText && before.Unit == PerToken && (after.Type != TypeText || after.Unit != PerToken) {
		return ErrExecutionPricingIdentity
	}
	return nil
}

// ExecutionPricing 是固定 fork 的无量纲执行配置，不能作为人民币钱包扣费依据。
type ExecutionPricing struct {
	ImageProfile     string `json:"image_profile,omitempty"`
	GateOperationID  string `json:"gate_operation_id,omitempty"`
	RequiredMappings string `json:"required_mappings,omitempty"`
	PricingID        string `json:"pricing_id,omitempty"`
	PricingRevision  uint64 `json:"pricing_revision,omitempty"`
	OperationID      string `json:"operation_id,omitempty"`
	IdentityRequired bool   `json:"identity_required,omitempty"`
	Accepting        bool   `json:"accepting,omitempty"`
	Mode             string `json:"mode,omitempty"`
	ModelPrice       string `json:"model_price,omitempty"`
	Version          uint64 `json:"version"`
	ModelRatio       string `json:"model_ratio"`
	CompletionRatio  string `json:"completion_ratio"`
	CacheRatio       string `json:"cache_ratio"`
	GroupRatio       string `json:"group_ratio"`
	QuotaPerUnit     string `json:"quota_per_unit"`
}

type ExecutionGateProof struct {
	ImageProfile     string `json:"image_profile,omitempty"`
	OperationID      string `json:"operation_id"`
	GateOperationID  string `json:"gate_operation_id"`
	Generation       uint64 `json:"generation"`
	PricingID        string `json:"pricing_id"`
	PricingRevision  uint64 `json:"pricing_revision"`
	RequiredMappings string `json:"required_mappings"`
	Accepting        bool   `json:"accepting"`
}

func (p *ExecutionGateProof) Matches(e *ExecutionPricing) bool {
	return p != nil && e != nil && p.OperationID == e.OperationID && p.GateOperationID == e.GateOperationID && p.Generation == e.Version && p.PricingID == e.PricingID && p.PricingRevision == e.PricingRevision && p.RequiredMappings == e.RequiredMappings && p.Accepting == e.Accepting && p.ImageProfile == e.ImageProfile
}

// BuildExecutionPricing 沿用固定 fork 的 USD=500、USD2RMB=7.3；这里是执行单位归一化，不是实时汇率。
func BuildExecutionPricing(p ModelPricing, revision uint64) (ExecutionPricing, error) {
	if p.Type == TypeImage && p.Unit == PerImage && revision > 0 && p.Validate() == nil && p.UnitPrice != nil && p.CostUnitPrice != nil {
		// 固定非零原生 quota 单位，仅用于执行保护，绝非人民币售价或成本。
		return ExecutionPricing{Version: revision, Mode: "fixed_image", ModelPrice: "0.01", GroupRatio: "1", QuotaPerUnit: "500000"}, nil
	}
	if revision == 0 || p.Type != TypeText || p.Unit != PerToken || p.Validate() != nil ||
		p.InputPrice == nil || p.OutputPrice == nil || *p.InputPrice <= 0 || *p.OutputPrice < 0 ||
		p.CostInputPrice == nil || p.CostOutputPrice == nil || *p.CostInputPrice < 0 || *p.CostOutputPrice < 0 {
		return ExecutionPricing{}, ErrValidation
	}
	// 人民币/百万 token ÷ 7.3 ÷ 2；先做有理数运算，最后在固定 fork 的 float 边界序列化。
	model := new(big.Rat).SetFrac(big.NewInt(int64(*p.InputPrice)*5), big.NewInt(priceScale*73))
	completion := new(big.Rat).SetFrac(big.NewInt(int64(*p.OutputPrice)), big.NewInt(int64(*p.InputPrice)))
	if completion.Cmp(big.NewRat(1_000_000_000, 1)) > 0 {
		return ExecutionPricing{}, ErrValidation
	}
	return ExecutionPricing{Version: revision, ModelRatio: model.FloatString(18), CompletionRatio: completion.FloatString(18), CacheRatio: p.CacheHitRatio.String(), GroupRatio: "1", QuotaPerUnit: "500000"}, nil
}
