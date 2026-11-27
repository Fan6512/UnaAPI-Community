package mysqlrepo

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminops"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

func (r *Repository) ListAdminRequests(ctx context.Context, q adminops.RequestQuery) (adminops.RequestPage, error) {
	where := []string{"created_at>=?", "created_at<=?"}
	args := []any{q.From, q.To}
	add := func(column, value string) {
		if value != "" {
			where = append(where, column+"=?")
			args = append(args, value)
		}
	}
	add("user_id", q.UserID)
	add("api_key_id", q.APIKeyID)
	add("model", q.Model)
	add("channel_name", q.Channel)
	if q.RequestID != "" {
		where = append(where, "(id=? OR newapi_log_id=?)")
		args = append(args, q.RequestID, q.RequestID)
	}
	if q.RequestType != "" {
		add("request_type", string(q.RequestType))
	}
	if q.Status != "" {
		add("status", string(q.Status))
	}
	if !q.BeforeCreatedAt.IsZero() {
		where = append(where, "(created_at<? OR (created_at=? AND id<?))")
		args = append(args, q.BeforeCreatedAt, q.BeforeCreatedAt, q.BeforeID)
	}
	query := "SELECT " + logColumns + " FROM request_logs WHERE " + strings.Join(where, " AND ") + " ORDER BY created_at DESC,id DESC LIMIT ?"
	args = append(args, q.Limit+1)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return adminops.RequestPage{}, fmt.Errorf("list admin request logs: %w", err)
	}
	defer rows.Close()
	items := make([]billing.RequestLog, 0, q.Limit+1)
	for rows.Next() {
		v, e := scanRequestLog(rows)
		if e != nil {
			return adminops.RequestPage{}, e
		}
		items = append(items, v)
	}
	if err := rows.Err(); err != nil {
		return adminops.RequestPage{}, fmt.Errorf("iterate admin request logs: %w", err)
	}
	page := adminops.RequestPage{}
	if len(items) > q.Limit {
		marker := items[q.Limit-1]
		page.NextCreatedAt, page.NextID = marker.CreatedAt, marker.ID
		items = items[:q.Limit]
	}
	page.Items = items
	return page, nil
}

func (r *Repository) GetAdminRequest(ctx context.Context, id string) (billing.RequestLog, error) {
	value, err := scanRequestLog(r.db.QueryRowContext(ctx, "SELECT "+logColumns+" FROM request_logs WHERE id=? OR newapi_log_id=? ORDER BY id LIMIT 1", id, id))
	if err == sql.ErrNoRows {
		return billing.RequestLog{}, adminops.ErrNotFound
	}
	if err != nil {
		return billing.RequestLog{}, fmt.Errorf("get admin request log: %w", err)
	}
	return value, nil
}

func (r *Repository) ListAdminOperations(ctx context.Context, q adminops.OperationQuery) ([]adminops.Operation, error) {
	values := make([]adminops.Operation, 0, q.Limit*2)
	if q.Kind == "" || q.Kind == "billing_hold" {
		rows, err := r.db.QueryContext(ctx, `SELECT id,newapi_log_id,reason_code,attempt_count,CASE WHEN dead_lettered_at IS NOT NULL THEN 'dead_letter' WHEN resolved_at IS NOT NULL THEN 'resolved' ELSE 'pending' END,created_at,updated_at FROM billing_ingest_hold WHERE created_at>=? AND created_at<=? AND (?='' OR (CASE WHEN dead_lettered_at IS NOT NULL THEN 'dead_letter' WHEN resolved_at IS NOT NULL THEN 'resolved' ELSE 'pending' END)=?) ORDER BY created_at DESC LIMIT ?`, q.From, q.To, q.Status, q.Status, q.Limit)
		if err != nil {
			return nil, fmt.Errorf("list billing holds: %w", err)
		}
		for rows.Next() {
			var v adminops.Operation
			if err := rows.Scan(&v.ID, &v.ReferenceID, &v.ReasonCode, &v.Attempts, &v.Status, &v.CreatedAt, &v.UpdatedAt); err != nil {
				rows.Close()
				return nil, err
			}
			v.Kind = "billing_hold"
			values = append(values, v)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	if q.Kind == "" || q.Kind == "outbox_dead_letter" {
		rows, err := r.db.QueryContext(ctx, `SELECT id,aggregate_id,event_type,attempts,status,created_at FROM outbox_events WHERE status='dead_letter' AND created_at>=? AND created_at<=? AND (?='' OR status=?) ORDER BY created_at DESC LIMIT ?`, q.From, q.To, q.Status, q.Status, q.Limit)
		if err != nil {
			return nil, fmt.Errorf("list dead-letter outbox: %w", err)
		}
		for rows.Next() {
			var v adminops.Operation
			if err := rows.Scan(&v.ID, &v.ReferenceID, &v.ReasonCode, &v.Attempts, &v.Status, &v.CreatedAt); err != nil {
				rows.Close()
				return nil, err
			}
			v.Kind = "outbox_dead_letter"
			v.UpdatedAt = v.CreatedAt
			values = append(values, v)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	sort.Slice(values, func(i, j int) bool {
		if values[i].CreatedAt.Equal(values[j].CreatedAt) {
			return values[i].ID > values[j].ID
		}
		return values[i].CreatedAt.After(values[j].CreatedAt)
	})
	if len(values) > q.Limit {
		values = values[:q.Limit]
	}
	return values, nil
}
