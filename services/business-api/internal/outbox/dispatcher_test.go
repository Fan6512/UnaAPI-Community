package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testRecord(id, eventType string, at time.Time) MemoryRecord {
	return MemoryRecord{Event: Event{ID: id, EventType: eventType, Payload: json.RawMessage(`{}`), CreatedAt: at}, Status: "pending", AvailableAt: at}
}

func TestDispatcherRetriesThenCompletes(t *testing.T) {
	at := time.Date(2026, 7, 12, 1, 0, 0, 0, time.UTC)
	store := NewMemoryStore(testRecord("event-1", "wallet.balance.changed", at))
	var calls atomic.Int64
	dispatcher := &Dispatcher{Store: store, WorkerID: "worker-a", Handlers: map[string]Handler{"wallet.balance.changed": HandlerFunc(func(context.Context, Event) error {
		if calls.Add(1) == 1 {
			return errors.New("redis unavailable")
		}
		return nil
	})}, BaseBackoff: time.Second, Now: func() time.Time { return at }}
	if count, err := dispatcher.ProcessOnce(context.Background()); err != nil || count != 1 {
		t.Fatalf("first process count=%d err=%v", count, err)
	}
	record, _ := store.Record("event-1")
	if record.Status != "retry" || record.Attempts != 1 || !record.AvailableAt.Equal(at.Add(time.Second)) {
		t.Fatalf("unexpected retry record: %s", describeRecord(record))
	}
	at = at.Add(time.Second)
	if count, err := dispatcher.ProcessOnce(context.Background()); err != nil || count != 1 {
		t.Fatalf("second process count=%d err=%v", count, err)
	}
	record, _ = store.Record("event-1")
	if record.Status != "completed" || record.Attempts != 2 {
		t.Fatalf("unexpected completed record: %s", describeRecord(record))
	}
}

func TestDispatcherExactEventIDLeavesOtherEventsPending(t *testing.T) {
	at := time.Date(2026, 10, 13, 1, 0, 0, 0, time.UTC)
	store := NewMemoryStore(testRecord("other", "billing.channel_mirror.requested", at), testRecord("target", "billing.channel_mirror.requested", at))
	dispatcher := &Dispatcher{Store: store, EventID: "target", WorkerID: "once", BatchSize: 1, Handlers: map[string]Handler{"billing.channel_mirror.requested": HandlerFunc(func(context.Context, Event) error { return nil })}, Now: func() time.Time { return at }}
	if count, err := dispatcher.ProcessOnce(context.Background()); err != nil || count != 1 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	target, _ := store.Record("target")
	other, _ := store.Record("other")
	if target.Status != "completed" || target.Attempts != 1 || other.Status != "pending" || other.Attempts != 0 {
		t.Fatalf("target=%s other=%s", describeRecord(target), describeRecord(other))
	}
}

func TestDispatcherDeadLettersAfterMaximumAttempts(t *testing.T) {
	at := time.Date(2026, 7, 12, 1, 0, 0, 0, time.UTC)
	record := testRecord("event-1", "wallet.balance.changed", at)
	record.Attempts = 2
	store := NewMemoryStore(record)
	dispatcher := &Dispatcher{Store: store, WorkerID: "worker-a", MaxAttempts: 3, Handlers: map[string]Handler{"wallet.balance.changed": HandlerFunc(func(context.Context, Event) error { return errors.New("invalid payload") })}, Now: func() time.Time { return at }}
	_, _ = dispatcher.ProcessOnce(context.Background())
	got, _ := store.Record("event-1")
	if got.Status != "dead_letter" || got.Attempts != 3 || got.LastError != "invalid payload" {
		t.Fatalf("unexpected dead letter: %s", describeRecord(got))
	}
}

func TestDispatcherDeferredEventDoesNotConsumeAttempts(t *testing.T) {
	at := time.Date(2026, 7, 12, 1, 0, 0, 0, time.UTC)
	record := testRecord("event-1", "api_key.revoke", at)
	record.Attempts = 7
	store := NewMemoryStore(record)
	dispatcher := &Dispatcher{Store: store, WorkerID: "worker-a", MaxAttempts: 8, Handlers: map[string]Handler{"api_key.revoke": HandlerFunc(func(context.Context, Event) error {
		return errors.Join(ErrDeferred, errors.New("provision is not terminal"))
	})}, BaseBackoff: time.Second, Now: func() time.Time { return at }}
	if _, err := dispatcher.ProcessOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := store.Record("event-1")
	if got.Status != "retry" || got.Attempts != 7 || !got.AvailableAt.After(at) {
		t.Fatalf("unexpected deferred record: %s", describeRecord(got))
	}
}

