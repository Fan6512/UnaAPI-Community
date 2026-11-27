package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

func (r *Repository) pricingSwitchView(ctx context.Context, value billing.VersionedModelPricing) (billing.VersionedModelPricing, error) {
	var active sql.NullString
	if err := r.db.QueryRowContext(ctx, `SELECT active_price_operation_id FROM model_pricing WHERE model=?`, value.Pricing.Model).Scan(&active); err != nil {
		return value, err
	}
	if active.Valid {
		var raw []byte
		if err := r.db.QueryRowContext(ctx, `SELECT operation_context FROM admin_command_receipts WHERE id=?`, active.String).Scan(&raw); err != nil {
			return value, err
		}
		var state billing.PriceSwitchContext
		if json.Unmarshal(raw, &state) != nil || state.Version != 1 || state.Mutation.Pricing.Model != value.Pricing.Model {
			return value, billing.ErrValidation
		}
		value.PriceSwitchState = state.Phase
		value.EffectiveRevision = state.OriginalRevision
		value.PriceSwitchOperationID = active.String
		return value, nil
	}
	var minimum, maximum sql.NullInt64
	var total, proven int
	err := r.db.QueryRowContext(ctx, `SELECT MIN(CAST(JSON_UNQUOTE(JSON_EXTRACT(o.execution_snapshot,'$.pricing.revision')) AS UNSIGNED)),MAX(CAST(JSON_UNQUOTE(JSON_EXTRACT(o.execution_snapshot,'$.pricing.revision')) AS UNSIGNED)),COUNT(m.id),COUNT(o.id) FROM channel_mappings m LEFT JOIN channel_mirror_operations o ON o.id=m.confirmed_mirror_operation_id AND o.status='applied' AND o.mapping_version=m.desired_version AND m.synced_version=m.desired_version AND o.remote_channel_id=m.newapi_channel_id AND o.execution_snapshot IS NOT NULL WHERE m.model=? AND m.status='active'`, value.Pricing.Model).Scan(&minimum, &maximum, &total, &proven)
	if err != nil {
		return value, err
	}
	if total > 0 && total == proven && minimum.Valid && maximum.Valid && minimum.Int64 == maximum.Int64 && minimum.Int64 > 0 {
		value.EffectiveRevision = uint64(minimum.Int64)
	}
	return value, nil
}

func (r *Repository) ReplayPriceSwitch(ctx context.Context, mutation billing.PricingMutation) (billing.VersionedModelPricing, bool, error) {
	var id, hash, outcome string
	var response, raw []byte
	err := r.db.QueryRowContext(ctx, `SELECT id,request_hash,outcome,response_json,operation_context FROM admin_command_receipts WHERE actor_user_id=? AND command_scope='billing.pricing.switch' AND idempotency_key=?`, mutation.Actor.UserID, mutation.IdempotencyKey).Scan(&id, &hash, &outcome, &response, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.VersionedModelPricing{}, false, nil
	}
	if err != nil {
		return billing.VersionedModelPricing{}, true, err
	}
	if hash != mutation.RequestHash {
		return billing.VersionedModelPricing{}, true, billing.ErrPricingIdempotencyConflict
	}
	var state billing.PriceSwitchContext
	if json.Unmarshal(raw, &state) != nil || state.Mutation.Pricing.Model != mutation.Pricing.Model {
		return billing.VersionedModelPricing{}, true, billing.ErrPricingIdempotencyConflict
	}
	if outcome == "succeeded" {
		var result billing.VersionedModelPricing
		if json.Unmarshal(response, &result) != nil {
			return result, true, billing.ErrValidation
		}
		return result, true, nil
	}
	current, err := r.retryPriceSwitch(ctx, id, mutation)
	return current, true, err
}

