package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
)

// 模型锁已由 Prepare 持有，操作 ID 在指纹和密封之前确定，HTTP 重试沿用原快照。
func prepareExecutionSnapshot(ctx context.Context, tx *sql.Tx, p channeladmin.MirrorProjection, command *newapi.ApplyChannelCommand, operationID string) ([]byte, error) {
	if p.Pricing == nil || p.Pricing.Pricing.V1Status != billing.V1Enabled || !(p.Pricing.Pricing.Type == billing.TypeText && p.Pricing.Pricing.Unit == billing.PerToken || p.Pricing.Pricing.Type == billing.TypeImage && p.Pricing.Pricing.Unit == billing.PerImage) {
		return nil, nil
	}
	var active sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT active_price_operation_id FROM model_pricing WHERE model=?`, p.Mapping.Model).Scan(&active); err != nil {
		return nil, err
	}
	generation := uint64(1)
	gateOperationID := p.Pricing.Pricing.ID
	var required []billing.PriceSwitchMapping
	accepting := command.Enabled
	if active.Valid {
		var raw []byte
		if err := tx.QueryRowContext(ctx, `SELECT operation_context FROM admin_command_receipts WHERE id=?`, active.String).Scan(&raw); err != nil {
			return nil, err
		}
		var state billing.PriceSwitchContext
		if json.Unmarshal(raw, &state) != nil {
			return nil, billing.ErrValidation
		}
		found := false
		for _, target := range state.Mappings {
			if target.ID == p.Mapping.ID && target.Version == p.Mapping.DesiredVersion {
				found = true
			}
		}
		if !found {
			return nil, billing.ErrVersionConflict
		}
		generation = state.Generation
		gateOperationID = active.String
		required = switchAcceptingTargets(state)
		accepting = state.Phase == "resuming" && state.OriginalServing && len(required) > 0
		command.Enabled = state.Phase == "resuming" && state.OriginalServing && command.Enabled
		if len(required) == 0 {
			required = state.Mappings
		}
	} else {
		// 账号 Mapping 的停用不等于关闭整个模型；产品 Serving 仍由模型拥有。
		accepting = p.Pricing.Pricing.Serving
		var latest sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT MAX(CAST(JSON_UNQUOTE(JSON_EXTRACT(o.execution_snapshot,'$.gate_generation')) AS UNSIGNED)) FROM channel_mirror_operations o JOIN channel_mappings m ON m.id=o.mapping_id WHERE m.model=?`, p.Mapping.Model).Scan(&latest); err != nil {
			return nil, err
		}
		if latest.Valid && latest.Int64 > 0 {
			generation = uint64(latest.Int64)
		}
		rows, err := tx.QueryContext(ctx, `SELECT m.id,m.desired_version,(m.status='active' AND c.status='active') FROM channel_mappings m JOIN upstream_channels c ON c.id=m.channel_id WHERE m.model=? AND NOT `+imageConfigurationOnlySQL+` ORDER BY m.id`, p.Mapping.Model)
		if err != nil {
			return nil, err
		}
		var all []billing.PriceSwitchMapping
		for rows.Next() {
			var target billing.PriceSwitchMapping
			var active bool
			if err := rows.Scan(&target.ID, &target.Version, &active); err != nil {
				rows.Close()
				return nil, err
			}
			all = append(all, target)
			if active {
				required = append(required, target)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		if len(required) == 0 {
			accepting = false
			required = all
		}
	}
	execution, err := billing.BuildExecutionPricing(p.Pricing.Pricing, generation)
	if err != nil {
		return nil, err
	}
	execution.PricingID = p.Pricing.Pricing.ID
	requiredJSON, _ := json.Marshal(required)
	if !active.Valid {
		var previous []byte
		err := tx.QueryRowContext(ctx, `SELECT o.execution_snapshot FROM channel_mirror_operations o JOIN channel_mappings m ON m.id=o.mapping_id WHERE m.model=? AND o.execution_snapshot IS NOT NULL ORDER BY CAST(JSON_UNQUOTE(JSON_EXTRACT(o.execution_snapshot,'$.gate_generation')) AS UNSIGNED) DESC,o.created_at DESC,o.id DESC LIMIT 1`, p.Mapping.Model).Scan(&previous)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		if err == nil {
			var last billing.MirrorExecutionSnapshot
			if json.Unmarshal(previous, &last) != nil || last.GateGeneration == 0 {
				return nil, billing.ErrValidation
			}
			if last.RequiredMappings != string(requiredJSON) || last.Pricing.ID != p.Pricing.Pricing.ID || last.Pricing.Revision != p.Pricing.Revision || last.Accepting != accepting {
				generation = last.GateGeneration + 1
			} else {
				generation = last.GateGeneration
				gateOperationID = last.GateOperationID
			}
		}
		execution.Version = generation
	}
	execution.GateOperationID = gateOperationID
	execution.RequiredMappings = string(requiredJSON)
	execution.PricingRevision = p.Pricing.Revision
	execution.OperationID = operationID
	execution.IdentityRequired = true
	execution.Accepting = accepting
	command.ExecutionPricing = &execution
	snapshot := billing.MirrorExecutionSnapshot{Version: 1, GateOperationID: gateOperationID, RequiredMappings: string(requiredJSON), Pricing: billing.ProjectAdminPricing(*p.Pricing), MappingID: p.Mapping.ID, MappingVersion: p.Mapping.DesiredVersion, UpstreamModel: p.Mapping.UpstreamModel, CostRatio: p.Mapping.CostRatio.String(), GateGeneration: generation, Accepting: accepting}
	enabled := command.Enabled
	snapshot.MappingEnabled = &enabled
	if p.Pricing.Pricing.Type == billing.TypeImage {
		contract, err := billing.ParseFixedImageContract(p.Mapping.VerificationEvidence)
		if err != nil {
			return nil, err
		}
		snapshot.FixedImage = &billing.FixedImageSnapshot{PricingID: p.Pricing.Pricing.ID, Revision: p.Pricing.Revision, Supplier: p.Pricing.Pricing.Provider, Model: p.Mapping.Model, UpstreamModel: p.Mapping.UpstreamModel, MappingID: p.Mapping.ID, MappingVersion: p.Mapping.DesiredVersion, UnitPrice: *p.Pricing.Pricing.UnitPrice, ProcurementPrice: *p.Pricing.Pricing.CostUnitPrice, CostRatio: p.Mapping.CostRatio, PublishedAt: time.Now().UTC(), Contract: contract}
		if p.Mapping.ImageAdapterAttestation() != nil {
			snapshot.FixedImage.Execution, err = p.Mapping.ImageExecution("")
			if err != nil {
				return nil, err
			}
			execution.ImageProfile = snapshot.FixedImage.Execution.Profile
		}
		if command.ChannelID != nil {
			snapshot.FixedImage.ChannelID = *command.ChannelID
		}
	}
	return json.Marshal(snapshot)
}

func switchAcceptingTargets(state billing.PriceSwitchContext) []billing.PriceSwitchMapping {
	if state.RequiredMappingIDs == nil {
		return state.Mappings
	}
	var targets []billing.PriceSwitchMapping
	for _, target := range state.Mappings {
		for _, id := range state.RequiredMappingIDs {
			if id == target.ID {
				targets = append(targets, target)
				break
			}
		}
	}
	return targets
}
