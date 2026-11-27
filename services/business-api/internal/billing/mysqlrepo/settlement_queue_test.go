package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

func TestSettlementQueueFiltersUserCursorAfterRanking(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	query := "WITH ranked AS (SELECT " + logColumns + ",ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY created_at ASC,id ASC) AS user_rank FROM request_logs WHERE is_billed=FALSE) SELECT " + logColumns + " FROM ranked WHERE user_rank=1 AND user_id>? ORDER BY user_id ASC LIMIT ?"
	mock.ExpectQuery(regexp.QuoteMeta(query)).WithArgs("a", 2).WillReturnRows(storedLogRow("bad", "source", "invalid", time.Now().UTC()))
	rows, err := New(db).ListUnbilled(context.Background(), 2, "a")
	if err != nil || len(rows) != 1 || rows[0].ID != "bad" || rows[0].UserID != "user-a" || !errors.Is(rows[0].SettlementError, billing.ErrValidation) {
		t.Fatalf("row error lost identity: %+v %v", rows, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSettlementQueueRetainsNegativeCostForValidation(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("WITH ranked").WithArgs(2).WillReturnRows(storedLogRow("negative", "source", "-0.100000", time.Now().UTC()))
	rows, err := New(db).ListUnbilled(context.Background(), 2)
	if err != nil || len(rows) != 1 || rows[0].ID != "negative" || rows[0].Cost != -100000 || rows[0].SettlementError != nil || !errors.Is(rows[0].Validate(), billing.ErrValidation) {
		t.Fatalf("negative cost lost or accepted: %+v %v", rows, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSettlementQueueDoesNotConvertDatabaseFailureToFactError(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("WITH ranked").WithArgs(2).WillReturnRows(storedLogRow("log", "source", "0.100000", time.Now().UTC()).RowError(0, sql.ErrConnDone))
	rows, err := New(db).ListUnbilled(context.Background(), 2)
	if !errors.Is(err, sql.ErrConnDone) || len(rows) != 0 {
		t.Fatalf("DB failure skipped: %+v %v", rows, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
