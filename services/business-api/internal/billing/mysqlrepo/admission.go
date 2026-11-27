package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

func (r *Repository) ImportCandidatePricing(ctx context.Context, candidates []billing.ModelPricing) error {
	if len(candidates) == 0 {
		return fmt.Errorf("%w: candidate 列表不能为空", billing.ErrValidation)
	}
	for _, candidate := range candidates {
		if candidate.V1Status != billing.V1Candidate {
			return billing.ErrStateTransition
		}
		if err := candidate.Validate(); err != nil {
			return err
		}
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin candidate import: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, candidate := range candidates {
		existing, findErr := scanPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumns+" FROM model_pricing WHERE model=? LIMIT 1 FOR UPDATE", candidate.Model))
		switch {
		case findErr == nil:
			if err := guardImagePriceTx(ctx, tx, existing, candidate); err != nil {
				return err
			}
			if err := billing.ValidateExecutionPricingTransition(existing, candidate); err != nil {
				return err
			}
			if existing.V1Status != billing.V1Candidate {
				return fmt.Errorf("%w: 不覆盖模型 %s 的 %s 状态", billing.ErrStateTransition, candidate.Model, existing.V1Status)
			}
			_, err = tx.ExecContext(ctx, "UPDATE model_pricing SET display_name=?,provider=?,type=?,pricing_unit=?,input_price=?,output_price=?,unit_price=?,cache_hit_ratio=?,cost_input_price=?,cost_output_price=?,cost_unit_price=?,cost_cache_hit_ratio=?,status='active' WHERE id=?",
				candidate.DisplayName, candidate.Provider, string(candidate.Type), string(candidate.Unit), nullablePriceString(candidate.InputPrice), nullablePriceString(candidate.OutputPrice), nullablePriceString(candidate.UnitPrice), candidate.CacheHitRatio.String(), nullablePriceString(candidate.CostInputPrice), nullablePriceString(candidate.CostOutputPrice), nullablePriceString(candidate.CostUnitPrice), nullableRatioString(candidate.CostCacheHitRatio), existing.ID)
		case errors.Is(findErr, billing.ErrNotFound):
			id, idErr := billing.NewID()
			if idErr != nil {
				return idErr
			}
			_, err = tx.ExecContext(ctx, "INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,unit_price,cache_hit_ratio,cost_input_price,cost_output_price,cost_unit_price,cost_cache_hit_ratio,v1_status,status) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,'candidate','active')",
				id, candidate.Model, candidate.DisplayName, candidate.Provider, string(candidate.Type), string(candidate.Unit), nullablePriceString(candidate.InputPrice), nullablePriceString(candidate.OutputPrice), nullablePriceString(candidate.UnitPrice), candidate.CacheHitRatio.String(), nullablePriceString(candidate.CostInputPrice), nullablePriceString(candidate.CostOutputPrice), nullablePriceString(candidate.CostUnitPrice), nullableRatioString(candidate.CostCacheHitRatio))
		default:
			return findErr
		}
		if err != nil {
			return fmt.Errorf("write candidate %s: %w", candidate.Model, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit candidate import: %w", err)
	}
	return nil
}

func validateEnableCandidate(command billing.AdmissionEnableCommand) error {
	if command.Pricing.Type == billing.TypeImage && !command.Mapping.ImageProtocolRunnable() {
		return billing.ErrPublicationUnavailable
	}
	if command.Pricing.V1Status != billing.V1Enabled || command.Mapping.Status != billing.MappingActive || command.OperatorID == "" ||
		command.Pricing.Model != command.Capabilities.Model || command.Pricing.Model != command.Mapping.Model {
		return billing.ErrValidation
	}
	if err := command.Pricing.Validate(); err != nil {
		return err
	}
	if err := command.Capabilities.Validate(); err != nil {
		return err
	}
	if err := command.Mapping.Validate(); err != nil {
		return err
	}
	switch command.Pricing.Unit {
	case billing.PerToken:
		if command.Pricing.InputPrice == nil || command.Pricing.OutputPrice == nil ||
			command.Pricing.CostInputPrice == nil || command.Pricing.CostOutputPrice == nil {
			return fmt.Errorf("%w: enabled token pricing and cost snapshots are required", billing.ErrValidation)
		}
	default:
		if command.Pricing.UnitPrice == nil || command.Pricing.CostUnitPrice == nil {
			return fmt.Errorf("%w: enabled unit pricing and cost snapshots are required", billing.ErrValidation)
		}
	}
	return nil
}

func (r *Repository) EnableCandidate(ctx context.Context, command billing.AdmissionEnableCommand) error {
	if command.Mapping.HasImageAdapterAttestation() {
		return billing.ErrPublicationUnavailable
	}
	if err := validateEnableCandidate(command); err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin model enable: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := enableCandidateTx(ctx, tx, command, ""); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit model enable: %w", err)
	}
	return nil
}

