package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
)

const (
	bootstrapSelect        = "SELECT id,email,token_version,must_change_password FROM users WHERE role='admin' AND status='active' ORDER BY created_at FOR UPDATE"
	bootstrapInsert        = "INSERT INTO users(id,email,password_hash,role,status,provisioning_status,token_version,must_change_password,email_verified_at,created_at,updated_at) VALUES(?,?,?,'admin','active','ready',1,TRUE,?,?,?)"
	bootstrapMFASelect     = "SELECT user_id FROM admin_mfa_credentials WHERE user_id=? AND status IN ('pending','active') LIMIT 1 FOR UPDATE"
	bootstrapDeleteCodes   = "DELETE FROM admin_recovery_codes WHERE user_id=?"
	bootstrapDeleteMFA     = "DELETE FROM admin_mfa_credentials WHERE user_id=?"
	bootstrapUpdateLegacy  = "UPDATE users SET password_hash=?,must_change_password=TRUE,password_changed_at=NULL,token_version=token_version+1,updated_at=? WHERE id=? AND token_version=? AND must_change_password=FALSE"
	bootstrapAdoptionAudit = "INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,outcome,resource_version,before_json,after_json,created_at) VALUES(NULL,'system','admin.bootstrap.adopt_legacy','admin_account',?,'一次性接管遗留管理员','succeeded',?,JSON_OBJECT('token_version',?,'must_change_password',FALSE),JSON_OBJECT('token_version',?,'must_change_password',TRUE),?)"
	recoverySelect         = "SELECT id,role,status,token_version FROM users WHERE email=? FOR UPDATE"
	recoveryDeleteCodes    = "DELETE FROM admin_recovery_codes WHERE user_id=?"
	recoveryDeleteMFA      = "DELETE FROM admin_mfa_credentials WHERE user_id=?"
	recoveryUpdate         = "UPDATE users SET password_hash=?,token_version=token_version+1,must_change_password=TRUE,password_changed_at=NULL,updated_at=? WHERE id=? AND token_version=?"
	recoveryAudit          = "INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,outcome,resource_version,before_json,after_json,created_at) VALUES(NULL,'system','admin.offline_recovery','admin_account',?,'受限离线管理员恢复','succeeded',?,JSON_OBJECT('token_version',?,'mfa','configured','recovery_codes','present'),JSON_OBJECT('token_version',?,'mfa','removed','recovery_codes','removed'),?)"
)

func newMockRepository(t *testing.T) (*Repository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return New(db), mock
}

