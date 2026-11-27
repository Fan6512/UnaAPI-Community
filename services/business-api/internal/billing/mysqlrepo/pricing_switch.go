package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

const priceSwitchEvent = "billing.pricing_switch.advance"

func (r *Repository) StartPriceSwitch(ctx context.Context, mutation billing.PricingMutation) (billing.VersionedModelPricing, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return billing.VersionedModelPricing{}, err
	}
	defer tx.Rollback()
	current, err := scanVersionedPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumnsWithRevision+" FROM model_pricing WHERE model=? FOR UPDATE", mutation.Pricing.Model))
	if err != nil {
		return current, err
	}
	var receipt, hash string
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT id,request_hash,operation_context FROM admin_command_receipts WHERE actor_user_id=? AND command_scope='billing.pricing.switch' AND idempotency_key=?`, mutation.Actor.UserID, mutation.IdempotencyKey).Scan(&receipt, &hash, &raw)
	if err == nil {
		if hash != mutation.RequestHash {
			return current, billing.ErrPricingIdempotencyConflict
		}
		var state billing.PriceSwitchContext
		if json.Unmarshal(raw, &state) != nil {
			return current, billing.ErrValidation
		}
		if state.Phase == "succeeded" {
			return current, tx.Commit()
		}
		current.ServingResult = &billing.ServingResult{State: state.Phase, Converging: true}
		current.PriceSwitchState, current.EffectiveRevision, current.PriceSwitchOperationID = state.Phase, state.OriginalRevision, receipt
		return current, &billing.ServingConvergenceError{Model: current.Pricing.Model, Pending: len(state.Mappings)}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return current, err
	}
	if current.Revision != mutation.ExpectedRevision {
		return current, &billing.PricingRevisionConflictError{CurrentRevision: current.Revision}
	}
	var active sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT active_price_operation_id FROM model_pricing WHERE model=?`, current.Pricing.Model).Scan(&active); err != nil {
		return current, err
	}
	if active.Valid {
		return current, billing.ErrPricingRevisionConflict
	}
	var submitted bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM channel_mappings WHERE model=? AND newapi_channel_id IS NOT NULL) OR EXISTS(SELECT 1 FROM channel_mirror_operations o JOIN channel_mappings m ON m.id=o.mapping_id WHERE m.model=?)`, current.Pricing.Model, current.Pricing.Model).Scan(&submitted); err != nil {
		return current, err
	}
	if !current.Pricing.Serving && !submitted {
		_ = tx.Rollback()
		return r.ApplyPricingMutation(ctx, mutation)
	}
	if err = billing.ValidateExecutionPricingTransition(current.Pricing, mutation.Pricing); err != nil {
		return current, err
	}
	if err = guardImagePriceTx(ctx, tx, current.Pricing, mutation.Pricing); err != nil {
		return current, err
	}
	receipt, err = billing.NewID()
	if err != nil {
		return current, err
	}
	var generation uint64
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(CAST(JSON_UNQUOTE(JSON_EXTRACT(o.execution_snapshot,'$.gate_generation')) AS UNSIGNED)),0) FROM channel_mirror_operations o JOIN channel_mappings m ON m.id=o.mapping_id WHERE m.model=?`, current.Pricing.Model).Scan(&generation); err != nil {
		return current, err
	}
	state := billing.PriceSwitchContext{Version: 1, Phase: "pausing", OriginalRevision: current.Revision, OriginalServing: current.Pricing.Serving, Generation: generation + 1, Mutation: mutation, RequiredMappingIDs: []string{}}
	if err = lockPriceSwitchChannels(ctx, tx, current.Pricing.Model); err != nil {
		return current, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT m.id,m.desired_version,(m.status='active' AND c.status='active') FROM channel_mappings m JOIN upstream_channels c ON c.id=m.channel_id WHERE m.model=? AND NOT `+imageConfigurationOnlySQL+` ORDER BY m.id FOR UPDATE`, current.Pricing.Model)
	if err != nil {
		return current, err
	}
	for rows.Next() {
		var target billing.PriceSwitchMapping
		var active bool
		if err = rows.Scan(&target.ID, &target.Version, &active); err != nil {
			rows.Close()
			return current, err
		}
		target.Version++
		state.Mappings = append(state.Mappings, target)
		if active {
			state.RequiredMappingIDs = append(state.RequiredMappingIDs, target.ID)
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return current, err
	}
	rows.Close()
	if len(state.Mappings) == 0 {
		return current, billing.ErrValidation
	}
	state.AdvanceEventID, err = billing.NewID()
	if err != nil {
		return current, err
	}
	raw, err = json.Marshal(state)
	if err != nil {
		return current, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO admin_command_receipts(id,actor_user_id,command_scope,idempotency_key,request_hash,resource_type,resource_id,outcome,operation_context,expires_at) VALUES(?,?,'billing.pricing.switch',?,?,'model_pricing',?,'processing',?,?)`, receipt, mutation.Actor.UserID, mutation.IdempotencyKey, mutation.RequestHash, current.Pricing.Model, raw, time.Now().UTC().Add(24*time.Hour))
	if err != nil {
		return current, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE model_pricing SET active_price_operation_id=? WHERE model=?`, receipt, current.Pricing.Model); err != nil {
		return current, err
	}
	for _, target := range state.Mappings {
		if _, err = tx.ExecContext(ctx, `UPDATE channel_mappings SET desired_version=? WHERE id=?`, target.Version, target.ID); err != nil {
			return current, err
		}
		if err = insertChannelMirrorEvent(ctx, tx, target.ID, target.Version, time.Now().UTC()); err != nil {
			return current, err
		}
	}
	if err = enqueuePriceSwitch(ctx, tx, receipt, current.Pricing.Model, state.AdvanceEventID); err != nil {
		return current, err
	}
	if err = tx.Commit(); err != nil {
		return current, err
	}
	current.ServingResult = &billing.ServingResult{State: "pausing", Converging: true}
	current.PriceSwitchState, current.EffectiveRevision, current.PriceSwitchOperationID = "pausing", state.OriginalRevision, receipt
	return current, &billing.ServingConvergenceError{Model: current.Pricing.Model, Pending: len(state.Mappings)}
}

func enqueuePriceSwitch(ctx context.Context, tx *sql.Tx, receipt, model, id string) error {
	raw, _ := json.Marshal(map[string]string{"receipt_id": receipt, "model": model})
	_, err := tx.ExecContext(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,created_at) VALUES(?,'model_pricing',?,?,?,'pending',0,UTC_TIMESTAMP(),UTC_TIMESTAMP())`, id, model, priceSwitchEvent, raw)
	return err
}

