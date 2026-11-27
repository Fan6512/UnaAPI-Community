package billing

import (
	"context"
	"reflect"
)

type PriceSwitchMapping struct {
	ID      string `json:"id"`
	Version uint64 `json:"version"`
}

// 一条改价回执保存完整原始意图和阶段；Serving 产品意图不充当临时执行暂停。
type PriceSwitchContext struct {
	Version            int                  `json:"version"`
	Phase              string               `json:"phase"`
	OriginalRevision   uint64               `json:"original_revision"`
	ResultRevision     uint64               `json:"result_revision"`
	OriginalServing    bool                 `json:"original_serving"`
	Generation         uint64               `json:"generation"`
	Mutation           PricingMutation      `json:"mutation"`
	Mappings           []PriceSwitchMapping `json:"mappings"`
	AdvanceEventID     string               `json:"advance_event_id,omitempty"`
	RequiredMappingIDs []string             `json:"required_mapping_ids"`
}

func SalesPricingChanged(before, after ModelPricing) bool {
	return !reflect.DeepEqual(before.InputPrice, after.InputPrice) || !reflect.DeepEqual(before.OutputPrice, after.OutputPrice) || !reflect.DeepEqual(before.UnitPrice, after.UnitPrice) || before.CacheHitRatio != after.CacheHitRatio || !reflect.DeepEqual(before.SalesPolicy, after.SalesPolicy)
}

type PriceSwitchRepository interface {
	StartPriceSwitch(context.Context, PricingMutation) (VersionedModelPricing, error)
}

type PriceSwitchReplayRepository interface {
	ReplayPriceSwitch(context.Context, PricingMutation) (VersionedModelPricing, bool, error)
}
