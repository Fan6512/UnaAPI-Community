package mysqlrepo

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache"
)

func TestLockedWalletSnapshotFailureAndCommit(t *testing.T) {
	query := regexp.QuoteMeta(`SELECT id,user_id,CAST(balance+promo_balance AS CHAR),CAST(freeze_balance AS CHAR),version FROM wallets WHERE user_id=? FOR SHARE`)
	for _, phase := range []string{"query", "callback", "commit", "success"} {
		t.Run(phase, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			failure := errors.New("synthetic " + phase)
			mock.ExpectBegin()
			if phase == "query" {
				mock.ExpectQuery(query).WithArgs("user").WillReturnError(failure)
				mock.ExpectRollback()
			} else {
				mock.ExpectQuery(query).WithArgs("user").WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "balance", "freeze_balance", "version"}).AddRow("wallet", "user", "2.0000", "0.0000", 3))
				if phase == "callback" {
					mock.ExpectRollback()
				} else if phase == "commit" {
					mock.ExpectCommit().WillReturnError(failure)
				} else {
					mock.ExpectCommit()
				}
			}
			called := false
			err = New(db).WithWalletSnapshot(context.Background(), "user", func(ctx context.Context, s walletcache.Snapshot) error {
				called = true
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 5*time.Second {
					t.Fatal("lock context must be bounded")
				}
				if s.Version != 3 || s.Balance != "2.0000" {
					t.Fatal("wrong authoritative snapshot")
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
				t.Fatalf("failure lost: %v", err)
			}
			if phase == "query" && called {
				t.Fatal("callback after failed read")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
