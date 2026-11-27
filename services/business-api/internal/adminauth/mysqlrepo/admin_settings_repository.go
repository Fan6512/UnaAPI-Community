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
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

const adminSettingsColumns = `u.id,u.email,u.role,u.status,u.token_version,u.must_change_password,COALESCE(m.status,'disabled'),COALESCE(m.version,0),u.created_at`

func (r *Repository) ListAdminAccounts(ctx context.Context) ([]adminauth.AdminAccount, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+adminSettingsColumns+` FROM users u LEFT JOIN admin_mfa_credentials m ON m.user_id=u.id WHERE u.role IN ('viewer','admin') ORDER BY FIELD(u.role,'admin','viewer'),u.created_at ASC,u.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list admin accounts: %w", err)
	}
	defer rows.Close()
	items := make([]adminauth.AdminAccount, 0)
	for rows.Next() {
		value, scanErr := scanAdminSettingsAccount(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, value)
	}
	return items, rows.Err()
}

func (r *Repository) CreateAdminAccount(ctx context.Context, command adminauth.CreateAdminCommand) (adminauth.AdminAccount, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO users(id,email,password_hash,role,status,provisioning_status,token_version,must_change_password,email_verified_at,created_at,updated_at) VALUES(?,?,?,?,'active','ready',1,TRUE,?,?,?)`, command.ID, command.Email, command.PasswordHash, command.Role, command.At, command.At, command.At)
	if err != nil {
		var mysqlErr *mysqlDriver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
			return adminauth.AdminAccount{}, adminauth.ErrAdminEmailConflict
		}
		return adminauth.AdminAccount{}, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO wallets (id, user_id, balance, freeze_balance, version, updated_at) VALUES (?, ?, 0.0000, 0.0000, 1, ?)", command.ID, command.ID, command.At); err != nil {
		return adminauth.AdminAccount{}, err
	}
	if err = insertInitialUserStatus(ctx, tx, command.ID, command.At); err != nil {
		return adminauth.AdminAccount{}, err
	}
	after := map[string]any{"id": command.ID, "email": command.Email, "role": command.Role, "status": "active", "token_version": 1, "must_change_password": true, "mfa_status": "disabled"}
	if err = insertSettingsAudit(ctx, tx, adminauth.SettingsAudit{Actor: command.Actor, Action: "admin.account.create", ResourceID: command.ID, Reason: command.Reason, Outcome: "succeeded", ResourceVersion: 1, Before: map[string]any{}, After: after, At: command.At}); err != nil {
		return adminauth.AdminAccount{}, err
	}
	if err = tx.Commit(); err != nil {
		return adminauth.AdminAccount{}, err
	}
	return r.adminSettingsAccount(ctx, r.db, command.ID)
}

