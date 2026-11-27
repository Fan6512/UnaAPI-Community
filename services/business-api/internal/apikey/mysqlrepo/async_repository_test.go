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
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

type provisionPayload struct {
	apiKeyID    string
	operationID string
}

func (m provisionPayload) Match(value driver.Value) bool {
	var raw []byte
	switch value := value.(type) {
	case []byte:
		raw = value
	case string:
		raw = []byte(value)
	default:
		return false
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil || len(payload) != 3 {
		return false
	}
	return payload["contract_version"] == apikey.ProvisionContractVersion &&
		payload["api_key_id"] == m.apiKeyID && payload["operation_id"] == m.operationID
}

type revokePayload struct{ apiKeyID string }

func (m revokePayload) Match(value driver.Value) bool {
	var raw []byte
	switch value := value.(type) {
	case []byte:
		raw = value
	case string:
		raw = []byte(value)
	default:
		return false
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil || len(payload) != 2 {
		return false
	}
	return payload["contract_version"] == apikey.RevokeContractVersion && payload["api_key_id"] == m.apiKeyID
}

func pendingKey(at time.Time) apikey.APIKey {
	return apikey.APIKey{
		ID:                   "11111111111111111111111111111111",
		UserID:               "22222222222222222222222222222222",
		Name:                 "default",
		ProvisionOperationID: "33333333333333333333333333333333",
		Status:               apikey.StatusPending,
		DeliveryStatus:       apikey.DeliveryNotReady,
		CreatedAt:            at,
		UpdatedAt:            at,
	}
}

func provisionEvent(at time.Time, key apikey.APIKey) apikey.OutboxEvent {
	return apikey.OutboxEvent{
		ID:              "44444444444444444444444444444444",
		Type:            apikey.EventProvisionRequested,
		ContractVersion: apikey.ProvisionContractVersion,
		APIKeyID:        key.ID,
		OperationID:     key.ProvisionOperationID,
		CreatedAt:       at,
	}
}

func expectPendingInsert(mock sqlmock.Sqlmock, key apikey.APIKey) *sqlmock.ExpectedExec {
	return mock.ExpectExec(regexp.QuoteMeta(insertPendingSQL)).WithArgs(
		key.ID, key.UserID, key.Name, key.ProvisionOperationID,
		key.Status, key.DeliveryStatus, key.CreatedAt, key.UpdatedAt,
	)
}

func expectProvisionOutboxInsert(mock sqlmock.Sqlmock, event apikey.OutboxEvent) *sqlmock.ExpectedExec {
	return mock.ExpectExec(regexp.QuoteMeta(insertOutboxSQL)).WithArgs(
		event.ID, event.APIKeyID, event.Type,
		provisionPayload{apiKeyID: event.APIKeyID, operationID: event.OperationID},
		event.CreatedAt, event.CreatedAt,
	)
}

func TestCreatePendingWithOutboxCommitsAtomicIntent(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 13, 16, 0, 0, 0, time.UTC)
	key := pendingKey(at)
	event := provisionEvent(at, key)
	mock.ExpectBegin()
	expectPendingInsert(mock, key).WillReturnResult(sqlmock.NewResult(1, 1))
	expectProvisionOutboxInsert(mock, event).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	if err := New(db).CreatePendingWithOutbox(context.Background(), key, event); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCreatePendingWithOutboxRollsBackBothFailureDirections(t *testing.T) {
	tests := []struct {
		name       string
		keyFailure bool
	}{
		{name: "key insert", keyFailure: true},
		{name: "outbox insert"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			at := time.Date(2026, 7, 13, 16, 0, 0, 0, time.UTC)
			key := pendingKey(at)
			event := provisionEvent(at, key)
			mock.ExpectBegin()
			if test.keyFailure {
				expectPendingInsert(mock, key).WillReturnError(errors.New("key unavailable"))
			} else {
				expectPendingInsert(mock, key).WillReturnResult(sqlmock.NewResult(1, 1))
				expectProvisionOutboxInsert(mock, event).WillReturnError(errors.New("outbox unavailable"))
			}
			mock.ExpectRollback()
			if err := New(db).CreatePendingWithOutbox(context.Background(), key, event); err == nil {
				t.Fatal("expected transaction failure")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCreatePendingWithOutboxMapsDuplicateOperationToConflict(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 13, 16, 0, 0, 0, time.UTC)
	key := pendingKey(at)
	mock.ExpectBegin()
	expectPendingInsert(mock, key).WillReturnError(&mysqlDriver.MySQLError{Number: 1062, Message: "Duplicate entry for key 'uk_api_keys_provision_operation'"})
	mock.ExpectRollback()
	err = New(db).CreatePendingWithOutbox(context.Background(), key, provisionEvent(at, key))
	if !errors.Is(err, apikey.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
}

func TestGetByIDAndUserIDKeepsOwnershipInSQL(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 13, 16, 0, 0, 0, time.UTC)
	key := pendingKey(at)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT "+columns+" FROM api_keys WHERE id=? AND user_id=?")).
		WithArgs(key.ID, key.UserID).WillReturnRows(asyncAPIKeyRows(key))
	loaded, err := New(db).GetByIDAndUserID(context.Background(), key.ID, key.UserID)
	if err != nil || loaded.ProvisionOperationID != key.ProvisionOperationID {
		t.Fatalf("unexpected key: %+v %v", loaded, err)
	}
}

func TestMarkDeliveryReadyAndActiveRequiresPendingOperationCAS(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 13, 16, 0, 0, 0, time.UTC)
	expires := at.Add(15 * time.Minute)
	activation := apikey.Activation{
		APIKeyID: "11111111111111111111111111111111", OperationID: "33333333333333333333333333333333",
		KeyPrefix: "sk-una-abcde", KeySuffix: "12345678", KeyHashSecure: "bcrypt", KeyHashLookup: "lookup", HMACVersion: "v1",
		NewAPITokenID: "42", NewAPITokenName: "default", DeliveryExpiresAt: expires, UpdatedAt: at,
	}
	mock.ExpectExec(regexp.QuoteMeta(markDeliveryReadyAndActiveSQL)).WithArgs(
		activation.KeyPrefix, activation.KeySuffix, activation.KeyHashSecure, activation.KeyHashLookup,
		activation.HMACVersion, activation.NewAPITokenID, activation.NewAPITokenName,
		activation.DeliveryExpiresAt, activation.UpdatedAt, activation.APIKeyID, activation.OperationID,
	).WillReturnResult(sqlmock.NewResult(0, 0))
	if err := New(db).MarkDeliveryReadyAndActive(context.Background(), activation); !errors.Is(err, apikey.ErrConflict) {
		t.Fatalf("expected CAS conflict, got %v", err)
	}
}

func TestCompareAndConsumeDeliveryHasSingleWinner(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 13, 16, 0, 0, 0, time.UTC)
	for _, affected := range []int64{1, 0} {
		mock.ExpectExec(regexp.QuoteMeta(compareAndConsumeDeliverySQL)).WithArgs(at, at, "key-1", "user-a", at).
			WillReturnResult(sqlmock.NewResult(0, affected))
		won, err := New(db).CompareAndConsumeDelivery(context.Background(), "user-a", "key-1", at)
		if err != nil || won != (affected == 1) {
			t.Fatalf("unexpected CAS result: won=%v err=%v", won, err)
		}
	}
}

func TestProvisionPayloadMatcherRejectsSecretFields(t *testing.T) {
	matcher := provisionPayload{apiKeyID: "key", operationID: "operation"}
	if matcher.Match([]byte(`{"contract_version":"api-key-provision.v1","api_key_id":"key","operation_id":"operation","raw_key":"secret"}`)) {
		t.Fatal("payload matcher accepted raw key")
	}
}

func TestGetOperationProjectsOutboxRetryState(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 13, 16, 0, 0, 0, time.UTC)
	key := pendingKey(at)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT "+columns+" FROM api_keys WHERE id=? AND user_id=?")).
		WithArgs(key.ID, key.UserID).WillReturnRows(asyncAPIKeyRows(key))
	mock.ExpectQuery("SELECT status FROM outbox_events").WithArgs(key.ID, apikey.EventProvisionRequested).
		WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("retry"))
	operation, err := New(db).GetOperationByIDAndUserID(context.Background(), key.ID, key.UserID)
	if err != nil || operation.OperationStatus != apikey.OperationRetryWait {
		t.Fatalf("unexpected operation: %+v %v", operation, err)
	}
}

func TestRequestRevocationWritesStateAndOutboxAtomically(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 13, 16, 0, 0, 0, time.UTC)
	key := pendingKey(at)
	key.Status = apikey.StatusActive
	key.DeliveryStatus = apikey.DeliveryReady
	event := apikey.OutboxEvent{
		ID: "55555555555555555555555555555555", Type: apikey.EventRevokeRequested,
		ContractVersion: apikey.RevokeContractVersion, APIKeyID: key.ID, CreatedAt: at,
	}
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT "+columns+" FROM api_keys WHERE id=? AND user_id=? FOR UPDATE")).
		WithArgs(key.ID, key.UserID).WillReturnRows(asyncAPIKeyRows(key))
	mock.ExpectExec("UPDATE api_keys SET status='revocation_pending'").WithArgs(at, key.ID, key.UserID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM outbox_events").WithArgs(key.ID, event.Type).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(regexp.QuoteMeta(insertOutboxSQL)).WithArgs(
		event.ID, event.APIKeyID, event.Type, revokePayload{apiKeyID: key.ID}, event.CreatedAt, event.CreatedAt,
	).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	updated, err := New(db).RequestRevocationWithOutbox(context.Background(), key.UserID, key.ID, event, at)
	if err != nil || updated.Status != apikey.StatusRevocationPending || updated.DeliveryStatus != apikey.DeliveryExpired {
		t.Fatalf("unexpected revocation: %+v %v", updated, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRequestRecoveryMergesExistingNonTerminalEvent(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 13, 16, 0, 0, 0, time.UTC)
	expires := at.Add(15 * time.Minute)
	key := pendingKey(at)
	key.Status = apikey.StatusActive
	key.DeliveryStatus = apikey.DeliveryReady
	key.DeliveryExpiresAt = &expires
	event := apikey.OutboxEvent{
		ID: "66666666666666666666666666666666", Type: apikey.EventRecoveryRequested,
		ContractVersion: apikey.ProvisionContractVersion, APIKeyID: key.ID,
		OperationID: key.ProvisionOperationID, CreatedAt: at,
	}
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT "+columns+" FROM api_keys WHERE id=? AND user_id=? FOR UPDATE")).
		WithArgs(key.ID, key.UserID).WillReturnRows(asyncAPIKeyRows(key))
	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM outbox_events").WithArgs(key.ID, event.Type).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectCommit()
	inserted, err := New(db).RequestRecoveryWithOutbox(context.Background(), key.UserID, key.ID, event, at)
	if err != nil || inserted {
		t.Fatalf("expected merged recovery event, inserted=%v err=%v", inserted, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
