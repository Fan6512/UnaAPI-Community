package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminaudit"
)

type Repository struct{ db *sql.DB }

func New(db *sql.DB) *Repository { return &Repository{db: db} }
func (r *Repository) ListAudit(ctx context.Context, q adminaudit.Query) ([]adminaudit.Entry, error) {
	where, args := []string{"1=1"}, make([]any, 0, 8)
	if q.Actor != "" {
		where = append(where, "actor_user_id=?")
		args = append(args, q.Actor)
	}
	if q.Action != "" {
		where = append(where, "action=?")
		args = append(args, q.Action)
	}
	if q.ResourceType != "" {
		where = append(where, "resource_type=?")
		args = append(args, q.ResourceType)
	}
	if q.ResourceID != "" {
		where = append(where, "resource_id=?")
		args = append(args, q.ResourceID)
	}
	if q.Outcome != "" {
		where = append(where, "outcome=?")
		args = append(args, q.Outcome)
	}
	if q.From != nil {
		where = append(where, "created_at>=?")
		args = append(args, *q.From)
	}
	if q.To != nil {
		where = append(where, "created_at<=?")
		args = append(args, *q.To)
	}
	args = append(args, q.Limit)
	rows, err := r.db.QueryContext(ctx, `SELECT id,COALESCE(actor_user_id,''),COALESCE(actor_role,''),action,resource_type,resource_id,COALESCE(reason,''),COALESCE(idempotency_key,''),outcome,resource_version,before_json,after_json,COALESCE(request_id,''),COALESCE(ip,''),created_at FROM audit_logs WHERE `+strings.Join(where, " AND ")+` ORDER BY created_at DESC,id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("list admin audit: %w", err)
	}
	defer rows.Close()
	items := make([]adminaudit.Entry, 0, q.Limit)
	for rows.Next() {
		var v adminaudit.Entry
		var version sql.NullInt64
		var before, after []byte
		if err := rows.Scan(&v.ID, &v.ActorUserID, &v.ActorRole, &v.Action, &v.ResourceType, &v.ResourceID, &v.Reason, &v.IdempotencyKey, &v.Outcome, &version, &before, &after, &v.RequestID, &v.IP, &v.CreatedAt); err != nil {
			return nil, err
		}
		if version.Valid {
			x := uint64(version.Int64)
			v.ResourceVersion = &x
		}
		_ = json.Unmarshal(before, &v.Before)
		_ = json.Unmarshal(after, &v.After)
		v.Before = redactMap(v.Before)
		v.After = redactMap(v.After)
		items = append(items, v)
	}
	return items, rows.Err()
}
func redactMap(value map[string]any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(value))
	for key, item := range value {
		lower := strings.ToLower(key)
		if sensitiveKey(lower) {
			out[key] = "[已脱敏]"
			continue
		}
		out[key] = redactValue(item)
	}
	return out
}
func redactValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return redactMap(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = redactValue(item)
		}
		return out
	case string:
		if len(typed) > 1000 {
			return typed[:1000] + "…"
		}
		return typed
	default:
		return value
	}
}
func sensitiveKey(key string) bool {
	for _, needle := range []string{"password", "password_hash", "refresh_token", "access_token", "raw_key", "private_key", "totp", "recovery_code", "secret", "credential", "ciphertext", "nonce", "envelope", "authorization"} {
		if strings.Contains(key, needle) {
			return true
		}
	}
	return false
}
