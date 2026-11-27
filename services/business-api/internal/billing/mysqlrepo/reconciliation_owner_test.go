package mysqlrepo

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestReconciliationChecksWalletOwnerEvenWhenAmountAndLogMatch(t *testing.T) {
	for _, owner := range []any{"request-owner", "wrong-owner", nil} {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		mock.ExpectQuery("FROM request_logs rl").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"id", "log", "billed", "cost", "created", "tx", "type", "related", "amount", "user", "wallet_user"}).AddRow("request", "log", true, "0.100000", now, "bill:log", "consume", "request", "-0.1000", "request-owner", owner))
		mock.ExpectQuery("FROM image_api_reservations iar LEFT JOIN transactions f").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"id", "user", "state", "freeze", "sale", "freeze_id", "freeze_type", "freeze_user", "freeze_amount", "resolve_no", "resolve_type", "resolve_user", "related", "resolve_amount"}))
		mock.ExpectQuery("FROM transactions t LEFT JOIN image_api_reservations iar").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"transaction_no", "user", "type"}))
		mock.ExpectQuery("SELECT rl.id,rl.newapi_log_id,iar.request_id FROM request_logs rl JOIN image_api_reservations iar").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"id", "log", "reservation"}))
		mock.ExpectQuery("FROM billing_ingest_hold h").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"id", "log"}))
		mock.ExpectQuery("gross_margin IS NULL").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"id", "log"}))
		mock.ExpectQuery("FROM channel_mappings WHERE").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"id", "model", "desired", "synced"}))
		mock.ExpectQuery("FROM model_pricing m").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"model", "id", "age"}))
		mock.ExpectQuery("SELECT updated_at FROM billing_ingest_state").WithArgs("newapi").WillReturnRows(sqlmock.NewRows([]string{"updated"}).AddRow(now))
		mock.ExpectQuery("FROM image_api_reservations WHERE state IN").WithArgs(now.Add(-time.Minute).UTC(), 100).WillReturnRows(sqlmock.NewRows([]string{"id", "user", "state", "freeze_id", "fork_id", "updated_at"}))
		findings, err := New(db).LocalFindings(context.Background(), now.Add(-time.Minute), 100)
		if err != nil {
			t.Fatal(err)
		}
		want := 0
		if owner != "request-owner" {
			want = 1
		}
		if len(findings) != want || (want == 1 && (findings[0].Code != "wallet_user_mismatch" || findings[0].Severity != "critical")) {
			t.Fatalf("owner=%v findings=%+v", owner, findings)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
}

func TestReconciliationFindsDuplicateReservedImageCharge(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC()
	mock.ExpectQuery("FROM request_logs rl").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"id", "log", "billed", "cost", "created", "tx", "type", "related", "amount", "user", "wallet_user"}).AddRow("request", "fork-log", true, "0.500000", now, "image-resolve:reservation", "consume", "request", "-0.5000", "owner", "owner"))
	mock.ExpectQuery("FROM image_api_reservations iar LEFT JOIN transactions f").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"id", "user", "state", "freeze", "sale", "freeze_id", "freeze_type", "freeze_user", "freeze_amount", "resolve_no", "resolve_type", "resolve_user", "related", "resolve_amount"}))
	mock.ExpectQuery("FROM transactions t LEFT JOIN image_api_reservations iar").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"transaction_no", "user", "type"}))
	mock.ExpectQuery("SELECT rl.id,rl.newapi_log_id,iar.request_id FROM request_logs rl JOIN image_api_reservations iar").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"id", "log", "reservation"}).AddRow("request", "fork-log", "reservation"))
	mock.ExpectQuery("FROM billing_ingest_hold h").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"id", "log"}))
	mock.ExpectQuery("gross_margin IS NULL").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"id", "log"}))
	mock.ExpectQuery("FROM channel_mappings WHERE").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"id", "model", "desired", "synced"}))
	mock.ExpectQuery("FROM model_pricing m").WithArgs(100).WillReturnRows(sqlmock.NewRows([]string{"model", "id", "age"}))
	mock.ExpectQuery("SELECT updated_at FROM billing_ingest_state").WithArgs("newapi").WillReturnRows(sqlmock.NewRows([]string{"updated"}).AddRow(now))
	mock.ExpectQuery("FROM image_api_reservations WHERE state IN").WithArgs(now.Add(-time.Minute).UTC(), 100).WillReturnRows(sqlmock.NewRows([]string{"id", "user", "state", "freeze_id", "fork_id", "updated_at"}))
	findings, err := New(db).LocalFindings(context.Background(), now.Add(-time.Minute), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Code != "duplicate_reserved_image_wallet_charge" || findings[0].Severity != "critical" {
		t.Fatalf("duplicate image debit not reported: %+v", findings)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