func TestDispatcherReclaimsExpiredLockAndLeavesOtherTypesAlone(t *testing.T) {
	at := time.Date(2026, 7, 12, 1, 0, 0, 0, time.UTC)
	stale := testRecord("stale", "wallet.balance.changed", at.Add(-time.Minute))
	stale.Status = "processing"
	stale.LockedBy = "crashed"
	stale.LockedAt = at.Add(-time.Minute)
	unrelated := testRecord("user-event", "user.registered", at)
	store := NewMemoryStore(stale, unrelated)
	dispatcher := &Dispatcher{Store: store, WorkerID: "worker-b", LockTimeout: 30 * time.Second, Handlers: map[string]Handler{"wallet.balance.changed": HandlerFunc(func(context.Context, Event) error { return nil })}, Now: func() time.Time { return at }}
	count, err := dispatcher.ProcessOnce(context.Background())
	if err != nil || count != 1 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	got, _ := store.Record("stale")
	if got.Status != "completed" || got.Attempts != 1 {
		t.Fatalf("stale event not recovered: %s", describeRecord(got))
	}
	other, _ := store.Record("user-event")
	if other.Status != "pending" {
		t.Fatalf("unhandled event was touched: %s", describeRecord(other))
	}
}

func TestMultipleWorkersClaimEachEventOnce(t *testing.T) {
	at := time.Date(2026, 7, 12, 1, 0, 0, 0, time.UTC)
	records := make([]MemoryRecord, 100)
	for i := range records {
		records[i] = testRecord(fmt.Sprintf("event-%03d", i), "wallet.balance.changed", at.Add(time.Duration(i)*time.Millisecond))
	}
	store := NewMemoryStore(records...)
	seen := map[string]int{}
	var mu sync.Mutex
	handler := HandlerFunc(func(_ context.Context, event Event) error { mu.Lock(); seen[event.ID]++; mu.Unlock(); return nil })
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			d := &Dispatcher{Store: store, WorkerID: fmt.Sprintf("worker-%d", worker), BatchSize: 7, Handlers: map[string]Handler{"wallet.balance.changed": handler}, Now: func() time.Time { return at.Add(time.Hour) }}
			for {
				count, err := d.ProcessOnce(context.Background())
				if err != nil {
					t.Errorf("worker error: %v", err)
					return
				}
				if count == 0 {
					return
				}
			}
		}(i)
	}
	wg.Wait()
	if len(seen) != 100 {
		t.Fatalf("processed %d events", len(seen))
	}
	for id, count := range seen {
		if count != 1 {
			t.Fatalf("event %s processed %d times", id, count)
		}
	}
}

// 批量领取后，后续事件在执行前必须重新确认租约；租约已过期的事件绝不能启动 Handler。
func TestDispatcherSkipsHandlersAfterLeaseExpiresDuringBatch(t *testing.T) {
	at := time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC)
	records := make([]MemoryRecord, 3)
	for i := range records {
		records[i] = testRecord(fmt.Sprintf("event-%d", i+1), "wallet.balance.changed", at)
		records[i].CreatedAt = at.Add(time.Duration(i) * time.Millisecond)
	}
	store := NewMemoryStore(records...)
	clock := at
	var firstCalls, otherCalls atomic.Int64
	dispatcher := &Dispatcher{Store: store, WorkerID: "worker-a", BatchSize: 3, LockTimeout: testLockTimeout, Handlers: map[string]Handler{"wallet.balance.changed": HandlerFunc(func(_ context.Context, event Event) error {
		if event.ID != "event-1" {
			otherCalls.Add(1)
			return nil
		}
		firstCalls.Add(1)
		clock = clock.Add(testLockTimeout + time.Second) // 第一个 Handler 用尽整批租约
		return nil
	})}, Now: func() time.Time { return clock }}
	count, err := dispatcher.ProcessOnce(context.Background())
	if firstCalls.Load() != 1 {
		t.Fatalf("first handler calls=%d, want 1", firstCalls.Load())
	}
	if otherCalls.Load() != 0 {
		t.Fatalf("handlers for expired leases ran %d times, want 0", otherCalls.Load())
	}
	if count != 1 {
		t.Fatalf("processed count=%d, want 1", count)
	}
	if !errors.Is(err, ErrLockLost) {
		t.Fatalf("expected lock lost after handler exhausted the lease, got %v", err)
	}
	for _, id := range []string{"event-2", "event-3"} {
		record, _ := store.Record(id)
		if record.Status != "processing" || record.Attempts != 1 {
			t.Fatalf("%s must stay untouched for later takeover: %s", id, describeRecord(record))
		}
	}
	if record, _ := store.Record("event-1"); record.Status != "processing" {
		t.Fatalf("event-1 must not be confirmed with an expired lease: %s", describeRecord(record))
	}
}

