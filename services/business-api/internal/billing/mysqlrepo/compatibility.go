package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

const compatibilityColumns = "id,model,channel_id,adapter_protocol,capability_class,request_type,billing_unit,log_schema_version,state,evidence_ref,reason,created_at,updated_at"

func scanCompatibility(row rowScanner) (billing.CompatibilityCheck, error) {
	var value billing.CompatibilityCheck
	var capabilityClass, requestType, unit, state sql.NullString
	if err := row.Scan(&value.ID, &value.Model, &value.Key.ChannelID, &value.Key.AdapterProtocol, &capabilityClass, &requestType, &unit, &value.Key.LogSchemaVersion, &state, &value.EvidenceRef, &value.Reason, &value.CreatedAt, &value.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return billing.CompatibilityCheck{}, billing.ErrNotFound
		}
		return billing.CompatibilityCheck{}, fmt.Errorf("scan compatibility check: %w", err)
	}
	value.Key.CapabilityClass = billing.CapabilityClass(capabilityClass.String)
	value.Key.RequestType = billing.RequestType(requestType.String)
	value.Key.BillingUnit = billing.PricingUnit(unit.String)
	value.State = billing.CompatibilityState(state.String)
	if err := value.Validate(); err != nil {
		return billing.CompatibilityCheck{}, err
	}
	return value, nil
}

func (r *Repository) ListCompatibility(ctx context.Context, query billing.CompatibilityQuery) ([]billing.CompatibilityCheck, error) {
	if query.Limit <= 0 || query.Limit > 100 {
		return nil, billing.ErrValidation
	}
	sqlQuery := "SELECT " + compatibilityColumns + " FROM model_compatibility_checks WHERE 1=1"
	args := make([]any, 0, 3)
	if strings.TrimSpace(query.Model) != "" {
		sqlQuery += " AND model=?"
		args = append(args, strings.TrimSpace(query.Model))
	}
	if query.State != "" {
		sqlQuery += " AND state=?"
		args = append(args, string(query.State))
	}
	sqlQuery += " ORDER BY updated_at DESC,id DESC LIMIT ?"
	args = append(args, query.Limit)
	rows, err := r.db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("list compatibility checks: %w", err)
	}
	defer rows.Close()
	out := make([]billing.CompatibilityCheck, 0)
	for rows.Next() {
		item, scanErr := scanCompatibility(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate compatibility checks: %w", err)
	}
	return out, nil
}

func (r *Repository) GetCompatibility(ctx context.Context, id string) (billing.CompatibilityCheck, error) {
	return scanCompatibility(r.db.QueryRowContext(ctx, "SELECT "+compatibilityColumns+" FROM model_compatibility_checks WHERE id=? LIMIT 1", strings.TrimSpace(id)))
}

func (r *Repository) CreateCompatibility(ctx context.Context, check billing.CompatibilityCheck) (billing.CompatibilityCheck, error) {
	if err := check.Validate(); err != nil {
		return billing.CompatibilityCheck{}, err
	}
	if check.ID == "" {
		id, err := billing.NewID()
		if err != nil {
			return billing.CompatibilityCheck{}, err
		}
		check.ID = id
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO model_compatibility_checks(id,model,channel_id,adapter_protocol,capability_class,request_type,billing_unit,log_schema_version,state,evidence_ref,reason) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, check.ID, check.Model, check.Key.ChannelID, check.Key.AdapterProtocol, string(check.Key.CapabilityClass), string(check.Key.RequestType), string(check.Key.BillingUnit), check.Key.LogSchemaVersion, string(billing.CompatibilityCandidate), check.EvidenceRef, check.Reason)
	if err != nil {
		return billing.CompatibilityCheck{}, fmt.Errorf("create compatibility check: %w", err)
	}
	return r.GetCompatibility(ctx, check.ID)
}

func (r *Repository) TransitionCompatibility(ctx context.Context, id string, from, to billing.CompatibilityState, reason string) (billing.CompatibilityCheck, error) {
	if !billing.CanTransitionCompatibility(from, to) {
		return billing.CompatibilityCheck{}, billing.ErrCompatibilityTransition
	}
	result, err := r.db.ExecContext(ctx, "UPDATE model_compatibility_checks SET state=?,reason=?,last_checked_at=CASE WHEN ?='canary' OR ?='enabled' THEN CURRENT_TIMESTAMP ELSE last_checked_at END WHERE id=? AND state=?", string(to), strings.TrimSpace(reason), string(to), string(to), strings.TrimSpace(id), string(from))
	if err != nil {
		return billing.CompatibilityCheck{}, fmt.Errorf("transition compatibility check: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return billing.CompatibilityCheck{}, fmt.Errorf("read compatibility transition count: %w", err)
	}
	if affected != 1 {
		current, getErr := r.GetCompatibility(ctx, id)
		if errors.Is(getErr, billing.ErrNotFound) {
			return billing.CompatibilityCheck{}, billing.ErrNotFound
		}
		if getErr != nil {
			return billing.CompatibilityCheck{}, getErr
		}
		if current.State == to && current.Reason == strings.TrimSpace(reason) {
			return current, nil
		}
		return billing.CompatibilityCheck{}, billing.ErrCompatibilityTransition
	}
	return r.GetCompatibility(ctx, id)
}

func (r *Repository) RecordCompatibilityReview(ctx context.Context, id string, state billing.CompatibilityState, evidenceRef, reason string) (billing.CompatibilityCheck, error) {
	id, evidenceRef, reason = strings.TrimSpace(id), strings.TrimSpace(evidenceRef), strings.TrimSpace(reason)
	if len(id) != 32 || evidenceRef == "" || len(evidenceRef) > 500 || len(reason) > 255 {
		return billing.CompatibilityCheck{}, billing.ErrValidation
	}
	result, err := r.db.ExecContext(ctx, "UPDATE model_compatibility_checks SET evidence_ref=?,reason=?,last_checked_at=CURRENT_TIMESTAMP WHERE id=? AND state=?", evidenceRef, reason, id, string(state))
	if err != nil {
		return billing.CompatibilityCheck{}, fmt.Errorf("record compatibility review: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return billing.CompatibilityCheck{}, fmt.Errorf("read compatibility review count: %w", err)
	}
	if affected != 1 {
		if _, getErr := r.GetCompatibility(ctx, id); errors.Is(getErr, billing.ErrNotFound) {
			return billing.CompatibilityCheck{}, billing.ErrNotFound
		}
		return billing.CompatibilityCheck{}, billing.ErrCompatibilityTransition
	}
	return r.GetCompatibility(ctx, id)
}
