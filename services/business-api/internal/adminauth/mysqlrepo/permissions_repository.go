package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
)

func (r *Repository) ListPermissions(ctx context.Context, adminID string) ([]adminauth.PermissionGrant, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT permission,granted_at,granted_by FROM admin_permissions WHERE admin_id=? ORDER BY permission`, adminID)
	if err != nil {
		return nil, fmt.Errorf("list admin permissions: %w", err)
	}
	defer rows.Close()
	values := []adminauth.PermissionGrant{}
	for rows.Next() {
		var value adminauth.PermissionGrant
		if err := rows.Scan(&value.Permission, &value.GrantedAt, &value.GrantedBy); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func (r *Repository) ReplacePermissions(ctx context.Context, command adminauth.ReplacePermissionsCommand) ([]adminauth.PermissionGrant, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var role string
	err = tx.QueryRowContext(ctx, `SELECT role FROM users WHERE id=? FOR UPDATE`, command.AdminID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) || role != "viewer" {
		return nil, adminauth.ErrAdminAccountNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM admin_permissions WHERE admin_id=?`, command.AdminID); err != nil {
		return nil, err
	}
	values := make([]adminauth.PermissionGrant, 0, len(command.Permissions))
	for _, permission := range command.Permissions {
		if _, err = tx.ExecContext(ctx, `INSERT INTO admin_permissions(admin_id,permission,granted_at,granted_by) VALUES(?,?,?,?)`, command.AdminID, permission, command.At, command.Actor.UserID); err != nil {
			return nil, err
		}
		values = append(values, adminauth.PermissionGrant{Permission: permission, GrantedAt: command.At, GrantedBy: command.Actor.UserID})
	}
	after, err := json.Marshal(map[string]any{"permissions": command.Permissions})
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,outcome,after_json,created_at) VALUES(?,?,?,?,?,?, 'succeeded',?,?)`, command.Actor.UserID, command.Actor.Role, "admin.permission.replace", "admin_permission", command.AdminID, command.Reason, after, command.At); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return values, nil
}
