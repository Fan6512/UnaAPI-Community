package mysqlrepo

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
)

func TestGetProvisionOutboxStatusReadsExecutionOwner(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("SELECT status FROM outbox_events").WithArgs("key-1", apikey.EventProvisionRequested).
		WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("completed"))
	status, err := New(db).GetProvisionOutboxStatus(context.Background(), "key-1")
	if err != nil || status != "completed" {
		t.Fatalf("status=%q err=%v", status, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSaveExternalIDForRevocationUsesStatusAndOperationCAS(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 14, 9, 0, 0, 0, time.UTC)
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE api_keys SET newapi_token_id=?,updated_at=? WHERE id=? AND provision_operation_id=? AND status='revocation_pending' AND (newapi_token_id IS NULL OR newapi_token_id=?)`)).
		WithArgs("42", at, "key-1", "operation-1", "42").WillReturnResult(sqlmock.NewResult(0, 1))
	if err := New(db).SaveExternalIDForRevocation(context.Background(), "key-1", "operation-1", "42", at); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMarkRecoveryExpiredWritesStateAndRevokeOutboxAtomically(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 14, 9, 0, 0, 0, time.UTC)
	key := pendingKey(at)
	event := apikey.OutboxEvent{
		ID: "55555555555555555555555555555555", Type: apikey.EventRevokeRequested,
		ContractVersion: apikey.RevokeContractVersion, APIKeyID: key.ID, CreatedAt: at,
	}
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + columns + " FROM api_keys WHERE id=? FOR UPDATE")).
		WithArgs(key.ID).WillReturnRows(asyncAPIKeyRows(key))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE api_keys SET status='revocation_pending',delivery_status='expired',newapi_token_id=?,last_error_code=?,last_error=?,updated_at=? WHERE id=?`)).
		WithArgs("42", RecoveryExpiredErrorCode, "NewAPI recovery window expired", at, key.ID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM outbox_events").
		WithArgs(key.ID, apikey.EventRevokeRequested).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(regexp.QuoteMeta(insertOutboxSQL)).WithArgs(
		event.ID, event.APIKeyID, event.Type, revokePayload{apiKeyID: key.ID}, at, at,
	).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err = New(db).MarkRecoveryExpiredWithOutbox(context.Background(), key.ID, key.ProvisionOperationID, "42", event, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMarkRevokedRequiresRevocationPendingCAS(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 14, 9, 0, 0, 0, time.UTC)
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE api_keys SET status='revoked',delivery_status='expired',revoked_at=?,last_error_code=NULL,last_error=NULL,updated_at=? WHERE id=? AND status='revocation_pending'`)).
		WithArgs(at, at, "key-1").WillReturnResult(sqlmock.NewResult(0, 1))
	if err := New(db).MarkRevoked(context.Background(), "key-1", at); err != nil {
		t.Fatal(err)
	}
}
