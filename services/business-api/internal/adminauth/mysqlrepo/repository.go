package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
)

type Repository struct{ db *sql.DB }

func New(db *sql.DB) *Repository { return &Repository{db: db} }

type BootstrapOutcome string

const (
	BootstrapCreated   BootstrapOutcome = "created"
	BootstrapAdopted   BootstrapOutcome = "adopted"
	BootstrapUnchanged BootstrapOutcome = "unchanged"
)

type bootstrapAccount struct {
	ID                 string
	Email              string
	TokenVersion       uint32
	MustChangePassword bool
}

// RecoverAdmin 在受限离线恢复中原子废止旧认证材料并强制管理员首次登录改密。
func (r *Repository) RecoverAdmin(ctx context.Context, command adminauth.RecoverAdminCommand) (adminauth.RecoveryResult, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return adminauth.RecoveryResult{}, err
	}
	defer tx.Rollback()

	var account struct {
		ID           string
		Role         string
		Status       string
		TokenVersion int64
	}
	err = tx.QueryRowContext(ctx, "SELECT id,role,status,token_version FROM users WHERE email=? FOR UPDATE", command.Email).Scan(&account.ID, &account.Role, &account.Status, &account.TokenVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return adminauth.RecoveryResult{}, adminauth.ErrAdminRecoveryNotFound
	}
	if err != nil {
		return adminauth.RecoveryResult{}, err
	}
	if account.Role != "admin" || account.Status != "active" {
		return adminauth.RecoveryResult{}, adminauth.ErrAdminRecoveryForbidden
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM admin_recovery_codes WHERE user_id=?", account.ID); err != nil {
		return adminauth.RecoveryResult{}, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM admin_mfa_credentials WHERE user_id=?", account.ID); err != nil {
		return adminauth.RecoveryResult{}, err
	}
	result, err := tx.ExecContext(ctx, "UPDATE users SET password_hash=?,token_version=token_version+1,must_change_password=TRUE,password_changed_at=NULL,updated_at=? WHERE id=? AND token_version=?", command.PasswordHash, command.At, account.ID, account.TokenVersion)
	if err != nil {
		return adminauth.RecoveryResult{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return adminauth.RecoveryResult{}, adminauth.ErrAdminRecoveryConflict
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,outcome,resource_version,before_json,after_json,created_at) VALUES(NULL,'system','admin.offline_recovery','admin_account',?,'受限离线管理员恢复','succeeded',?,JSON_OBJECT('token_version',?,'mfa','configured','recovery_codes','present'),JSON_OBJECT('token_version',?,'mfa','removed','recovery_codes','removed'),?)", account.ID, account.TokenVersion+1, account.TokenVersion, account.TokenVersion+1, command.At); err != nil {
		return adminauth.RecoveryResult{}, err
	}
	if err = tx.Commit(); err != nil {
		return adminauth.RecoveryResult{}, err
	}
	return adminauth.RecoveryResult{AccountID: account.ID, Outcome: adminauth.RecoveryOutcomeRecovered}, nil
}

