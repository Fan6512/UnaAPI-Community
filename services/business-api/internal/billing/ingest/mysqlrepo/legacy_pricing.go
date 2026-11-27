package mysqlrepo

import (
	"context"
	"encoding/json"
	"reflect"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
)

// 旧日志没有接受版本时，只有全部历史价格一致才能确定售价；完成时间不能补身份。
func (r *Repository) verifyLegacyPricingUnique(ctx context.Context, pricing billing.ModelPricing) error {
	if pricing.SalesPolicy != nil {
		return ingest.ErrPricingMissing
	}
	rows, err := r.db.QueryContext(ctx, `SELECT snapshot FROM model_pricing_revisions WHERE model=BINARY ? ORDER BY revision`, pricing.Model)
	if err != nil {
		return err
	}
	defer rows.Close()
	want := legacyPriceValues(billing.ProjectAdminPricing(billing.VersionedModelPricing{Pricing: pricing}))
	count := 0
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var historical billing.AdminPricingView
		if json.Unmarshal(raw, &historical) != nil || historical.SalesPolicy != nil || !reflect.DeepEqual(want, legacyPriceValues(historical)) {
			return ingest.ErrPricingMissing
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count == 0 {
		return ingest.ErrPricingMissing
	}
	return nil
}

func legacyPriceValues(p billing.AdminPricingView) []any {
	return []any{p.Type, p.Unit, p.InputPrice, p.OutputPrice, p.UnitPrice, p.CacheHitRatio, p.CostInputPrice, p.CostOutputPrice, p.CostUnitPrice, p.CostCacheHitRatio}
}

// 从未修改的 V1 Mapping 保留旧固定合同；后续版本必须有连续审计证明成本身份始终相同。
func (r *Repository) verifyLegacyMappingCost(ctx context.Context, mapping mappingSnapshot, upstream string) error {
	if mapping.Version == 1 {
		return nil
	}
	rows, err := r.db.QueryContext(ctx, `SELECT resource_version,before_json,after_json FROM audit_logs WHERE resource_id=? AND action='channel_mapping.update' AND outcome='succeeded' ORDER BY resource_version`, mapping.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	next := uint64(2)
	for rows.Next() {
		var version uint64
		var before, after []byte
		if err := rows.Scan(&version, &before, &after); err != nil {
			return err
		}
		if version != next {
			return ingest.ErrPricingMissing
		}
		for _, raw := range [][]byte{before, after} {
			var value struct {
				Model     string `json:"model"`
				ChannelID string `json:"channel_id"`
				Upstream  string `json:"upstream_model"`
				CostRatio string `json:"cost_ratio"`
			}
			if json.Unmarshal(raw, &value) != nil || value.Model != mapping.Model || value.ChannelID != mapping.OwnerChannelID || value.Upstream != upstream {
				return ingest.ErrPricingMissing
			}
			ratio, err := billing.ParseRatio(value.CostRatio)
			if err != nil || ratio != mapping.CostRatio {
				return ingest.ErrPricingMissing
			}
		}
		next++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if next != mapping.Version+1 {
		return ingest.ErrPricingMissing
	}
	return nil
}