func (r *Repository) AdvancePriceSwitch(ctx context.Context, receipt, model string) error {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := scanVersionedPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumnsWithRevision+" FROM model_pricing WHERE model=? FOR UPDATE", model))
	if err != nil {
		return err
	}
	var active sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT active_price_operation_id FROM model_pricing WHERE model=?`, model).Scan(&active); err != nil {
		return err
	}
	var raw []byte
	if err = tx.QueryRowContext(ctx, `SELECT operation_context FROM admin_command_receipts WHERE id=? AND resource_id=? FOR UPDATE`, receipt, model).Scan(&raw); err != nil {
		return err
	}
	var state billing.PriceSwitchContext
	if json.Unmarshal(raw, &state) != nil || state.Version != 1 {
		return billing.ErrValidation
	}
	if state.Phase == "succeeded" {
		return tx.Commit()
	}
	if !active.Valid || active.String != receipt {
		return billing.ErrVersionConflict
	}
	wantRevision := state.OriginalRevision
	if state.Phase != "pausing" {
		wantRevision = state.ResultRevision
	}
	if current.Revision != wantRevision {
		return billing.ErrPricingRevisionConflict
	}
	required := switchAcceptingTargets(state)
	wantAccepting := state.Phase == "resuming" && state.OriginalServing && len(required) > 0
	for _, target := range state.Mappings {
		var snapshot []byte
		err = tx.QueryRowContext(ctx, `SELECT o.execution_snapshot FROM channel_mappings m JOIN channel_mirror_operations o ON o.id=m.confirmed_mirror_operation_id WHERE m.id=? AND m.model=? AND m.desired_version=? AND m.synced_version=? AND o.mapping_id=m.id AND o.mapping_version=m.desired_version AND o.status='applied' AND o.remote_channel_id=m.newapi_channel_id`, target.ID, model, target.Version, target.Version).Scan(&snapshot)
		if errors.Is(err, sql.ErrNoRows) {
			return &billing.ServingConvergenceError{Model: model, Pending: 1}
		}
		if err != nil {
			return err
		}
		var execution billing.MirrorExecutionSnapshot
		if json.Unmarshal(snapshot, &execution) != nil || execution.Version != 1 || execution.Pricing.Revision != wantRevision || execution.Pricing.ID != current.Pricing.ID || execution.GateGeneration != state.Generation || execution.Accepting != wantAccepting {
			return billing.ErrVersionConflict
		}
		wantEnabled := false
		for _, active := range required {
			if active.ID == target.ID {
				wantEnabled = wantAccepting
				break
			}
		}
		if execution.MappingEnabled == nil || *execution.MappingEnabled != wantEnabled {
			return billing.ErrVersionConflict
		}
	}
	switch state.Phase {
	case "pausing":
		if err = applySwitchPriceTx(ctx, tx, &current, state, receipt); err != nil {
			return err
		}
		state.ResultRevision = current.Revision
		state.Phase = "configuring"
	case "configuring":
		state.Phase = "resuming"
	case "resuming":
		state.Phase = "succeeded"
		current.EffectiveRevision = current.Revision
		encoded, _ := json.Marshal(state)
		response, _ := json.Marshal(current)
		if _, err = tx.ExecContext(ctx, `UPDATE admin_command_receipts SET operation_context=?,response_json=?,outcome='succeeded' WHERE id=?`, encoded, response, receipt); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE model_pricing SET active_price_operation_id=NULL WHERE model=? AND active_price_operation_id=?`, model, receipt); err != nil {
			return err
		}
		return tx.Commit()
	default:
		return billing.ErrValidation
	}
	state.Generation++
	for i := range state.Mappings {
		target := &state.Mappings[i]
		target.Version++
		if _, err = tx.ExecContext(ctx, `UPDATE channel_mappings SET desired_version=? WHERE id=? AND model=?`, target.Version, target.ID, model); err != nil {
			return err
		}
		if err = insertChannelMirrorEvent(ctx, tx, target.ID, target.Version, time.Now().UTC()); err != nil {
			return err
		}
	}
	state.AdvanceEventID, err = billing.NewID()
	if err != nil {
		return err
	}
	raw, _ = json.Marshal(state)
	if _, err = tx.ExecContext(ctx, `UPDATE admin_command_receipts SET operation_context=? WHERE id=?`, raw, receipt); err != nil {
		return err
	}
	if err = enqueuePriceSwitch(ctx, tx, receipt, model, state.AdvanceEventID); err != nil {
		return err
	}
	return tx.Commit()
}

