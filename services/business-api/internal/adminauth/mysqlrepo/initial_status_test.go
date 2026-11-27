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

const initialStatusQuery = `SELECT id,status,provisioning_status,gateway_state_version FROM users WHERE id=?`
const initialStatusInsert = `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,created_at) VALUES(?,'user',?,'user.status.changed',?,'pending',0,?,?)`

type initialStatusPayload usercache.Snapshot

func (want initialStatusPayload) Match(value driver.Value) bool {
	payload, ok := value.([]byte)
	if !ok {
		return false
	}
	var got usercache.Snapshot
	return json.Unmarshal(payload, &got) == nil && got == usercache.Snapshot(want)
}

func expectInitialStatus(mock sqlmock.Sqlmock, id string, at time.Time, version uint64) {
	mock.ExpectQuery(regexp.QuoteMeta(initialStatusQuery)).WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status", "provisioning_status", "gateway_state_version"}).AddRow(id, "active", "ready", version))
	mock.ExpectExec(regexp.QuoteMeta(initialStatusInsert)).WithArgs(sqlmock.AnyArg(), id, initialStatusPayload{id, "active", "ready", version}, at, at).
		WillReturnResult(sqlmock.NewResult(1, 1))
}

func TestAdminInitialStatusIsAtomic(t *testing.T) {
	at := time.Date(2026, 10, 15, 1, 2, 3, 0, time.UTC)
	failure := errors.New("initial status failed")
	for _, bootstrap := range []bool{false, true} {
		for _, stage := range []string{"success", "snapshot read", "invalid snapshot", "outbox insert", "commit"} {
			name := "settings/"
			if bootstrap {
				name = "bootstrap/"
			}
			t.Run(name+stage, func(t *testing.T) {
				repository, mock := newMockRepository(t)
				mock.ExpectBegin()
				if bootstrap {
					mock.ExpectQuery(regexp.QuoteMeta(bootstrapSelect)).WillReturnRows(sqlmock.NewRows([]string{"id", "email", "token_version", "must_change_password"}))
				}
				mock.ExpectExec("INSERT INTO users").WillReturnResult(sqlmock.NewResult(1, 1))
				mock.ExpectExec("INSERT INTO wallets").WillReturnResult(sqlmock.NewResult(1, 1))
				query := mock.ExpectQuery(regexp.QuoteMeta(initialStatusQuery)).WithArgs("admin-1")
				if stage == "snapshot read" {
					query.WillReturnError(failure)
				} else {
					version := 23
					if stage == "invalid snapshot" {
						version = 0
					}
					query.WillReturnRows(sqlmock.NewRows([]string{"id", "status", "provisioning_status", "gateway_state_version"}).AddRow("admin-1", "active", "ready", version))
				}
				if stage != "snapshot read" && stage != "invalid snapshot" {
					insert := mock.ExpectExec(regexp.QuoteMeta(initialStatusInsert)).WithArgs(sqlmock.AnyArg(), "admin-1", initialStatusPayload{"admin-1", "active", "ready", 23}, at, at)
					if stage == "outbox insert" {
						insert.WillReturnError(failure)
					} else {
						insert.WillReturnResult(sqlmock.NewResult(1, 1))
						if !bootstrap {
							mock.ExpectExec("INSERT INTO audit_logs").WillReturnResult(sqlmock.NewResult(1, 1))
						}
					}
				}
				if stage == "success" {
					mock.ExpectCommit()
					if !bootstrap {
						mock.ExpectQuery("SELECT .* FROM users u LEFT JOIN admin_mfa_credentials").WithArgs("admin-1").WillReturnRows(sqlmock.NewRows([]string{"id", "email", "role", "status", "token_version", "must_change_password", "mfa_status", "mfa_version", "created_at"}).AddRow("admin-1", "owner@una.test", "admin", "active", 1, true, "disabled", 0, at))
					}
				} else if stage == "commit" {
					mock.ExpectCommit().WillReturnError(failure)
				} else {
					mock.ExpectRollback()
				}
				var err error
				if bootstrap {
					_, err = repository.BootstrapAdmin(context.Background(), "admin-1", "owner@una.test", "hash", false, at)
				} else {
					_, err = repository.CreateAdminAccount(context.Background(), adminauth.CreateAdminCommand{ID: "admin-1", Email: "owner@una.test", PasswordHash: "hash", Role: "admin", At: at})
				}
				if stage == "success" && err != nil || stage == "invalid snapshot" && !errors.Is(err, usercache.ErrInvalidSnapshot) || stage != "success" && stage != "invalid snapshot" && !errors.Is(err, failure) {
					t.Fatalf("%s: %v", stage, err)
				}
				if err := mock.ExpectationsWereMet(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