// Handler 返回 nil 但执行预算已耗尽时，必须按超时失败处理，并用独立 ACK 窗口记录失败。
func TestDispatcherHandlerTimeoutIsNotConfirmed(t *testing.T) {
	at := time.Now().UTC()
	store := NewMemoryStore(testRecord("event-1", "wallet.balance.changed", at))
	deadline := time.Duration(0)
	dispatcher := &Dispatcher{Store: store, WorkerID: "worker-a", LockTimeout: 2 * time.Second, BaseBackoff: time.Second, Handlers: map[string]Handler{"wallet.balance.changed": HandlerFunc(func(ctx context.Context, _ Event) error {
		if until, ok := ctx.Deadline(); ok {
			deadline = time.Until(until)
		}
		<-ctx.Done() // 忽略取消并声称成功
		return nil
	})}}
	if _, err := dispatcher.ProcessOnce(context.Background()); err != nil {
		t.Fatalf("independent ack window failed: %v", err)
	}
	if deadline <= 0 || deadline > time.Second {
		t.Fatalf("handler deadline %v is not inside the 2s lease budget", deadline)
	}
	record, _ := store.Record("event-1")
	if record.Status != "retry" {
		t.Fatalf("timed out handler must not complete the event: %s", describeRecord(record))
	}
	if !record.ProcessedAt.IsZero() {
		t.Fatalf("timed out handler produced processed_at: %v", record.ProcessedAt)
	}
	if record.LastError == "" || !strings.Contains(record.LastError, "lease budget") {
		t.Fatalf("unexpected last_error: %q", record.LastError)
	}
}

// Renew 返回数据库错误时不得执行 Handler，也不得在状态未知时写 Fail。
func TestDispatcherRenewErrorSkipsHandlerWithoutFailing(t *testing.T) {
	at := time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC)
	store := &renewFailStore{
		claimed:  []ClaimedEvent{{Event: Event{ID: "event-1", EventType: "wallet.balance.changed", Payload: json.RawMessage(`{}`)}, ClaimToken: "0123456789abcdef0123456789abcdef"}},
		renewErr: errors.New("mysql unavailable"),
	}
	var calls atomic.Int64
	dispatcher := &Dispatcher{Store: store, WorkerID: "worker-a", LockTimeout: testLockTimeout, Handlers: map[string]Handler{"wallet.balance.changed": HandlerFunc(func(context.Context, Event) error {
		calls.Add(1)
		return nil
	})}, Now: func() time.Time { return at }}
	count, err := dispatcher.ProcessOnce(context.Background())
	if calls.Load() != 0 {
		t.Fatalf("handler ran %d times without a lease", calls.Load())
	}
	if count != 0 {
		t.Fatalf("processed count=%d, want 0", count)
	}
	if err == nil || !strings.Contains(err.Error(), "mysql unavailable") {
		t.Fatalf("expected observable renew error, got %v", err)
	}
	if errors.Is(err, ErrLockLost) {
		t.Fatalf("database error must not be reported as lock lost: %v", err)
	}
	if store.completed != 0 || store.failed != 0 {
		t.Fatalf("unexpected ack after renew error: completed=%d failed=%d", store.completed, store.failed)
	}
}

// 父 Context 取消后不得启动新的 Handler。
func TestDispatcherStopsStartingHandlersAfterParentCancel(t *testing.T) {
	at := time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC)
	records := make([]MemoryRecord, 2)
	for i := range records {
		records[i] = testRecord(fmt.Sprintf("event-%d", i+1), "wallet.balance.changed", at)
		records[i].CreatedAt = at.Add(time.Duration(i) * time.Millisecond)
	}
	store := NewMemoryStore(records...)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int64
	dispatcher := &Dispatcher{Store: store, WorkerID: "worker-a", BatchSize: 2, LockTimeout: testLockTimeout, Handlers: map[string]Handler{"wallet.balance.changed": HandlerFunc(func(context.Context, Event) error {
		if calls.Add(1) == 1 {
			cancel()
		}
		return nil
	})}, Now: func() time.Time { return at }}
	if _, err := dispatcher.ProcessOnce(ctx); err != nil {
		t.Fatalf("process error: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("handlers started after cancel: %d", calls.Load())
	}
	if record, _ := store.Record("event-2"); record.Status != "processing" {
		t.Fatalf("second event must wait for lease takeover: %s", describeRecord(record))
	}
}