// BootstrapAdmin 创建首个管理员，或在显式授权下接管唯一的遗留管理员。
func (r *Repository) BootstrapAdmin(ctx context.Context, id, email, passwordHash string, adoptExisting bool, at time.Time) (BootstrapOutcome, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, "SELECT id,email,token_version,must_change_password FROM users WHERE role='admin' AND status='active' ORDER BY created_at FOR UPDATE")
	if err != nil {
		return "", err
	}
	accounts := make([]bootstrapAccount, 0, 2)
	for rows.Next() {
		var account bootstrapAccount
		if err = rows.Scan(&account.ID, &account.Email, &account.TokenVersion, &account.MustChangePassword); err != nil {
			rows.Close()
			return "", err
		}
		accounts = append(accounts, account)
		if len(accounts) > 1 {
			rows.Close()
			return "", adminauth.ErrAdminAlreadyBootstrapped
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return "", err
	}
	if err = rows.Close(); err != nil {
		return "", err
	}
	if len(accounts) == 0 {
		if _, err = tx.ExecContext(ctx, "INSERT INTO users(id,email,password_hash,role,status,provisioning_status,token_version,must_change_password,email_verified_at,created_at,updated_at) VALUES(?,?,?,'admin','active','ready',1,TRUE,?,?,?)", id, email, passwordHash, at, at, at); err != nil {
			return "", err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO wallets (id, user_id, balance, freeze_balance, version, updated_at) VALUES (?, ?, 0.0000, 0.0000, 1, ?)", id, id, at); err != nil {
			return "", err
		}
		if err = insertInitialUserStatus(ctx, tx, id, at); err != nil {
			return "", err
		}
		if err = tx.Commit(); err != nil {
			return "", err
		}
		return BootstrapCreated, nil
	}

	account := accounts[0]
	if !strings.EqualFold(account.Email, email) {
		return "", adminauth.ErrAdminAlreadyBootstrapped
	}
	if !adoptExisting || account.MustChangePassword {
		if err = tx.Commit(); err != nil {
			return "", err
		}
		return BootstrapUnchanged, nil
	}

	var credentialUserID string
	err = tx.QueryRowContext(ctx, "SELECT user_id FROM admin_mfa_credentials WHERE user_id=? AND status IN ('pending','active') LIMIT 1 FOR UPDATE", account.ID).Scan(&credentialUserID)
	if err == nil {
		return "", adminauth.ErrAdminAlreadyBootstrapped
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM admin_recovery_codes WHERE user_id=?", account.ID); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM admin_mfa_credentials WHERE user_id=?", account.ID); err != nil {
		return "", err
	}
	result, err := tx.ExecContext(ctx, "UPDATE users SET password_hash=?,must_change_password=TRUE,password_changed_at=NULL,token_version=token_version+1,updated_at=? WHERE id=? AND token_version=? AND must_change_password=FALSE", passwordHash, at, account.ID, account.TokenVersion)
	if err != nil {
		return "", err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return "", adminauth.ErrAdminAlreadyBootstrapped
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,outcome,resource_version,before_json,after_json,created_at) VALUES(NULL,'system','admin.bootstrap.adopt_legacy','admin_account',?,'一次性接管遗留管理员','succeeded',?,JSON_OBJECT('token_version',?,'must_change_password',FALSE),JSON_OBJECT('token_version',?,'must_change_password',TRUE),?)", account.ID, account.TokenVersion+1, account.TokenVersion, account.TokenVersion+1, at); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return BootstrapAdopted, nil
}

func (r *Repository) ByEmail(ctx context.Context, email string) (adminauth.Account, error) {
	return r.account(ctx, "SELECT id,email,password_hash,role,status,token_version,must_change_password FROM users WHERE email=?", email)
}
func (r *Repository) ByID(ctx context.Context, id string) (adminauth.Account, error) {
	return r.account(ctx, "SELECT id,email,password_hash,role,status,token_version,must_change_password FROM users WHERE id=?", id)
}
func (r *Repository) account(ctx context.Context, query string, arg any) (adminauth.Account, error) {
	var value adminauth.Account
	if err := r.db.QueryRowContext(ctx, query, arg).Scan(&value.ID, &value.Email, &value.PasswordHash, &value.Role, &value.Status, &value.TokenVersion, &value.MustChangePassword); err != nil {
		return adminauth.Account{}, err
	}
	return value, nil
}
func (r *Repository) UpdateInitialPassword(ctx context.Context, id, hash string, at time.Time) (adminauth.Account, error) {
	result, err := r.db.ExecContext(ctx, "UPDATE users SET password_hash=?,must_change_password=FALSE,password_changed_at=?,token_version=token_version+1 WHERE id=? AND must_change_password=TRUE", hash, at, id)
	if err != nil {
		return adminauth.Account{}, err
	}
	affected, _ := result.RowsAffected()
	if affected != 1 {
		return adminauth.Account{}, adminauth.ErrChallengeConflict
	}
	return r.ByID(ctx, id)
}

