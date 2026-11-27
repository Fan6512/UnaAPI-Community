package mysqlrepo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/useradmin"
)

const adminUserColumns = "id,email,role,status,provisioning_status,token_version,gateway_state_version,created_at,email_verified_at"

func (r *Repository) ListUsers(ctx context.Context, q useradmin.Query) (useradmin.Page, error) {
	where := []string{"1=1"}
	args := []any{}
	if q.Search != "" {
		where = append(where, "(email LIKE ? OR id=?)")
		args = append(args, "%"+q.Search+"%", q.Search)
	}
	if q.Status != "" {
		where = append(where, "status=?")
		args = append(args, q.Status)
	}
	if q.Role != "" {
		where = append(where, "role=?")
		args = append(args, q.Role)
	}
	clause := strings.Join(where, " AND ")
	var total int64
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users WHERE "+clause, args...).Scan(&total); err != nil {
		return useradmin.Page{}, fmt.Errorf("count users: %w", err)
	}
	queryArgs := append(append([]any{}, args...), q.PageSize, (q.Page-1)*q.PageSize)
	rows, err := r.db.QueryContext(ctx, "SELECT "+adminUserColumns+" FROM users WHERE "+clause+" ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?", queryArgs...)
	if err != nil {
		return useradmin.Page{}, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	items := make([]useradmin.User, 0)
	for rows.Next() {
		v, e := scanAdminUser(rows)
		if e != nil {
			return useradmin.Page{}, e
		}
		items = append(items, v)
	}
	if err := rows.Err(); err != nil {
		return useradmin.Page{}, fmt.Errorf("iterate users: %w", err)
	}
	return useradmin.Page{Items: items, Page: q.Page, PageSize: q.PageSize, Total: total}, nil
}
func (r *Repository) GetUser(ctx context.Context, id string) (useradmin.User, error) {
	v, e := scanAdminUser(r.db.QueryRowContext(ctx, "SELECT "+adminUserColumns+" FROM users WHERE id=? LIMIT 1", id))
	if errors.Is(e, sql.ErrNoRows) {
		return useradmin.User{}, useradmin.ErrNotFound
	}
	return v, e
}
func (r *Repository) ApplyUserMutation(ctx context.Context, m useradmin.Mutation) (useradmin.User, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return useradmin.User{}, fmt.Errorf("begin user mutation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	current, err := scanAdminUser(tx.QueryRowContext(ctx, "SELECT "+adminUserColumns+" FROM users WHERE id=? FOR UPDATE", m.UserID))
	if errors.Is(err, sql.ErrNoRows) {
		return useradmin.User{}, useradmin.ErrNotFound
	}
	if err != nil {
		return useradmin.User{}, err
	}
	if current.TokenVersion != m.ExpectedTokenVersion {
		return useradmin.User{}, useradmin.ErrConflict
	}
	next := current
	if m.Status != "" {
		next.Status = m.Status
	}
	if m.Role != "" {
		next.Role = m.Role
	}
	next.TokenVersion++
	next.GatewayStateVersion++
	result, err := tx.ExecContext(ctx, "UPDATE users SET status=?,role=?,token_version=?,gateway_state_version=?,updated_at=? WHERE id=? AND token_version=?", next.Status, next.Role, next.TokenVersion, next.GatewayStateVersion, m.At, m.UserID, m.ExpectedTokenVersion)
	if err != nil {
		return useradmin.User{}, fmt.Errorf("update user: %w", err)
	}
	affected, _ := result.RowsAffected()
	if affected != 1 {
		return useradmin.User{}, useradmin.ErrConflict
	}
	payload, _ := json.Marshal(map[string]any{"user_id": next.ID, "status": next.Status, "provisioning_status": next.ProvisioningStatus, "version": next.GatewayStateVersion})
	eventID, err := userAdminRandomID()
	if err != nil {
		return useradmin.User{}, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,created_at) VALUES(?,'user',?,'user.status.changed',?,'pending',0,?,?)", eventID, next.ID, payload, m.At, m.At); err != nil {
		return useradmin.User{}, fmt.Errorf("insert user state outbox: %w", err)
	}
	before, _ := json.Marshal(map[string]any{"status": current.Status, "role": current.Role, "token_version": current.TokenVersion, "gateway_state_version": current.GatewayStateVersion})
	after, _ := json.Marshal(map[string]any{"status": next.Status, "role": next.Role, "token_version": next.TokenVersion, "gateway_state_version": next.GatewayStateVersion})
	if _, err = tx.ExecContext(ctx, "INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,outcome,resource_version,before_json,after_json,request_id,ip,created_at) VALUES(?,?,?,?,?,?,'succeeded',?,?,?,?,?,?)", m.Actor.UserID, m.Actor.Role, m.Action, "user", next.ID, m.Reason, next.TokenVersion, before, after, nullAdminString(m.Actor.RequestID), nullAdminString(m.Actor.IP), m.At); err != nil {
		return useradmin.User{}, fmt.Errorf("insert user audit: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return useradmin.User{}, fmt.Errorf("commit user mutation: %w", err)
	}
	return next, nil
}
func (r *Repository) ListSecurityEvents(ctx context.Context, userID string, limit int) ([]useradmin.SecurityEvent, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT id,action,outcome,COALESCE(reason,''),COALESCE(actor_user_id,''),created_at FROM audit_logs WHERE resource_type='user' AND resource_id=? ORDER BY created_at DESC,id DESC LIMIT ?", userID, limit)
	if err != nil {
		return nil, fmt.Errorf("list user security events: %w", err)
	}
	defer rows.Close()
	out := make([]useradmin.SecurityEvent, 0)
	for rows.Next() {
		var v useradmin.SecurityEvent
		if err := rows.Scan(&v.ID, &v.Action, &v.Outcome, &v.Reason, &v.ActorUserID, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func scanAdminUser(row rowScanner) (useradmin.User, error) {
	var v useradmin.User
	if err := row.Scan(&v.ID, &v.Email, &v.Role, &v.Status, &v.ProvisioningStatus, &v.TokenVersion, &v.GatewayStateVersion, &v.CreatedAt, &v.EmailVerifiedAt); err != nil {
		return useradmin.User{}, err
	}
	return v, nil
}
func userAdminRandomID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate user event id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}
func nullAdminString(v string) any {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return v
}