func insertInitialUserStatus(ctx context.Context, tx *sql.Tx, userID string, at time.Time) error {
	var snapshot usercache.Snapshot
	if err := tx.QueryRowContext(ctx, `SELECT id,status,provisioning_status,gateway_state_version FROM users WHERE id=?`, userID).Scan(&snapshot.UserID, &snapshot.Status, &snapshot.ProvisioningStatus, &snapshot.Version); err != nil {
		return err
	}
	if err := usercache.Validate(snapshot); err != nil {
		return err
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	var eventID [16]byte
	if _, err = rand.Read(eventID[:]); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,created_at) VALUES(?,'user',?,'user.status.changed',?,'pending',0,?,?)`, hex.EncodeToString(eventID[:]), snapshot.UserID, payload, at, at)
	return err
}

func (r *Repository) MutateAdminAccount(ctx context.Context, command adminauth.MutateAdminCommand) (adminauth.AdminAccount, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	defer tx.Rollback()
	current, err := r.lockAdminAccount(ctx, tx, command.ID)
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	if current.TokenVersion != command.ExpectedTokenVersion {
		return adminauth.AdminAccount{}, adminauth.ErrAdminAccountConflict
	}
	nextRole, nextStatus := current.Role, current.Status
	if command.Role != "" {
		nextRole = command.Role
	}
	if command.Status != "" {
		nextStatus = command.Status
	}
	if command.Actor.UserID == command.ID && (nextRole != "admin" || nextStatus != "active") {
		return adminauth.AdminAccount{}, adminauth.ErrSelfMutation
	}
	if current.Role == "admin" && current.Status == "active" && (nextRole != "admin" || nextStatus != "active") {
		count, lockErr := lockActiveAdmins(ctx, tx)
		if lockErr != nil {
			return adminauth.AdminAccount{}, lockErr
		}
		if count <= 1 {
			return adminauth.AdminAccount{}, adminauth.ErrLastActiveAdmin
		}
	}
	statusChanged := nextStatus != current.Status
	update := `UPDATE users SET role=?,status=?,token_version=token_version+1,updated_at=? WHERE id=? AND token_version=?`
	if statusChanged {
		update = `UPDATE users SET role=?,status=?,token_version=token_version+1,gateway_state_version=gateway_state_version+1,updated_at=? WHERE id=? AND token_version=?`
	}
	result, err := tx.ExecContext(ctx, update, nextRole, nextStatus, command.At, command.ID, command.ExpectedTokenVersion)
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return adminauth.AdminAccount{}, adminauth.ErrAdminAccountConflict
	}
	if statusChanged {
		snapshot := usercache.Snapshot{UserID: current.ID}
		if err = tx.QueryRowContext(ctx, `SELECT status,provisioning_status,gateway_state_version FROM users WHERE id=?`, current.ID).Scan(&snapshot.Status, &snapshot.ProvisioningStatus, &snapshot.Version); err != nil {
			return adminauth.AdminAccount{}, err
		}
		if err = usercache.Validate(snapshot); err != nil {
			return adminauth.AdminAccount{}, err
		}
		payload, err := json.Marshal(snapshot)
		if err != nil {
			return adminauth.AdminAccount{}, err
		}
		var eventID [16]byte
		if _, err = rand.Read(eventID[:]); err != nil {
			return adminauth.AdminAccount{}, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,created_at) VALUES(?,'user',?,'user.status.changed',?,'pending',0,?,?)`, hex.EncodeToString(eventID[:]), snapshot.UserID, payload, command.At, command.At); err != nil {
			return adminauth.AdminAccount{}, err
		}
	}
	next := current
	next.Role = nextRole
	next.Status = nextStatus
	next.TokenVersion++
	if err = insertSettingsAudit(ctx, tx, adminauth.SettingsAudit{Actor: command.Actor, Action: command.Action, ResourceID: command.ID, Reason: command.Reason, Outcome: "succeeded", ResourceVersion: uint64(next.TokenVersion), Before: settingsSnapshot(current), After: settingsSnapshot(next), At: command.At}); err != nil {
		return adminauth.AdminAccount{}, err
	}
	if err = tx.Commit(); err != nil {
		return adminauth.AdminAccount{}, err
	}
	return r.adminSettingsAccount(ctx, r.db, command.ID)
}

func (r *Repository) ChangeAdminPassword(ctx context.Context, command adminauth.ChangePasswordCommand) (adminauth.AdminAccount, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	defer tx.Rollback()
	current, err := r.lockAdminAccount(ctx, tx, command.ID)
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	if current.TokenVersion != command.ExpectedTokenVersion {
		return adminauth.AdminAccount{}, adminauth.ErrAdminAccountConflict
	}
	result, err := tx.ExecContext(ctx, `UPDATE users SET password_hash=?,must_change_password=FALSE,password_changed_at=?,token_version=token_version+1,updated_at=? WHERE id=? AND token_version=?`, command.PasswordHash, command.At, command.At, command.ID, command.ExpectedTokenVersion)
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return adminauth.AdminAccount{}, adminauth.ErrAdminAccountConflict
	}
	next := current
	next.TokenVersion++
	next.MustChangePassword = false
	if err = insertSettingsAudit(ctx, tx, adminauth.SettingsAudit{Actor: command.Actor, Action: "admin.password.change", ResourceID: command.ID, Reason: command.Reason, Outcome: "succeeded", ResourceVersion: uint64(next.TokenVersion), Before: map[string]any{"token_version": current.TokenVersion, "must_change_password": current.MustChangePassword}, After: map[string]any{"token_version": next.TokenVersion, "must_change_password": false}, At: command.At}); err != nil {
		return adminauth.AdminAccount{}, err
	}
	if err = tx.Commit(); err != nil {
		return adminauth.AdminAccount{}, err
	}
	return r.adminSettingsAccount(ctx, r.db, command.ID)
}