func enableCandidateTx(ctx context.Context, tx *sql.Tx, command billing.AdmissionEnableCommand, plannedMappingID string) error {
	existing, err := scanPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumns+" FROM model_pricing WHERE model=? LIMIT 1 FOR UPDATE", command.Pricing.Model))
	if err != nil {
		return fmt.Errorf("read candidate for enable: %w", err)
	}
	if existing.V1Status != billing.V1Candidate || !billing.CanTransitionV1(existing.V1Status, billing.V1Enabled) {
		return billing.ErrStateTransition
	}
	if err := billing.ValidateExecutionPricingTransition(existing, command.Pricing); err != nil {
		return err
	}
	if err := guardImagePriceTx(ctx, tx, existing, command.Pricing); err != nil {
		return err
	}
	var oldChannel sql.NullString
	var oldMappingID string
	lookupErr := tx.QueryRowContext(ctx, `SELECT id,channel_id FROM channel_mappings WHERE model=? AND channel_name=? LIMIT 1`, command.Mapping.Model, command.Mapping.ChannelName).Scan(&oldMappingID, &oldChannel)
	if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
		return lookupErr
	}
	if err = lockMappingParentsTx(ctx, tx, command.Pricing.Model, oldChannel.String, command.Mapping.ChannelID); err != nil {
		return err
	}
	if command.Mapping.DeclaresImageCapabilities() {
		err = validateImageMappingWriteTx(ctx, tx, command.Pricing, command.Mapping, false)
	} else {
		err = validateImageMappingTx(ctx, tx, command.Pricing, command.Mapping)
	}
	if err != nil {
		return err
	}
	if command.RequireConsistentRouting {
		if err = requireConsistentChannelRoutingTx(ctx, tx, command.Mapping.ChannelID, oldMappingID, command.Mapping.Priority, command.Mapping.Weight); err != nil {
			return err
		}
	}

	capabilityID := command.Capabilities.ID
	if capabilityID == "" {
		capabilityID, err = billing.NewID()
		if err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO model_capabilities(id,model,supports_vision,supports_function_calling,supports_json_mode,supports_thinking,supports_streaming,max_context,api_format) VALUES(?,?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE supports_vision=VALUES(supports_vision),supports_function_calling=VALUES(supports_function_calling),supports_json_mode=VALUES(supports_json_mode),supports_thinking=VALUES(supports_thinking),supports_streaming=VALUES(supports_streaming),max_context=VALUES(max_context),api_format=VALUES(api_format)`,
		capabilityID, command.Capabilities.Model, command.Capabilities.SupportsVision, command.Capabilities.SupportsFunctionCalling, command.Capabilities.SupportsJSONMode, command.Capabilities.SupportsThinking, command.Capabilities.SupportsStreaming, command.Capabilities.MaxContext, command.Capabilities.APIFormat)
	if err != nil {
		return fmt.Errorf("write enabled capabilities: %w", err)
	}

	mapping, mappingErr := scanMapping(tx.QueryRowContext(ctx, "SELECT "+mappingColumns+" FROM channel_mappings WHERE model=? AND channel_name=? LIMIT 1 FOR UPDATE", command.Mapping.Model, command.Mapping.ChannelName))
	if mappingErr == nil && (lookupErr != nil || mapping.ID != oldMappingID || mapping.ChannelID != oldChannel.String) || errors.Is(mappingErr, billing.ErrNotFound) && lookupErr == nil {
		return billing.ErrVersionConflict
	}
	if plannedMappingID != "" {
		if mappingErr != nil || mapping.ID != plannedMappingID || mapping.DesiredVersion != command.Mapping.DesiredVersion || !mapping.HasPlannedImageContract() {
			return billing.ErrVersionConflict
		}
	} else if mappingErr == nil && mapping.HasPlannedImageContract() {
		return billing.ErrImagePricingFrozen
	}
	// 父渠道与现有 Mapping 已锁定；不能从模型发布入口绕过历史只读保护。
	for _, channelID := range []string{oldChannel.String, command.Mapping.ChannelID} {
		if channelID != "" {
			if err = requireWritableChannelTx(ctx, tx, channelID); err != nil {
				return err
			}
		}
	}
	now := time.Now().UTC()
	var desiredVersion uint64
	switch {
	case mappingErr == nil:
		if plannedMappingID == "" {
			if err := guardImageMappingTx(ctx, tx, mapping, command.Mapping); err != nil {
				return err
			}
		}
		if err = guardMirrorMappingMove(ctx, tx, mapping.ID, mapping.ChannelID, command.Mapping.ChannelID); err != nil {
			return err
		}
		desiredVersion = mapping.DesiredVersion + 1
		mappingResult, updateErr := tx.ExecContext(ctx, "UPDATE channel_mappings SET channel_id=?,newapi_channel_id=?,upstream_model=?,priority=?,weight=?,cost_ratio=?,status='active',verification_evidence=?,desired_version=? WHERE id=? AND desired_version=?",
			nullAdminString(command.Mapping.ChannelID), nullableChannelID(command.Mapping.NewAPIChannelID), command.Mapping.UpstreamModel, command.Mapping.Priority, command.Mapping.Weight, command.Mapping.CostRatio.String(), nullableEvidence(command.Mapping.VerificationEvidence), desiredVersion, mapping.ID, mapping.DesiredVersion)
		err = updateErr
		if err == nil {
			affected, rowsErr := mappingResult.RowsAffected()
			if rowsErr != nil {
				return fmt.Errorf("read enabled channel mapping update count: %w", rowsErr)
			}
			if affected != 1 {
				return billing.ErrVersionConflict
			}
		}
		command.Mapping.ID = mapping.ID
	case errors.Is(mappingErr, billing.ErrNotFound):
		command.Mapping.ID, err = billing.NewID()
		if err != nil {
			return err
		}
		desiredVersion = 1
		_, err = tx.ExecContext(ctx, "INSERT INTO channel_mappings(id,channel_id,model,channel_name,newapi_channel_id,upstream_model,priority,weight,cost_ratio,status,desired_version,verification_evidence) VALUES(?,?,?,?,?,?,?,?,?,'active',1,?)",
			command.Mapping.ID, nullAdminString(command.Mapping.ChannelID), command.Mapping.Model, command.Mapping.ChannelName, nullableChannelID(command.Mapping.NewAPIChannelID), command.Mapping.UpstreamModel, command.Mapping.Priority, command.Mapping.Weight, command.Mapping.CostRatio.String(), nullableEvidence(command.Mapping.VerificationEvidence))
	default:
		return mappingErr
	}
	if err != nil {
		return fmt.Errorf("write enabled channel mapping: %w", err)
	}
	if err := insertChannelMirrorEvent(ctx, tx, command.Mapping.ID, desiredVersion, now); err != nil {
		return err
	}

	pricingResult, err := tx.ExecContext(ctx, "UPDATE model_pricing SET display_name=?,provider=?,type=?,pricing_unit=?,input_price=?,output_price=?,unit_price=?,cache_hit_ratio=?,cost_input_price=?,cost_output_price=?,cost_unit_price=?,cost_cache_hit_ratio=?,v1_status='enabled',status='active' WHERE id=? AND v1_status='candidate'",
		command.Pricing.DisplayName, command.Pricing.Provider, string(command.Pricing.Type), string(command.Pricing.Unit), nullablePriceString(command.Pricing.InputPrice), nullablePriceString(command.Pricing.OutputPrice), nullablePriceString(command.Pricing.UnitPrice), command.Pricing.CacheHitRatio.String(), nullablePriceString(command.Pricing.CostInputPrice), nullablePriceString(command.Pricing.CostOutputPrice), nullablePriceString(command.Pricing.CostUnitPrice), nullableRatioString(command.Pricing.CostCacheHitRatio), existing.ID)
	if err != nil {
		return fmt.Errorf("promote candidate pricing: %w", err)
	}
	affected, err := pricingResult.RowsAffected()
	if err != nil {
		return fmt.Errorf("read candidate promotion count: %w", err)
	}
	if affected != 1 {
		return billing.ErrStateTransition
	}
	if plannedMappingID != "" {
		if _, err := tx.ExecContext(ctx, "UPDATE model_pricing SET revision=revision+1,updated_at=UTC_TIMESTAMP(6) WHERE id=?", existing.ID); err != nil {
			return err
		}
	}
	beforeJSON, _ := json.Marshal(map[string]any{"model": existing.Model, "v1_status": existing.V1Status})
	afterJSON, _ := json.Marshal(map[string]any{"model": command.Pricing.Model, "v1_status": billing.V1Enabled, "desired_version": desiredVersion})
	if command.Pricing.Type == billing.TypeImage {
		var revision uint64
		var publishedAt time.Time
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM model_pricing WHERE id=?`, existing.ID).Scan(&revision); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(6)`).Scan(&publishedAt); err != nil {
			return err
		}
		contract, _ := billing.ParseFixedImageContract(command.Mapping.VerificationEvidence)
		fixed := billing.FixedImageSnapshot{PricingID: existing.ID, Revision: revision, Supplier: command.Pricing.Provider, Model: command.Pricing.Model, MappingID: command.Mapping.ID, MappingVersion: desiredVersion, CostRatio: command.Mapping.CostRatio, UpstreamModel: command.Mapping.UpstreamModel, UnitPrice: *command.Pricing.UnitPrice, ProcurementPrice: *command.Pricing.CostUnitPrice, PublishedAt: publishedAt, Contract: contract}
		if plannedMappingID != "" {
			fixed.Execution, err = command.Mapping.ImageExecution("")
			if err != nil {
				return err
			}
		}
		afterJSON, _ = json.Marshal(map[string]any{"model": command.Pricing.Model, "v1_status": billing.V1Enabled, "fixed_image": fixed})
		// 图片合同确认不代替明确的 SetServing(true) 放行。
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor_user_id,action,resource_type,resource_id,before_json,after_json,created_at) VALUES(?,'model_catalog.enable','model',?,?,?,?)`, command.OperatorID, command.Pricing.Model, beforeJSON, afterJSON, now)
	if err != nil {
		return fmt.Errorf("write model enable audit: %w", err)
	}
	return nil
}
