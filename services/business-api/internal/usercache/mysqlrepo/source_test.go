package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
)

func TestLockedUserSnapshot(t *testing.T) {
	query := regexp.QuoteMeta(`SELECT id,status,provisioning_status,gateway_state_version FROM users WHERE id=? FOR SHARE`)
	for _, phase := range []string{"missing", "query", "callback", "commit", "success"} {
		t.Run(phase, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			failure := errors.New("synthetic " + phase)
			if phase == "missing" {
				failure = sql.ErrNoRows
			}
			mock.ExpectBegin()
			if phase == "query" || phase == "missing" {
				mock.ExpectQuery(query).WithArgs("user").WillReturnError(failure)
				mock.ExpectRollback()
			} else {
				mock.ExpectQuery(query).WithArgs("user").WillReturnRows(sqlmock.NewRows([]string{"id", "status", "provisioning_status", "gateway_state_version"}).AddRow("user", "suspended", "ready", 3))
				if phase == "callback" {
					mock.ExpectRollback()
				} else if phase == "commit" {
					mock.ExpectCommit().WillReturnError(failure)
				} else {
					mock.ExpectCommit()
				}
			}
			called := false
			err = New(db).WithUserSnapshot(context.Background(), "user", func(ctx context.Context, s usercache.Snapshot) error {
				called = true
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 5*time.Second {
					t.Fatal("unbounded lock context")
				}
				if s.Status != "suspended" || s.Version != 3 {
					t.Fatal("wrong authority")
				}
				if phase == "callback" {
					return failure
				}
				return nil
			})
			if phase == "success" {
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, failure) {
				t.Fatalf("error lost: %v", err)
			}
			if (phase == "missing" || phase == "query") && called {
				t.Fatal("callback despite failed authority")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
