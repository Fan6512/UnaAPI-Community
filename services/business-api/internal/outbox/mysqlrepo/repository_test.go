package mysqlrepo

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
)

const (
	claimSQL       = "SELECT id,aggregate_type,aggregate_id,event_type,payload,attempts,created_at\nFROM outbox_events\nWHERE event_type IN (?) AND ((status IN ('pending','retry') AND available_at<=?) OR (status='processing' AND locked_at<=?))\nORDER BY created_at,id\nLIMIT ? FOR UPDATE SKIP LOCKED"
	claimUpdateSQL = "UPDATE outbox_events SET status='processing',attempts=attempts+1,locked_at=?,locked_by=?,last_error=NULL WHERE id=?"
	renewSQL       = "UPDATE outbox_events SET locked_at=GREATEST(?,locked_at + INTERVAL 1 SECOND) WHERE id=? AND status='processing' AND locked_by=? AND locked_at>?"
	completeSQL    = "UPDATE outbox_events SET status='completed',processed_at=?,locked_at=NULL,locked_by=NULL,last_error=NULL WHERE id=? AND status='processing' AND locked_by=? AND locked_at>?"
	deadLetterSQL  = "UPDATE outbox_events SET status='dead_letter',processed_at=?,locked_at=NULL,locked_by=NULL,last_error=? WHERE id=? AND status='processing' AND locked_by=? AND locked_at>?"
	deferredSQL    = "UPDATE outbox_events SET status='retry',attempts=CASE WHEN attempts>0 THEN attempts-1 ELSE 0 END,available_at=?,locked_at=NULL,locked_by=NULL,last_error=? WHERE id=? AND status='processing' AND locked_by=? AND locked_at>?"
	retrySQL       = "UPDATE outbox_events SET status='retry',available_at=?,locked_at=NULL,locked_by=NULL,last_error=? WHERE id=? AND status='processing' AND locked_by=? AND locked_at>?"
)

// capturedToken 是 sqlmock 参数匹配器：把实际写入的 ClaimToken 记录下来供断言。
type capturedToken struct{ value string }

func (c *capturedToken) Match(value driver.Value) bool {
	token, ok := value.(string)
	if !ok || len(token) != 32 {
		return false
	}
	c.value = token
	return true
}

func isHex32(value string) bool {
	return regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(value)
}

// describeClaimed 只报告事件 ID 与 Token 格式：ClaimedEvent 的 %+v 会直接展开 ClaimToken。
func describeClaimed(claimed []outbox.ClaimedEvent) string {
	ids := make([]string, 0, len(claimed))
	for _, item := range claimed {
		ids = append(ids, fmt.Sprintf("%s(hex32=%t)", item.Event.ID, isHex32(item.ClaimToken)))
	}
	return fmt.Sprintf("count=%d events=%v", len(claimed), ids)
}