func (r *Repository) ByUserID(ctx context.Context, id string) (adminauth.MFACredential, error) {
	return scanCredential(r.db.QueryRowContext(ctx, "SELECT user_id,status,secret_envelope,secret_kek_version,secret_fingerprint,last_accepted_timestep,recovery_generation,version,enabled_at,created_at,updated_at FROM admin_mfa_credentials WHERE user_id=?", id))
}
func (r *Repository) SaveEnrollment(ctx context.Context, value adminauth.MFACredential, codes []adminauth.RecoveryCode) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO admin_mfa_credentials(user_id,status,secret_envelope,secret_kek_version,secret_fingerprint,last_accepted_timestep,recovery_generation,version,enabled_at,created_at,updated_at) VALUES(?,?,?,?,?,NULL,?,1,NULL,?,?) ON DUPLICATE KEY UPDATE status='pending',secret_envelope=VALUES(secret_envelope),secret_kek_version=VALUES(secret_kek_version),secret_fingerprint=VALUES(secret_fingerprint),last_accepted_timestep=NULL,enabled_at=NULL,version=version+1,updated_at=VALUES(updated_at)`, value.UserID, value.Status, value.SecretEnvelope, value.SecretKEKVersion, value.SecretFingerprint, value.RecoveryGeneration, value.CreatedAt, value.UpdatedAt)
	if err != nil {
		return err
	}
	if len(codes) > 0 {
		if _, err = tx.ExecContext(ctx, "DELETE FROM admin_recovery_codes WHERE user_id=?", value.UserID); err != nil {
			return err
		}
		if err = insertCodes(ctx, tx, codes); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (r *Repository) Activate(ctx context.Context, id string, expected uint64, step int64, at time.Time) (adminauth.MFACredential, error) {
	return r.updateCredential(ctx, "UPDATE admin_mfa_credentials SET status='active',last_accepted_timestep=?,enabled_at=?,version=version+1,updated_at=? WHERE user_id=? AND version=? AND status='pending'", []any{step, at, at, id, expected}, id)
}
func (r *Repository) AcceptTimestep(ctx context.Context, id string, expected uint64, step int64, at time.Time) (adminauth.MFACredential, error) {
	return r.updateCredential(ctx, "UPDATE admin_mfa_credentials SET last_accepted_timestep=?,version=version+1,updated_at=? WHERE user_id=? AND version=? AND status='active' AND (last_accepted_timestep IS NULL OR last_accepted_timestep < ?)", []any{step, at, id, expected, step}, id)
}
func (r *Repository) Disable(ctx context.Context, id string, expected uint64, at time.Time) (adminauth.MFACredential, error) {
	return r.updateCredential(ctx, "UPDATE admin_mfa_credentials SET status='disabled',version=version+1,updated_at=? WHERE user_id=? AND version=?", []any{at, id, expected}, id)
}
func (r *Repository) updateCredential(ctx context.Context, query string, args []any, id string) (adminauth.MFACredential, error) {
	result, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return adminauth.MFACredential{}, err
	}
	affected, _ := result.RowsAffected()
	if affected != 1 {
		return adminauth.MFACredential{}, adminauth.ErrMFAConflict
	}
	return r.ByUserID(ctx, id)
}
func (r *Repository) ConsumeRecoveryCode(ctx context.Context, id string, generation uint32, hash string, at time.Time) error {
	result, err := r.db.ExecContext(ctx, "UPDATE admin_recovery_codes SET used_at=? WHERE user_id=? AND generation=? AND code_hash=? AND used_at IS NULL", at, id, generation, hash)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected != 1 {
		return adminauth.ErrRecoveryCodeUsed
	}
	return nil
}
func (r *Repository) ReplaceRecoveryCodes(ctx context.Context, id string, expected uint64, generation uint32, codes []adminauth.RecoveryCode, at time.Time) (adminauth.MFACredential, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return adminauth.MFACredential{}, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE admin_mfa_credentials SET recovery_generation=?,version=version+1,updated_at=? WHERE user_id=? AND version=?", generation, at, id, expected)
	if err != nil {
		return adminauth.MFACredential{}, err
	}
	affected, _ := result.RowsAffected()
	if affected != 1 {
		return adminauth.MFACredential{}, adminauth.ErrMFAConflict
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM admin_recovery_codes WHERE user_id=?", id); err != nil {
		return adminauth.MFACredential{}, err
	}
	if err = insertCodes(ctx, tx, codes); err != nil {
		return adminauth.MFACredential{}, err
	}
	if err = tx.Commit(); err != nil {
		return adminauth.MFACredential{}, err
	}
	return r.ByUserID(ctx, id)
}
func insertCodes(ctx context.Context, tx *sql.Tx, codes []adminauth.RecoveryCode) error {
	for _, code := range codes {
		if _, err := tx.ExecContext(ctx, "INSERT INTO admin_recovery_codes(id,user_id,generation,code_hash,used_at,created_at) VALUES(?,?,?,?,?,?)", code.ID, code.UserID, code.Generation, code.CodeHash, code.UsedAt, code.CreatedAt); err != nil {
			return err
		}
	}
	return nil
}

type rowScanner interface{ Scan(...any) error }

func scanCredential(row rowScanner) (adminauth.MFACredential, error) {
	var value adminauth.MFACredential
	var step sql.NullInt64
	var enabled sql.NullTime
	err := row.Scan(&value.UserID, &value.Status, &value.SecretEnvelope, &value.SecretKEKVersion, &value.SecretFingerprint, &step, &value.RecoveryGeneration, &value.Version, &enabled, &value.CreatedAt, &value.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return adminauth.MFACredential{}, adminauth.ErrMFANotConfigured
	}
	if err != nil {
		return adminauth.MFACredential{}, err
	}
	if step.Valid {
		value.LastAcceptedTimestep = &step.Int64
	}
	if enabled.Valid {
		value.EnabledAt = &enabled.Time
	}
	return value, nil
}