func TestBootstrapAdminCreatesOrAdoptsOnlyOneAdministrator(t *testing.T) {
	at := time.Date(2026, 7, 21, 0, 10, 0, 0, time.UTC)

	t.Run("create first administrator", func(t *testing.T) {
		repository, mock := newMockRepository(t)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(bootstrapSelect)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "email", "token_version", "must_change_password"}))
		mock.ExpectExec(regexp.QuoteMeta(bootstrapInsert)).
			WithArgs("admin-1", "owner@una.test", "hash", at, at, at).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(regexp.QuoteMeta("INSERT INTO wallets (id, user_id, balance, freeze_balance, version, updated_at) VALUES (?, ?, 0.0000, 0.0000, 1, ?)")).WithArgs("admin-1", "admin-1", at).WillReturnResult(sqlmock.NewResult(1, 1))
		expectInitialStatus(mock, "admin-1", at, 17)
		mock.ExpectCommit()

		outcome, err := repository.BootstrapAdmin(context.Background(), "admin-1", "owner@una.test", "hash", false, at)
		if err != nil || outcome != BootstrapCreated {
			t.Fatalf("bootstrap first administrator: outcome=%s err=%v", outcome, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("completed bootstrap is idempotent", func(t *testing.T) {
		repository, mock := newMockRepository(t)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(bootstrapSelect)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "email", "token_version", "must_change_password"}).AddRow("admin-1", "owner@una.test", 2, true))
		mock.ExpectCommit()

		outcome, err := repository.BootstrapAdmin(context.Background(), "unused", "OWNER@una.test", "new-hash", true, at)
		if err != nil || outcome != BootstrapUnchanged {
			t.Fatalf("idempotent bootstrap: outcome=%s err=%v", outcome, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("different active administrator is rejected", func(t *testing.T) {
		repository, mock := newMockRepository(t)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(bootstrapSelect)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "email", "token_version", "must_change_password"}).AddRow("admin-1", "owner@una.test", 1, false))
		mock.ExpectRollback()

		outcome, err := repository.BootstrapAdmin(context.Background(), "admin-2", "second@una.test", "hash", true, at)
		if outcome != "" || !errors.Is(err, adminauth.ErrAdminAlreadyBootstrapped) {
			t.Fatalf("second administrator: outcome=%s err=%v", outcome, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("adopt unique legacy administrator", func(t *testing.T) {
		repository, mock := newMockRepository(t)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(bootstrapSelect)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "email", "token_version", "must_change_password"}).AddRow("admin-1", "owner@una.test", 1, false))
		mock.ExpectQuery(regexp.QuoteMeta(bootstrapMFASelect)).WithArgs("admin-1").WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(regexp.QuoteMeta(bootstrapDeleteCodes)).WithArgs("admin-1").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(regexp.QuoteMeta(bootstrapDeleteMFA)).WithArgs("admin-1").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(regexp.QuoteMeta(bootstrapUpdateLegacy)).
			WithArgs("new-hash", at, "admin-1", uint32(1)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(bootstrapAdoptionAudit)).
			WithArgs("admin-1", uint32(2), uint32(1), uint32(2), at).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		outcome, err := repository.BootstrapAdmin(context.Background(), "unused", "OWNER@una.test", "new-hash", true, at)
		if err != nil || outcome != BootstrapAdopted {
			t.Fatalf("adopt legacy administrator: outcome=%s err=%v", outcome, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("active MFA prevents legacy adoption", func(t *testing.T) {
		repository, mock := newMockRepository(t)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(bootstrapSelect)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "email", "token_version", "must_change_password"}).AddRow("admin-1", "owner@una.test", 1, false))
		mock.ExpectQuery(regexp.QuoteMeta(bootstrapMFASelect)).WithArgs("admin-1").
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow("admin-1"))
		mock.ExpectRollback()

		outcome, err := repository.BootstrapAdmin(context.Background(), "unused", "owner@una.test", "new-hash", true, at)
		if outcome != "" || !errors.Is(err, adminauth.ErrAdminAlreadyBootstrapped) {
			t.Fatalf("active MFA adoption: outcome=%s err=%v", outcome, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("multiple active administrators prevent adoption", func(t *testing.T) {
		repository, mock := newMockRepository(t)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(bootstrapSelect)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "email", "token_version", "must_change_password"}).
				AddRow("admin-1", "owner@una.test", 1, false).
				AddRow("admin-2", "second@una.test", 1, false))
		mock.ExpectRollback()

		outcome, err := repository.BootstrapAdmin(context.Background(), "unused", "owner@una.test", "new-hash", true, at)
		if outcome != "" || !errors.Is(err, adminauth.ErrAdminAlreadyBootstrapped) {
			t.Fatalf("multiple administrator adoption: outcome=%s err=%v", outcome, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestRecoverAdminAtomicallyRevokesActiveMFA(t *testing.T) {
	at := time.Date(2026, 8, 8, 8, 30, 0, 0, time.UTC)
	command := adminauth.RecoverAdminCommand{Email: "admin@unaapi.com", PasswordHash: "bcrypt-hash", At: at}
	sensitiveReason := "可能包含认证材料的恢复说明"
	for _, secretField := range []string{"password", "secret", "code_hash"} {
		if strings.Contains(recoveryAudit, secretField) {
			t.Fatalf("recovery audit must not record %s", secretField)
		}
	}
	if strings.Contains(recoveryAudit, sensitiveReason) {
		t.Fatal("recovery audit must not record the command reason")
	}

	t.Run("active administrator is recovered without recording secrets", func(t *testing.T) {
		repository, mock := newMockRepository(t)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(recoverySelect)).WithArgs(command.Email).
			WillReturnRows(sqlmock.NewRows([]string{"id", "role", "status", "token_version"}).AddRow("admin-1", "admin", "active", int64(6)))
		mock.ExpectExec(regexp.QuoteMeta(recoveryDeleteCodes)).WithArgs("admin-1").WillReturnResult(sqlmock.NewResult(0, 8))
		mock.ExpectExec(regexp.QuoteMeta(recoveryDeleteMFA)).WithArgs("admin-1").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(recoveryUpdate)).WithArgs(command.PasswordHash, at, "admin-1", int64(6)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(recoveryAudit)).WithArgs("admin-1", int64(7), int64(6), int64(7), at).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		value, err := repository.RecoverAdmin(context.Background(), command)
		if err != nil || value.AccountID != "admin-1" || value.Outcome != adminauth.RecoveryOutcomeRecovered {
			t.Fatalf("recover administrator: value=%+v err=%v", value, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("missing account is rejected before mutation", func(t *testing.T) {
		repository, mock := newMockRepository(t)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(recoverySelect)).WithArgs(command.Email).WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		_, err := repository.RecoverAdmin(context.Background(), command)
		if !errors.Is(err, adminauth.ErrAdminRecoveryNotFound) {
			t.Fatalf("missing recovery target: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	for _, target := range []struct{ name, role, status string }{
		{name: "non-admin", role: "operator", status: "active"},
		{name: "suspended", role: "admin", status: "suspended"},
	} {
		t.Run(target.name+" target is rejected before mutation", func(t *testing.T) {
			repository, mock := newMockRepository(t)
			mock.ExpectBegin()
			mock.ExpectQuery(regexp.QuoteMeta(recoverySelect)).WithArgs(command.Email).
				WillReturnRows(sqlmock.NewRows([]string{"id", "role", "status", "token_version"}).AddRow("admin-1", target.role, target.status, int64(6)))
			mock.ExpectRollback()

			_, err := repository.RecoverAdmin(context.Background(), command)
			if !errors.Is(err, adminauth.ErrAdminRecoveryForbidden) {
				t.Fatalf("%s recovery target: %v", target.name, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}

	t.Run("token version conflict rolls back revoked materials", func(t *testing.T) {
		repository, mock := newMockRepository(t)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(recoverySelect)).WithArgs(command.Email).
			WillReturnRows(sqlmock.NewRows([]string{"id", "role", "status", "token_version"}).AddRow("admin-1", "admin", "active", int64(6)))
		mock.ExpectExec(regexp.QuoteMeta(recoveryDeleteCodes)).WithArgs("admin-1").WillReturnResult(sqlmock.NewResult(0, 8))
		mock.ExpectExec(regexp.QuoteMeta(recoveryDeleteMFA)).WithArgs("admin-1").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(recoveryUpdate)).WithArgs(command.PasswordHash, at, "admin-1", int64(6)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectRollback()

		_, err := repository.RecoverAdmin(context.Background(), command)
		if !errors.Is(err, adminauth.ErrAdminRecoveryConflict) {
			t.Fatalf("recovery conflict: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestMFAOptimisticAndReplayGuardsFailClosed(t *testing.T) {
	at := time.Date(2026, 7, 20, 15, 1, 0, 0, time.UTC)

	t.Run("activation requires pending credential version", func(t *testing.T) {
		repository, mock := newMockRepository(t)
		query := "UPDATE admin_mfa_credentials SET status='active',last_accepted_timestep=?,enabled_at=?,version=version+1,updated_at=? WHERE user_id=? AND version=? AND status='pending'"
		mock.ExpectExec(regexp.QuoteMeta(query)).
			WithArgs(int64(100), at, at, "admin-1", uint64(3)).
			WillReturnResult(sqlmock.NewResult(0, 0))

		_, err := repository.Activate(context.Background(), "admin-1", 3, 100, at)
		if !errors.Is(err, adminauth.ErrMFAConflict) {
			t.Fatalf("activation conflict: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("accepted timestep must advance atomically", func(t *testing.T) {
		repository, mock := newMockRepository(t)
		query := "UPDATE admin_mfa_credentials SET last_accepted_timestep=?,version=version+1,updated_at=? WHERE user_id=? AND version=? AND status='active' AND (last_accepted_timestep IS NULL OR last_accepted_timestep < ?)"
		mock.ExpectExec(regexp.QuoteMeta(query)).
			WithArgs(int64(101), at, "admin-1", uint64(4), int64(101)).
			WillReturnResult(sqlmock.NewResult(0, 0))

		_, err := repository.AcceptTimestep(context.Background(), "admin-1", 4, 101, at)
		if !errors.Is(err, adminauth.ErrMFAConflict) {
			t.Fatalf("timestep conflict: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("recovery code is consumed once", func(t *testing.T) {
		repository, mock := newMockRepository(t)
		query := "UPDATE admin_recovery_codes SET used_at=? WHERE user_id=? AND generation=? AND code_hash=? AND used_at IS NULL"
		mock.ExpectExec(regexp.QuoteMeta(query)).
			WithArgs(at, "admin-1", uint32(2), "code-hash").
			WillReturnResult(sqlmock.NewResult(0, 0))

		err := repository.ConsumeRecoveryCode(context.Background(), "admin-1", 2, "code-hash", at)
		if !errors.Is(err, adminauth.ErrRecoveryCodeUsed) {
			t.Fatalf("recovery code reuse: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestReplaceRecoveryCodesRollsBackAsOneTransaction(t *testing.T) {
	repository, mock := newMockRepository(t)
	at := time.Date(2026, 7, 20, 15, 2, 0, 0, time.UTC)
	code := adminauth.RecoveryCode{ID: "code-1", UserID: "admin-1", Generation: 2, CodeHash: "hash", CreatedAt: at}

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE admin_mfa_credentials SET recovery_generation=?,version=version+1,updated_at=? WHERE user_id=? AND version=?")).
		WithArgs(uint32(2), at, "admin-1", uint64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM admin_recovery_codes WHERE user_id=?")).
		WithArgs("admin-1").
		WillReturnResult(sqlmock.NewResult(0, 10))
	insertErr := errors.New("insert recovery code")
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO admin_recovery_codes(id,user_id,generation,code_hash,used_at,created_at) VALUES(?,?,?,?,?,?)")).
		WithArgs(code.ID, code.UserID, code.Generation, code.CodeHash, code.UsedAt, code.CreatedAt).
		WillReturnError(insertErr)
	mock.ExpectRollback()

	_, err := repository.ReplaceRecoveryCodes(context.Background(), "admin-1", 7, 2, []adminauth.RecoveryCode{code}, at)
	if !errors.Is(err, insertErr) {
		t.Fatalf("replace recovery codes: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAdminCreationRollsBackWhenWalletCreationFails(t *testing.T) {
	at := time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)
	walletErr := errors.New("wallet insert failed")
	for _, bootstrap := range []bool{true, false} {
		t.Run(map[bool]string{true: "bootstrap", false: "settings"}[bootstrap], func(t *testing.T) {
			repository, mock := newMockRepository(t)
			mock.ExpectBegin()
			if bootstrap {
				mock.ExpectQuery(regexp.QuoteMeta(bootstrapSelect)).WillReturnRows(sqlmock.NewRows([]string{"id", "email", "token_version", "must_change_password"}))
			}
			mock.ExpectExec("INSERT INTO users").WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectExec(regexp.QuoteMeta("INSERT INTO wallets (id, user_id, balance, freeze_balance, version, updated_at) VALUES (?, ?, 0.0000, 0.0000, 1, ?)")).WithArgs("admin-1", "admin-1", at).WillReturnError(walletErr)
			mock.ExpectRollback()
			var err error
			if bootstrap {
				_, err = repository.BootstrapAdmin(context.Background(), "admin-1", "owner@una.test", "hash", false, at)
			} else {
				_, err = repository.CreateAdminAccount(context.Background(), adminauth.CreateAdminCommand{ID: "admin-1", Email: "owner@una.test", PasswordHash: "hash", Role: "admin", At: at})
			}
			if !errors.Is(err, walletErr) {
				t.Fatalf("expected wallet error, got %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