func TestClaimLocksSelectedEventsAndIncrementsAttempts(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	at := time.Date(2026, 7, 12, 1, 0, 0, 0, time.UTC)
	token := &capturedToken{}
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(claimSQL)).
		WithArgs("wallet.balance.changed", at, at.Add(-time.Minute), 10).
		WillReturnRows(sqlmock.NewRows([]string{"id", "aggregate_type", "aggregate_id", "event_type", "payload", "attempts", "created_at"}).AddRow("event-1", "wallet", "wallet-1", "wallet.balance.changed", []byte(`{}`), 1, at))
	mock.ExpectExec(regexp.QuoteMeta(claimUpdateSQL)).WithArgs(at, token, "event-1").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	claimed, err := repo.Claim(context.Background(), outbox.ClaimRequest{EventTypes: []string{"wallet.balance.changed"}, WorkerID: "worker", Limit: 10, LockBefore: at.Add(-time.Minute), Now: at})
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].Event.Attempts != 2 {
		t.Fatalf("unexpected events: %s", describeClaimed(claimed))
	}
	if !isHex32(claimed[0].ClaimToken) || claimed[0].ClaimToken != token.value {
		t.Fatal("returned claim token does not match the persisted locked_by value")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestClaimGeneratesDistinctTokenPerEvent(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 11, 13, 2, 0, 0, 0, time.UTC)
	first := &capturedToken{}
	second := &capturedToken{}
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(claimSQL)).
		WithArgs("wallet.balance.changed", at, at.Add(-30*time.Second), 2).
		WillReturnRows(sqlmock.NewRows([]string{"id", "aggregate_type", "aggregate_id", "event_type", "payload", "attempts", "created_at"}).
			AddRow("event-1", "wallet", "wallet-1", "wallet.balance.changed", []byte(`{}`), 0, at).
			AddRow("event-2", "wallet", "wallet-1", "wallet.balance.changed", []byte(`{}`), 0, at))
	mock.ExpectExec(regexp.QuoteMeta(claimUpdateSQL)).WithArgs(at, first, "event-1").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(claimUpdateSQL)).WithArgs(at, second, "event-2").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	claimed, err := New(db).Claim(context.Background(), outbox.ClaimRequest{EventTypes: []string{"wallet.balance.changed"}, WorkerID: "worker", Limit: 2, LockBefore: at.Add(-30 * time.Second), Now: at})
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 2 {
		t.Fatalf("claimed %d events", len(claimed))
	}
	if first.value == second.value || claimed[0].ClaimToken == claimed[1].ClaimToken {
		t.Fatal("each claimed event must receive its own claim token")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestClaimRollsBackWhenLockIsContended(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 11, 13, 2, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(claimSQL)).
		WithArgs("wallet.balance.changed", at, at.Add(-30*time.Second), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "aggregate_type", "aggregate_id", "event_type", "payload", "attempts", "created_at"}).
			AddRow("event-1", "wallet", "wallet-1", "wallet.balance.changed", []byte(`{}`), 0, at))
	mock.ExpectExec(regexp.QuoteMeta(claimUpdateSQL)).WithArgs(at, &capturedToken{}, "event-1").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()
	if _, err := New(db).Claim(context.Background(), outbox.ClaimRequest{EventTypes: []string{"wallet.balance.changed"}, WorkerID: "worker", Limit: 1, LockBefore: at.Add(-30 * time.Second), Now: at}); !errors.Is(err, ErrLockLost) {
		t.Fatalf("expected lock lost, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestClaimExactEventIDKeepsTypeAndStatusPredicates(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 10, 13, 1, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	query := regexp.QuoteMeta("SELECT id,aggregate_type,aggregate_id,event_type,payload,attempts,created_at\nFROM outbox_events\nWHERE event_type IN (?) AND id=? AND ((status IN ('pending','retry') AND available_at<=?) OR (status='processing' AND locked_at<=?))\nORDER BY created_at,id\nLIMIT ? FOR UPDATE SKIP LOCKED")
	mock.ExpectQuery(query).WithArgs("billing.channel_mirror.requested", "target", at, at.Add(-time.Minute), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "aggregate_type", "aggregate_id", "event_type", "payload", "attempts", "created_at"}))
	mock.ExpectCommit()
	claimed, err := New(db).Claim(context.Background(), outbox.ClaimRequest{
		EventTypes: []string{"billing.channel_mirror.requested"}, EventID: "target", WorkerID: "once", Limit: 1,
		LockBefore: at.Add(-time.Minute), Now: at,
	})
	if err != nil || len(claimed) != 0 {
		t.Fatalf("events=%v err=%v", claimed, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRenewRequiresTokenAndUnexpiredLease(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 11, 13, 3, 0, 0, 0, time.UTC)
	lease := outbox.Lease{EventID: "event-1", ClaimToken: "0123456789abcdef0123456789abcdef", LockBefore: at.Add(-30 * time.Second), Now: at}
	mock.ExpectExec(regexp.QuoteMeta(renewSQL)).WithArgs(at, "event-1", lease.ClaimToken, lease.LockBefore).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := New(db).Renew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	mock.ExpectExec(regexp.QuoteMeta(renewSQL)).WithArgs(at, "event-1", lease.ClaimToken, lease.LockBefore).WillReturnResult(sqlmock.NewResult(0, 0))
	if err := New(db).Renew(context.Background(), lease); !errors.Is(err, ErrLockLost) {
		t.Fatalf("expected lock lost, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Renew 在同一秒内必须仍产生行变更：GREATEST(?, locked_at + INTERVAL 1 SECOND)
// 让 locked_at 至少前进一秒，避免 RowsAffected=0 被误判为租约丢失。
func TestRenewAdvancesLockedAtWithinSameSecond(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 11, 13, 3, 0, 0, 0, time.UTC)
	lease := outbox.Lease{EventID: "event-1", ClaimToken: "0123456789abcdef0123456789abcdef", LockBefore: at.Add(-30 * time.Second), Now: at}
	mock.ExpectExec(`GREATEST\(\?,locked_at \+ INTERVAL 1 SECOND\)`).WithArgs(at, "event-1", lease.ClaimToken, lease.LockBefore).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := New(db).Renew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRenewDatabaseErrorIsNotReportedAsLockLost(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 11, 13, 3, 0, 0, 0, time.UTC)
	lease := outbox.Lease{EventID: "event-1", ClaimToken: "0123456789abcdef0123456789abcdef", LockBefore: at.Add(-30 * time.Second), Now: at}
	mock.ExpectExec(regexp.QuoteMeta(renewSQL)).WithArgs(at, "event-1", lease.ClaimToken, lease.LockBefore).WillReturnError(errors.New("connection reset"))
	renewErr := New(db).Renew(context.Background(), lease)
	if renewErr == nil || errors.Is(renewErr, ErrLockLost) {
		t.Fatalf("database error must not be classified as lock lost: %v", renewErr)
	}
}

func TestCompleteRequiresTokenAndUnexpiredLease(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	at := time.Now()
	lease := outbox.Lease{EventID: "event-1", ClaimToken: "0123456789abcdef0123456789abcdef", LockBefore: at.Add(-30 * time.Second), Now: at}
	mock.ExpectExec(regexp.QuoteMeta(completeSQL)).WithArgs(at, "event-1", lease.ClaimToken, lease.LockBefore).WillReturnResult(sqlmock.NewResult(0, 0))
	if err := repo.Complete(context.Background(), lease); !errors.Is(err, ErrLockLost) {
		t.Fatalf("expected lock lost, got %v", err)
	}
	mock.ExpectExec(regexp.QuoteMeta(completeSQL)).WithArgs(at, "event-1", lease.ClaimToken, lease.LockBefore).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := repo.Complete(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteDatabaseErrorIsNotReportedAsLockLost(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now()
	lease := outbox.Lease{EventID: "event-1", ClaimToken: "0123456789abcdef0123456789abcdef", LockBefore: at.Add(-30 * time.Second), Now: at}
	mock.ExpectExec(regexp.QuoteMeta(completeSQL)).WithArgs(at, "event-1", lease.ClaimToken, lease.LockBefore).WillReturnError(errors.New("server has gone away"))
	completeErr := New(db).Complete(context.Background(), lease)
	if completeErr == nil || errors.Is(completeErr, ErrLockLost) {
		t.Fatalf("database error must not be classified as lock lost: %v", completeErr)
	}
}

func TestDeferredFailureReturnsToRetryWithoutConsumingAttempt(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC)
	availableAt := at.Add(time.Second)
	lease := outbox.Lease{EventID: "event-1", ClaimToken: "0123456789abcdef0123456789abcdef", LockBefore: at.Add(-30 * time.Second), Now: at}
	mock.ExpectExec(regexp.QuoteMeta(deferredSQL)).
		WithArgs(availableAt, "waiting", "event-1", lease.ClaimToken, lease.LockBefore).WillReturnResult(sqlmock.NewResult(0, 1))
	err = New(db).Fail(context.Background(), outbox.Failure{
		Lease: lease, LastError: "waiting", AvailableAt: availableAt, PreserveAttempts: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRetryFailureCarriesTokenAndLockBefore(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 11, 13, 4, 0, 0, 0, time.UTC)
	availableAt := at.Add(time.Second)
	lease := outbox.Lease{EventID: "event-1", ClaimToken: "0123456789abcdef0123456789abcdef", LockBefore: at.Add(-30 * time.Second), Now: at}
	mock.ExpectExec(regexp.QuoteMeta(retrySQL)).
		WithArgs(availableAt, "boom", "event-1", lease.ClaimToken, lease.LockBefore).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := New(db).Fail(context.Background(), outbox.Failure{Lease: lease, LastError: "boom", AvailableAt: availableAt}); err != nil {
		t.Fatal(err)
	}
	mock.ExpectExec(regexp.QuoteMeta(retrySQL)).
		WithArgs(availableAt, "boom", "event-1", lease.ClaimToken, lease.LockBefore).WillReturnResult(sqlmock.NewResult(0, 0))
	if err := New(db).Fail(context.Background(), outbox.Failure{Lease: lease, LastError: "boom", AvailableAt: availableAt}); !errors.Is(err, ErrLockLost) {
		t.Fatalf("expected lock lost, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDeadLetterFailureCarriesTokenAndLockBefore(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 11, 13, 4, 0, 0, 0, time.UTC)
	lease := outbox.Lease{EventID: "event-1", ClaimToken: "0123456789abcdef0123456789abcdef", LockBefore: at.Add(-30 * time.Second), Now: at}
	mock.ExpectExec(regexp.QuoteMeta(deadLetterSQL)).
		WithArgs(at, "invalid payload", "event-1", lease.ClaimToken, lease.LockBefore).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := New(db).Fail(context.Background(), outbox.Failure{Lease: lease, LastError: "invalid payload", DeadLetter: true}); err != nil {
		t.Fatal(err)
	}
	mock.ExpectExec(regexp.QuoteMeta(deadLetterSQL)).
		WithArgs(at, "invalid payload", "event-1", lease.ClaimToken, lease.LockBefore).WillReturnResult(sqlmock.NewResult(0, 0))
	if err := New(db).Fail(context.Background(), outbox.Failure{Lease: lease, LastError: "invalid payload", DeadLetter: true}); !errors.Is(err, ErrLockLost) {
		t.Fatalf("expected lock lost, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// ClaimedEvent 的失败日志同样只能给出 ID 与 Token 格式。
func TestDescribeClaimedOmitsClaimToken(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	rendered := describeClaimed([]outbox.ClaimedEvent{{Event: outbox.Event{ID: "event-1"}, ClaimToken: token}})
	if strings.Contains(rendered, token) {
		t.Fatalf("diagnostic output leaked the claim token: %s", rendered)
	}
	if !strings.Contains(rendered, "hex32=true") {
		t.Fatalf("diagnostic output lost the token format flag: %s", rendered)
	}
}
