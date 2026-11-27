package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
)

const adminEventColumns = `id,user_id,api_key_id,COALESCE(request_id,''),event_type,risk_level,rule_id,detail,action_taken,status,version,assigned_to,resolved_by,resolved_at,resolution,COALESCE(ip,''),COALESCE(user_agent_hash,''),created_at`

func (r *Repository) ListAdminRiskEvents(ctx context.Context, query risk.EventQuery) ([]risk.Event, error) {
	where := []string{"1=1"}
	args := make([]any, 0, 4)
	if query.Status != "" {
		where = append(where, "status=?")
		args = append(args, query.Status)
	}
	if query.RiskLevel != "" {
		where = append(where, "risk_level=?")
		args = append(args, query.RiskLevel)
	}
	if query.AssignedTo != "" {
		where = append(where, "assigned_to=?")
		args = append(args, query.AssignedTo)
	}
	args = append(args, query.Limit)
	rows, err := r.db.QueryContext(ctx, "SELECT "+adminEventColumns+" FROM risk_events WHERE "+strings.Join(where, " AND ")+" ORDER BY created_at DESC,id DESC LIMIT ?", args...)
	if err != nil {
		return nil, fmt.Errorf("list admin risk events: %w", err)
	}
	defer rows.Close()
	items := make([]risk.Event, 0, query.Limit)
	for rows.Next() {
		value, err := scanAdminEvent(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, value)
	}
	return items, rows.Err()
}

func (r *Repository) ApplyRiskEventCommand(ctx context.Context, command risk.EventCommand) (risk.Event, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return risk.Event{}, err
	}
	defer tx.Rollback()
	current, err := scanAdminEvent(tx.QueryRowContext(ctx, "SELECT "+adminEventColumns+" FROM risk_events WHERE id=? FOR UPDATE", command.EventID))
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, risk.ErrEventNotFound) {
		return risk.Event{}, risk.ErrEventNotFound
	}
	if err != nil {
		return risk.Event{}, err
	}
	if current.Version != command.ExpectedVersion {
		return risk.Event{}, risk.ErrEventConflict
	}
	next := current
	next.Version++
	resolvedBy := sql.NullString{}
	resolvedAt := sql.NullTime{}
	resolution := any(nil)
	switch command.Action {
	case risk.EventAccept:
		if current.Status != risk.EventOpen {
			return risk.Event{}, risk.ErrInvalidEventMove
		}
		next.Status = risk.EventInReview
		next.AssignedTo = stringPointer(command.Actor.UserID)
	case risk.EventAssign:
		if current.Status != risk.EventOpen && current.Status != risk.EventInReview {
			return risk.Event{}, risk.ErrInvalidEventMove
		}
		next.Status = risk.EventInReview
		next.AssignedTo = stringPointer(command.AssigneeID)
	case risk.EventResolve:
		if !risk.CanTransitionEventStatus(current.Status, risk.EventResolved) {
			return risk.Event{}, risk.ErrInvalidEventMove
		}
		next.Status = risk.EventResolved
		next.ResolvedBy = stringPointer(command.Actor.UserID)
		next.ResolvedAt = timePointer(command.At)
		next.Resolution = command.Resolution
		resolvedBy = sql.NullString{String: command.Actor.UserID, Valid: true}
		resolvedAt = sql.NullTime{Time: command.At, Valid: true}
		encoded, marshalErr := json.Marshal(command.Resolution)
		if marshalErr != nil {
			return risk.Event{}, marshalErr
		}
		resolution = encoded
	case risk.EventDismiss:
		if !risk.CanTransitionEventStatus(current.Status, risk.EventDismissed) {
			return risk.Event{}, risk.ErrInvalidEventMove
		}
		next.Status = risk.EventDismissed
		next.ResolvedBy = stringPointer(command.Actor.UserID)
		next.ResolvedAt = timePointer(command.At)
		next.Resolution = command.Resolution
		resolvedBy = sql.NullString{String: command.Actor.UserID, Valid: true}
		resolvedAt = sql.NullTime{Time: command.At, Valid: true}
		encoded, marshalErr := json.Marshal(command.Resolution)
		if marshalErr != nil {
			return risk.Event{}, marshalErr
		}
		resolution = encoded
	default:
		return risk.Event{}, risk.ErrAdminValidation
	}
	result, err := tx.ExecContext(ctx, `UPDATE risk_events SET status=?,version=version+1,assigned_to=?,resolved_by=?,resolved_at=?,resolution=? WHERE id=? AND version=?`, next.Status, next.AssignedTo, resolvedBy, resolvedAt, resolution, command.EventID, command.ExpectedVersion)
	if err != nil {
		return risk.Event{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return risk.Event{}, risk.ErrEventConflict
	}
	before := eventAuditSnapshot(current)
	after := eventAuditSnapshot(next)
	actorID := command.Actor.UserID
	if err := insertAudit(ctx, tx, risk.AuditLog{ActorUserID: &actorID, ActorRole: command.Actor.Role, Action: "risk.event." + string(command.Action), ResourceType: "risk_event", ResourceID: fmt.Sprintf("%d", command.EventID), Reason: command.Reason, Outcome: risk.AuditSucceeded, ResourceVersion: next.Version, Before: before, After: after, RequestID: command.Actor.RequestID, IP: command.Actor.IP, CreatedAt: command.At}); err != nil {
		return risk.Event{}, err
	}
	if err := tx.Commit(); err != nil {
		return risk.Event{}, err
	}
	return next, nil
}

type scanner interface{ Scan(...any) error }

func scanAdminEvent(row scanner) (risk.Event, error) {
	var value risk.Event
	var userID, apiKeyID, assignedTo, resolvedBy sql.NullString
	var ruleID sql.NullInt64
	var resolvedAt sql.NullTime
	var detail, resolution []byte
	if err := row.Scan(&value.ID, &userID, &apiKeyID, &value.RequestID, &value.EventType, &value.RiskLevel, &ruleID, &detail, &value.ActionTaken, &value.Status, &value.Version, &assignedTo, &resolvedBy, &resolvedAt, &resolution, &value.IP, &value.UserAgentHash, &value.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return risk.Event{}, risk.ErrEventNotFound
		}
		return risk.Event{}, err
	}
	if userID.Valid {
		value.UserID = stringPointer(userID.String)
	}
	if apiKeyID.Valid {
		value.APIKeyID = stringPointer(apiKeyID.String)
	}
	if ruleID.Valid {
		id := ruleID.Int64
		value.RuleID = &id
	}
	if assignedTo.Valid {
		value.AssignedTo = stringPointer(assignedTo.String)
	}
	if resolvedBy.Valid {
		value.ResolvedBy = stringPointer(resolvedBy.String)
	}
	if resolvedAt.Valid {
		value.ResolvedAt = timePointer(resolvedAt.Time)
	}
	if len(detail) > 0 {
		_ = json.Unmarshal(detail, &value.Detail)
	}
	if len(resolution) > 0 {
		_ = json.Unmarshal(resolution, &value.Resolution)
	}
	return value, nil
}

func eventAuditSnapshot(value risk.Event) map[string]any {
	return map[string]any{"status": value.Status, "version": value.Version, "assigned_to": value.AssignedTo, "resolved_by": value.ResolvedBy, "resolved_at": value.ResolvedAt, "resolution": value.Resolution}
}
func stringPointer(value string) *string     { return &value }
func timePointer(value time.Time) *time.Time { return &value }