func lockPriceSwitchChannels(ctx context.Context, tx *sql.Tx, model string) error {
	rows, err := tx.QueryContext(ctx, `SELECT c.id FROM upstream_channels c WHERE c.id IN (SELECT channel_id FROM channel_mappings WHERE model=?) ORDER BY c.id FOR UPDATE`, model)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
	}
	return rows.Err()
}

func applySwitchPriceTx(ctx context.Context, tx *sql.Tx, current *billing.VersionedModelPricing, state billing.PriceSwitchContext, receipt string) error {
	p := state.Mutation.Pricing
	p.ID, p.Model, p.V1Status, p.Serving, p.CreatedAt, p.UpdatedAt = current.Pricing.ID, current.Pricing.Model, current.Pricing.V1Status, current.Pricing.Serving, current.Pricing.CreatedAt, time.Now().UTC()
	if err := p.Validate(); err != nil {
		return err
	}
	if err := guardImagePriceTx(ctx, tx, current.Pricing, p); err != nil {
		return err
	}
	next := current.Revision + 1
	_, err := tx.ExecContext(ctx, `UPDATE model_pricing SET display_name=?,provider=?,type=?,pricing_unit=?,input_price=?,output_price=?,unit_price=?,cache_hit_ratio=?,cost_input_price=?,cost_output_price=?,cost_unit_price=?,cost_cache_hit_ratio=?,status=?,sales_policy=?,revision=?,updated_at=? WHERE model=? AND active_price_operation_id=? AND revision=?`, p.DisplayName, p.Provider, string(p.Type), string(p.Unit), nullablePriceString(p.InputPrice), nullablePriceString(p.OutputPrice), nullablePriceString(p.UnitPrice), p.CacheHitRatio.String(), nullablePriceString(p.CostInputPrice), nullablePriceString(p.CostOutputPrice), nullablePriceString(p.CostUnitPrice), nullableRatioString(p.CostCacheHitRatio), string(p.Status), salesPolicyJSON(p.SalesPolicy), next, p.UpdatedAt, p.Model, receipt, current.Revision)
	if err != nil {
		return err
	}
	before, _ := json.Marshal(billing.ProjectAdminPricing(*current))
	*current = billing.VersionedModelPricing{Pricing: p, Revision: next}
	after, _ := json.Marshal(billing.ProjectAdminPricing(*current))
	id, err := billing.NewID()
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO model_pricing_revisions(id,model,revision,snapshot,changed_by,reason,idempotency_key,created_at) VALUES(?,?,?,?,?,?,?,?)`, id, p.Model, next, after, state.Mutation.Actor.UserID, state.Mutation.Reason, state.Mutation.IdempotencyKey, p.UpdatedAt); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,idempotency_key,outcome,resource_version,before_json,after_json,created_at) VALUES(?,?,'model_pricing.update','model_pricing',?,?,?,'succeeded',?,?,?,?)`, state.Mutation.Actor.UserID, state.Mutation.Actor.Role, p.Model, state.Mutation.Reason, state.Mutation.IdempotencyKey, next, before, after, p.UpdatedAt)
	return err
}