type renewFailStore struct {
	claimed           []ClaimedEvent
	renewErr          error
	completed, failed int
}

func (s *renewFailStore) Claim(context.Context, ClaimRequest) ([]ClaimedEvent, error) {
	return s.claimed, nil
}
func (s *renewFailStore) Renew(context.Context, Lease) error { return s.renewErr }
func (s *renewFailStore) Complete(context.Context, Lease) error {
	s.completed++
	return nil
}
func (s *renewFailStore) Fail(context.Context, Failure) error {
	s.failed++
	return nil
}

// cancelParentOnAckStore cancels the parent at the ACK boundary and rejects
// an ACK context that inherited that cancellation.
type cancelParentOnAckStore struct {
	inner        *MemoryStore
	cancel       context.CancelFunc
	ackErr       error
	ackDeadline  time.Time
}

func (s *cancelParentOnAckStore) Claim(ctx context.Context, request ClaimRequest) ([]ClaimedEvent, error) {
	return s.inner.Claim(ctx, request)
}

func (s *cancelParentOnAckStore) Renew(ctx context.Context, lease Lease) error {
	return s.inner.Renew(ctx, lease)
}

func (s *cancelParentOnAckStore) checkAckContext(ctx context.Context) error {
	s.cancel()
	s.ackErr = ctx.Err()
	s.ackDeadline, _ = ctx.Deadline()
	if s.ackErr != nil {
		return s.ackErr
	}
	return nil
}

func (s *cancelParentOnAckStore) Complete(ctx context.Context, lease Lease) error {
	if err := s.checkAckContext(ctx); err != nil {
		return err
	}
	return s.inner.Complete(ctx, lease)
}

func (s *cancelParentOnAckStore) Fail(ctx context.Context, failure Failure) error {
	if err := s.checkAckContext(ctx); err != nil {
		return err
	}
	return s.inner.Fail(ctx, failure)
}

func TestDispatcherAckSurvivesParentCancel(t *testing.T) {
	tests := []struct {
		name       string
		handler    func(context.CancelFunc) Handler
		wantStatus string
	}{
		{
			name: "complete after parent is cancelled at ACK boundary",
			handler: func(context.CancelFunc) Handler {
				return HandlerFunc(func(context.Context, Event) error { return nil })
			},
			wantStatus: "completed",
		},
		{
			name: "fail after parent is cancelled during handler",
			handler: func(cancel context.CancelFunc) Handler {
				return HandlerFunc(func(context.Context, Event) error {
					cancel()
					return errors.New("upstream unavailable")
				})
			},
			wantStatus: "retry",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			at := time.Now().UTC()
			inner := NewMemoryStore(testRecord("event-1", "wallet.balance.changed", at))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			store := &cancelParentOnAckStore{inner: inner, cancel: cancel}
			dispatcher := &Dispatcher{
				Store:       store,
				WorkerID:    "worker-a",
				LockTimeout: 20 * time.Second,
				Handlers: map[string]Handler{
					"wallet.balance.changed": tt.handler(cancel),
				},
				Now: func() time.Time { return at },
			}

			count, err := dispatcher.ProcessOnce(ctx)
			if err != nil {
				t.Fatalf("process error: %v", err)
			}
			if count != 1 {
				t.Fatalf("processed count=%d, want 1", count)
			}
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("parent context error=%v, want context.Canceled", ctx.Err())
			}
			if store.ackErr != nil {
				t.Fatalf("ACK context inherited parent cancellation: %v", store.ackErr)
			}
			remaining := time.Until(store.ackDeadline)
			if remaining <= 0 || remaining > ackBudget {
				t.Fatalf("ACK deadline remaining=%s, want >0 and <=%s", remaining, ackBudget)
			}
			record, ok := inner.Record("event-1")
			if !ok || record.Status != tt.wantStatus {
				t.Fatalf("record status=%q, want %q; record=%s", record.Status, tt.wantStatus, describeRecord(record))
			}
			if tt.wantStatus == "retry" && record.LastError != "upstream unavailable" {
				t.Fatalf("last_error=%q, want upstream unavailable", record.LastError)
			}
		})
	}
}
