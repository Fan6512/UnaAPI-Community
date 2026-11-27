package mysqlrepo

import (
	"context"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	"regexp"
	"testing"
	"time"
)

func TestRetryQueueFiltersPendingAndLegacyImageBeforeLimit(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id,newapi_log_id,reason_code,redacted_payload,attempt_count,next_retry_at FROM billing_ingest_hold WHERE resolved_at IS NULL AND dead_lettered_at IS NULL AND (`+ordinaryHoldSQL+` OR (`+typedImageHoldSQL+`)) AND (next_retry_at IS NULL OR next_retry_at<=?) ORDER BY created_at ASC,id ASC LIMIT ?`)).WithArgs(now, 1).WillReturnRows(sqlmock.NewRows([]string{"id", "log", "reason", "payload", "attempts", "next"}))
	rows, err := New(db).ListRetryableHolds(context.Background(), now, 1)
	if err != nil || len(rows) != 0 {
		t.Fatalf("%v %v", rows, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPendingReasonNeverMarksRetry(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := New(db).MarkHoldRetry(context.Background(), "pending", ingest.HoldImageContractPending, time.Now(), 1, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
