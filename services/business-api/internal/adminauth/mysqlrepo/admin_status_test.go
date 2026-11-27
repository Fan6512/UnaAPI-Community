package mysqlrepo

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
)

type statusPayload struct{}

func (statusPayload) Match(value driver.Value) bool {
	b, ok := value.([]byte)
	if !ok {
		return false
	}
	var s usercache.Snapshot
	return json.Unmarshal(b, &s) == nil && s == (usercache.Snapshot{UserID: "target", Status: "suspended", ProvisioningStatus: "ready", Version: 42})
}

func TestAdminStatusTransactionFailuresAndNoop(t *testing.T) {
	for _, phase := range []string{"update", "snapshot", "outbox", "audit", "commit", "success", "same-status", "role-only"} {
		t.Run(phase, func(t *testing.T) {
			repo, mock := newMockRepository(t)
			at := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
			failure := errors.New("synthetic " + phase)
			columns := []string{"id", "email", "role", "status", "token_version", "must_change_password", "mfa_status", "mfa_version", "created_at"}
			account := func(role, status string, token int) *sqlmock.Rows {
				return sqlmock.NewRows(columns).AddRow("target", "target@example.invalid", role, status, token, false, "disabled", 0, at)
			}
			mock.ExpectBegin()
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT ` + adminSettingsColumns + ` FROM users u LEFT JOIN admin_mfa_credentials m ON m.user_id=u.id WHERE u.id=? AND u.role IN ('viewer','admin') FOR UPDATE`)).WithArgs("target").WillReturnRows(account("viewer", "active", 7))
			changed := phase != "same-status" && phase != "role-only"
			role, status := "viewer", "suspended"
			if !changed {
				status = "active"
			}
			if phase == "role-only" {
				role = "admin"
			}
			update := `UPDATE users SET role=?,status=?,token_version=token_version+1,updated_at=? WHERE id=? AND token_version=?`
			if changed {
				update = `UPDATE users SET role=?,status=?,token_version=token_version+1,gateway_state_version=gateway_state_version+1,updated_at=? WHERE id=? AND token_version=?`
			}
			u := mock.ExpectExec(regexp.QuoteMeta(update)).WithArgs(role, status, at, "target", int64(7))
			if phase == "update" {
				u.WillReturnError(failure)
			} else {
				u.WillReturnResult(sqlmock.NewResult(0, 1))
			}
			if phase != "update" && changed {
				q := mock.ExpectQuery(regexp.QuoteMeta(`SELECT status,provisioning_status,gateway_state_version FROM users WHERE id=?`)).WithArgs("target")
				if phase == "snapshot" {
					q.WillReturnError(failure)
				} else {
					q.WillReturnRows(sqlmock.NewRows([]string{"status", "provisioning_status", "gateway_state_version"}).AddRow("suspended", "ready", 42))
				}
				if phase != "snapshot" {
					e := mock.ExpectExec("INSERT INTO outbox_events").WithArgs(sqlmock.AnyArg(), "target", statusPayload{}, at, at)
					if phase == "outbox" {
						e.WillReturnError(failure)
					} else {
						e.WillReturnResult(sqlmock.NewResult(0, 1))
					}
				}
			}
			if phase != "update" && phase != "snapshot" && phase != "outbox" {
				a := mock.ExpectExec("INSERT INTO audit_logs")
				if phase == "audit" {
					a.WillReturnError(failure)
				} else {
					a.WillReturnResult(sqlmock.NewResult(1, 1))
				}
			}
			success := phase == "success" || !changed
			if success || phase == "commit" {
				c := mock.ExpectCommit()
				if phase == "commit" {
					c.WillReturnError(failure)
				} else {
					mock.ExpectQuery(regexp.QuoteMeta(`SELECT ` + adminSettingsColumns + ` FROM users u LEFT JOIN admin_mfa_credentials m ON m.user_id=u.id WHERE u.id=? AND u.role IN ('viewer','admin')`)).WithArgs("target").WillReturnRows(account(role, status, 8))
				}
			} else {
				mock.ExpectRollback()
			}
			command := adminauth.MutateAdminCommand{ID: "target", Status: status, ExpectedTokenVersion: 7, Actor: adminauth.SettingsActor{UserID: "actor", Role: "admin"}, At: at}
			if phase == "role-only" {
				command.Role, command.Status = role, ""
			}
			_, err := repo.MutateAdminAccount(context.Background(), command)
			if success {
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, failure) {
				t.Fatalf("failure not propagated: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