func (r *Repository) RotateAdminRecoveryCodes(ctx context.Context, command adminauth.RotateRecoveryCommand) (adminauth.AdminAccount, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	defer tx.Rollback()
	current, err := r.lockAdminAccount(ctx, tx, command.ID)
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	if current.TokenVersion != command.ExpectedTokenVersion {
		return adminauth.AdminAccount{}, adminauth.ErrAdminAccountConflict
	}
	var mfaVersion uint64
	var status adminauth.MFAStatus
	if err = tx.QueryRowContext(ctx, `SELECT status,version FROM admin_mfa_credentials WHERE user_id=? FOR UPDATE`, command.ID).Scan(&status, &mfaVersion); errors.Is(err, sql.ErrNoRows) {
		return adminauth.AdminAccount{}, adminauth.ErrMFANotConfigured
	}
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	if status != adminauth.MFAStatusActive {
		return adminauth.AdminAccount{}, adminauth.ErrMFANotConfigured
	}
	if mfaVersion != command.ExpectedMFAVersion {
		return adminauth.AdminAccount{}, adminauth.ErrMFAConflict
	}
	result, err := tx.ExecContext(ctx, `UPDATE admin_mfa_credentials SET recovery_generation=?,version=version+1,updated_at=? WHERE user_id=? AND version=? AND status='active'`, command.Generation, command.At, command.ID, command.ExpectedMFAVersion)
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return adminauth.AdminAccount{}, adminauth.ErrMFAConflict
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM admin_recovery_codes WHERE user_id=?`, command.ID); err != nil {
		return adminauth.AdminAccount{}, err
	}
	for _, code := range command.Codes {
		if _, err = tx.ExecContext(ctx, `INSERT INTO admin_recovery_codes(id,user_id,generation,code_hash,used_at,created_at) VALUES(?,?,?,?,?,?)`, code.ID, code.UserID, code.Generation, code.CodeHash, code.UsedAt, code.CreatedAt); err != nil {
			return adminauth.AdminAccount{}, err
		}
	}
	userResult, err := tx.ExecContext(ctx, `UPDATE users SET token_version=token_version+1,updated_at=? WHERE id=? AND token_version=?`, command.At, command.ID, command.ExpectedTokenVersion)
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	if affected, _ := userResult.RowsAffected(); affected != 1 {
		return adminauth.AdminAccount{}, adminauth.ErrAdminAccountConflict
	}
	next := current
	next.TokenVersion++
	next.MFAVersion = command.ExpectedMFAVersion + 1
	next.MFAStatus = adminauth.MFAStatusActive
	if err = insertSettingsAudit(ctx, tx, adminauth.SettingsAudit{Actor: command.Actor, Action: "admin.recovery.rotate", ResourceID: command.ID, Reason: command.Reason, Outcome: "succeeded", ResourceVersion: uint64(next.TokenVersion), Before: map[string]any{"token_version": current.TokenVersion, "mfa_version": command.ExpectedMFAVersion}, After: map[string]any{"token_version": next.TokenVersion, "mfa_version": next.MFAVersion, "recovery_generation": command.Generation}, At: command.At}); err != nil {
		return adminauth.AdminAccount{}, err
	}
	if err = tx.Commit(); err != nil {
		return adminauth.AdminAccount{}, err
	}
	return r.adminSettingsAccount(ctx, r.db, command.ID)
}

func (r *Repository) ResetAdminMFA(ctx context.Context, command adminauth.ResetMFACommand) (adminauth.AdminAccount, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	defer tx.Rollback()
	current, err := r.lockAdminAccount(ctx, tx, command.ID)
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	if current.TokenVersion != command.ExpectedTokenVersion {
		return adminauth.AdminAccount{}, adminauth.ErrAdminAccountConflict
	}
	var version uint64
	if err = tx.QueryRowContext(ctx, `SELECT version FROM admin_mfa_credentials WHERE user_id=? FOR UPDATE`, command.ID).Scan(&version); errors.Is(err, sql.ErrNoRows) {
		return adminauth.AdminAccount{}, adminauth.ErrMFANotConfigured
	}
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	if version != command.ExpectedMFAVersion {
		return adminauth.AdminAccount{}, adminauth.ErrMFAConflict
	}
	result, err := tx.ExecContext(ctx, `UPDATE admin_mfa_credentials SET status='disabled',last_accepted_timestep=NULL,enabled_at=NULL,version=version+1,updated_at=? WHERE user_id=? AND version=?`, command.At, command.ID, command.ExpectedMFAVersion)
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return adminauth.AdminAccount{}, adminauth.ErrMFAConflict
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM admin_recovery_codes WHERE user_id=?`, command.ID); err != nil {
		return adminauth.AdminAccount{}, err
	}
	userResult, err := tx.ExecContext(ctx, `UPDATE users SET token_version=token_version+1,updated_at=? WHERE id=? AND token_version=?`, command.At, command.ID, command.ExpectedTokenVersion)
	if err != nil {
		return adminauth.AdminAccount{}, err
	}
	if affected, _ := userResult.RowsAffected(); affected != 1 {
		return adminauth.AdminAccount{}, adminauth.ErrAdminAccountConflict
	}
	next := current
	next.TokenVersion++
	next.MFAVersion = version + 1
	next.MFAStatus = adminauth.MFAStatusDisabled
	if err = insertSettingsAudit(ctx, tx, adminauth.SettingsAudit{Actor: command.Actor, Action: "admin.mfa.reset", ResourceID: command.ID, Reason: command.Reason, Outcome: "succeeded", ResourceVersion: uint64(next.TokenVersion), Before: map[string]any{"token_version": current.TokenVersion, "mfa_status": current.MFAStatus, "mfa_version": version}, After: map[string]any{"token_version": next.TokenVersion, "mfa_status": next.MFAStatus, "mfa_version": next.MFAVersion}, At: command.At}); err != nil {
		return adminauth.AdminAccount{}, err
	}
	if err = tx.Commit(); err != nil {
		return adminauth.AdminAccount{}, err
	}
	return r.adminSettingsAccount(ctx, r.db, command.ID)
}