func (r *Repository) retryPriceSwitch(ctx context.Context, receipt string, mutation billing.PricingMutation) (billing.VersionedModelPricing, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return billing.VersionedModelPricing{}, err
	}
	defer tx.Rollback()
	current, err := scanVersionedPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumnsWithRevision+" FROM model_pricing WHERE model=? FOR UPDATE", mutation.Pricing.Model))
	if err != nil {
		return current, err
	}
	var hash, outcome string
	var raw, response []byte
	if err = tx.QueryRowContext(ctx, `SELECT request_hash,outcome,operation_context,response_json FROM admin_command_receipts WHERE id=? FOR UPDATE`, receipt).Scan(&hash, &outcome, &raw, &response); err != nil {
		return current, err
	}
	if hash != mutation.RequestHash {
		return current, billing.ErrPricingIdempotencyConflict
	}
	if outcome == "succeeded" {
		if json.Unmarshal(response, &current) != nil {
			return current, billing.ErrValidation
		}
		return current, tx.Commit()
	}
	var state billing.PriceSwitchContext
	if json.Unmarshal(raw, &state) != nil || state.Version != 1 || state.Mutation.Pricing.Model != mutation.Pricing.Model {
		return current, billing.ErrValidation
	}
	var owner sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT active_price_operation_id FROM model_pricing WHERE model=?`, mutation.Pricing.Model).Scan(&owner); err != nil {
		return current, err
	}
	if !owner.Valid || owner.String != receipt {
		return current, billing.ErrVersionConflict
	}
	channels, err := tx.QueryContext(ctx, `SELECT c.id FROM upstream_channels c WHERE c.id IN (SELECT channel_id FROM channel_mappings WHERE model=?) ORDER BY c.id FOR UPDATE`, mutation.Pricing.Model)
	if err != nil {
		return current, err
	}
	for channels.Next() {
		var id string
		if err = channels.Scan(&id); err != nil {
			channels.Close()
			return current, err
		}
	}
	err = channels.Err()
	channels.Close()
	if err != nil {
		return current, err
	}
	for _, target := range state.Mappings {
		var version uint64
		if err = tx.QueryRowContext(ctx, `SELECT desired_version FROM channel_mappings WHERE id=? AND model=? FOR UPDATE`, target.ID, mutation.Pricing.Model).Scan(&version); err != nil {
			return current, err
		}
		if version != target.Version {
			return current, billing.ErrVersionConflict
		}
		if _, err = tx.ExecContext(ctx, `UPDATE outbox_events SET status='pending',attempts=0,available_at=UTC_TIMESTAMP(),locked_at=NULL,locked_by=NULL,processed_at=NULL,last_error=NULL WHERE aggregate_type='channel_mapping' AND aggregate_id=? AND event_type='billing.channel_mirror.requested' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.mapping_id'))=? AND CAST(JSON_UNQUOTE(JSON_EXTRACT(payload,'$.desired_version')) AS UNSIGNED)=? AND status IN ('pending','retry','dead_letter')`, target.ID, target.ID, target.Version); err != nil {
			return current, err
		}
	}
	if state.AdvanceEventID == "" {
		// 旧回执无事件指针时追加当前阶段唤醒，不猜测或改写历史事件。
		state.AdvanceEventID, err = billing.NewID()
		if err != nil {
			return current, err
		}
		raw, err = json.Marshal(state)
		if err != nil {
			return current, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE admin_command_receipts SET operation_context=? WHERE id=?`, raw, receipt); err != nil {
			return current, err
		}
		if err = enqueuePriceSwitch(ctx, tx, receipt, mutation.Pricing.Model, state.AdvanceEventID); err != nil {
			return current, err
		}
	} else {
		if _, err = tx.ExecContext(ctx, `UPDATE outbox_events SET status='pending',attempts=0,available_at=UTC_TIMESTAMP(),locked_at=NULL,locked_by=NULL,processed_at=NULL,last_error=NULL WHERE id=? AND aggregate_id=? AND event_type='billing.pricing_switch.advance' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.receipt_id'))=? AND status IN ('pending','retry','dead_letter')`, state.AdvanceEventID, mutation.Pricing.Model, receipt); err != nil {
			return current, err
		}
	}
	if err = tx.Commit(); err != nil {
		return current, err
	}
	current.PriceSwitchState, current.EffectiveRevision, current.PriceSwitchOperationID = state.Phase, state.OriginalRevision, receipt
	current.ServingResult = &billing.ServingResult{State: state.Phase, Converging: true}
	return current, &billing.ServingConvergenceError{Model: mutation.Pricing.Model, Pending: len(state.Mappings)}
}