func (r *Repository) RecordSettingsAudit(ctx context.Context, a adminauth.SettingsAudit) error {
	return insertSettingsAudit(ctx, r.db, a)
}

type settingsScanner interface{ Scan(...any) error }

func scanAdminSettingsAccount(row settingsScanner) (adminauth.AdminAccount, error) {
	var value adminauth.AdminAccount
	if err := row.Scan(&value.ID, &value.Email, &value.Role, &value.Status, &value.TokenVersion, &value.MustChangePassword, &value.MFAStatus, &value.MFAVersion, &value.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return adminauth.AdminAccount{}, adminauth.ErrAdminAccountNotFound
		}
		return adminauth.AdminAccount{}, err
	}
	return value, nil
}
func (r *Repository) adminSettingsAccount(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) (adminauth.AdminAccount, error) {
	return scanAdminSettingsAccount(q.QueryRowContext(ctx, `SELECT `+adminSettingsColumns+` FROM users u LEFT JOIN admin_mfa_credentials m ON m.user_id=u.id WHERE u.id=? AND u.role IN ('viewer','admin')`, id))
}
func (r *Repository) lockAdminAccount(ctx context.Context, tx *sql.Tx, id string) (adminauth.AdminAccount, error) {
	return scanAdminSettingsAccount(tx.QueryRowContext(ctx, `SELECT `+adminSettingsColumns+` FROM users u LEFT JOIN admin_mfa_credentials m ON m.user_id=u.id WHERE u.id=? AND u.role IN ('viewer','admin') FOR UPDATE`, id))
}
func lockActiveAdmins(ctx context.Context, tx *sql.Tx) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM users WHERE role='admin' AND status='active' FOR UPDATE`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return 0, err
		}
		count++
	}
	return count, rows.Err()
}
func settingsSnapshot(value adminauth.AdminAccount) map[string]any {
	return map[string]any{"id": value.ID, "email": value.Email, "role": value.Role, "status": value.Status, "token_version": value.TokenVersion, "must_change_password": value.MustChangePassword, "mfa_status": value.MFAStatus, "mfa_version": value.MFAVersion}
}
func insertSettingsAudit(ctx context.Context, e interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, a adminauth.SettingsAudit) error {
	before, err := json.Marshal(a.Before)
	if err != nil {
		return err
	}
	after, err := json.Marshal(a.After)
	if err != nil {
		return err
	}
	_, err = e.ExecContext(ctx, `INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,outcome,resource_version,before_json,after_json,request_id,ip,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, nullSettingsString(a.Actor.UserID), nullSettingsString(a.Actor.Role), a.Action, "admin_account", a.ResourceID, nullSettingsString(a.Reason), a.Outcome, nullSettingsVersion(a.ResourceVersion), before, after, nullSettingsString(a.Actor.RequestID), nullSettingsString(a.Actor.IP), a.At)
	return err
}
func nullSettingsString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}
func nullSettingsVersion(value uint64) any {
	if value == 0 {
		return nil
	}
	return value
}
