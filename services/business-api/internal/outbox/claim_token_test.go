package outbox

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

var claimTokenPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// describeClaimToken 只报告格式与长度：测试失败日志同样不得输出 Token 原文。
func describeClaimToken(token string) string {
	return fmt.Sprintf("len=%d hex32=%t", len(token), claimTokenPattern.MatchString(token))
}

// describeRecord 只输出可安全记录的字段。MemoryRecord.LockedBy 保存的是本次领取的
// ClaimToken，绝不能通过 %+v 之类的结构体展开进入测试失败日志。
func describeRecord(record MemoryRecord) string {
	lastError := record.LastError
	if len(lastError) > 60 {
		lastError = lastError[:60] + "..."
	}
	return fmt.Sprintf("id=%s status=%s attempts=%d available_at=%s locked_at_set=%t locked_by_set=%t processed_at_set=%t last_error=%q",
		record.ID, record.Status, record.Attempts, record.AvailableAt.UTC().Format(time.RFC3339),
		!record.LockedAt.IsZero(), record.LockedBy != "", !record.ProcessedAt.IsZero(), lastError)
}

const testLockTimeout = 30 * time.Second

func claimOnce(t *testing.T, store *MemoryStore, worker string, at time.Time) ClaimedEvent {
	t.Helper()
	claimed, err := store.Claim(context.Background(), ClaimRequest{
		EventTypes: []string{"wallet.balance.changed"}, WorkerID: worker, Limit: 10,
		LockBefore: at.Add(-testLockTimeout), Now: at,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 {
		t.Fatalf("claimed %d events", len(claimed))
	}
	return claimed[0]
}

func TestClaimIssuesHexClaimTokenPerEvent(t *testing.T) {
	at := time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC)
	store := NewMemoryStore(testRecord("event-1", "wallet.balance.changed", at), testRecord("event-2", "wallet.balance.changed", at))
	claimed, err := store.Claim(context.Background(), ClaimRequest{
		EventTypes: []string{"wallet.balance.changed"}, WorkerID: "worker", Limit: 10,
		LockBefore: at.Add(-testLockTimeout), Now: at,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 2 {
		t.Fatalf("claimed %d events", len(claimed))
	}
	for _, item := range claimed {
		if !claimTokenPattern.MatchString(item.ClaimToken) {
			t.Fatalf("claim token has unexpected format: %s", describeClaimToken(item.ClaimToken))
		}
		record, _ := store.Record(item.Event.ID)
		if record.LockedBy != item.ClaimToken {
			t.Fatal("locked_by does not store the claim token issued by Claim")
		}
		if record.LockedBy == "worker" {
			t.Fatal("locked_by must hold the claim token, not the worker id")
		}
	}
	if claimed[0].ClaimToken == claimed[1].ClaimToken {
		t.Fatal("events claimed in the same batch received identical claim tokens")
	}
}

func TestReclaimWithSameWorkerIDIssuesNewToken(t *testing.T) {
	at := time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC)
	store := NewMemoryStore(testRecord("event-1", "wallet.balance.changed", at))
	first := claimOnce(t, store, "same-worker", at)
	reclaimAt := at.Add(2 * testLockTimeout)
	second := claimOnce(t, store, "same-worker", reclaimAt)
	if first.ClaimToken == second.ClaimToken {
		t.Fatal("reclaim reused the previous claim token")
	}
	record, _ := store.Record("event-1")
	if record.LockedBy != second.ClaimToken || record.Attempts != 2 {
		t.Fatalf("unexpected record after reclaim: %s", describeRecord(record))
	}
}

// 同一 WorkerID 接管后，旧 Token 的 Complete、普通 Fail、DeadLetter、Deferred 必须全部失败。
func TestPreviousTokenCannotAcknowledgeAfterReclaim(t *testing.T) {
	at := time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC)
	store := NewMemoryStore(testRecord("event-1", "wallet.balance.changed", at))
	first := claimOnce(t, store, "same-worker", at)
	reclaimAt := at.Add(2 * testLockTimeout)
	second := claimOnce(t, store, "same-worker", reclaimAt)
	fresh := func() Lease {
		return Lease{EventID: "event-1", ClaimToken: first.ClaimToken, LockBefore: reclaimAt.Add(-testLockTimeout), Now: reclaimAt}
	}
	if err := store.Complete(context.Background(), fresh()); !errors.Is(err, ErrLockLost) {
		t.Fatalf("stale complete: expected ErrLockLost, got %v", err)
	}
	if err := store.Renew(context.Background(), fresh()); !errors.Is(err, ErrLockLost) {
		t.Fatalf("stale renew: expected ErrLockLost, got %v", err)
	}
	for name, failure := range map[string]Failure{
		"retry":      {Lease: fresh(), LastError: "boom", AvailableAt: reclaimAt.Add(time.Second)},
		"deadletter": {Lease: fresh(), LastError: "boom", DeadLetter: true},
		"deferred":   {Lease: fresh(), LastError: "deferred", AvailableAt: reclaimAt.Add(time.Second), PreserveAttempts: true},
	} {
		if err := store.Fail(context.Background(), failure); !errors.Is(err, ErrLockLost) {
			t.Fatalf("stale %s fail: expected ErrLockLost, got %v", name, err)
		}
	}
	record, _ := store.Record("event-1")
	if record.Status != "processing" || record.LockedBy != second.ClaimToken {
		t.Fatalf("stale acknowledgements changed the record: %s", describeRecord(record))
	}
	if err := store.Complete(context.Background(), Lease{EventID: "event-1", ClaimToken: second.ClaimToken, LockBefore: reclaimAt.Add(-testLockTimeout), Now: reclaimAt}); err != nil {
		t.Fatalf("current token complete: %v", err)
	}
	record, _ = store.Record("event-1")
	if record.Status != "completed" || record.LockedBy != "" {
		t.Fatalf("unexpected record after complete: %s", describeRecord(record))
	}
}

// 租约过期但尚未被任何 Worker 接管时，旧 Token 也必须无法续租或确认。
func TestExpiredLeaseWithoutTakeoverCannotBeRenewedOrCompleted(t *testing.T) {
	at := time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC)
	store := NewMemoryStore(testRecord("event-1", "wallet.balance.changed", at))
	claimed := claimOnce(t, store, "worker", at)
	expiredAt := at.Add(testLockTimeout + time.Second)
	expired := Lease{EventID: "event-1", ClaimToken: claimed.ClaimToken, LockBefore: expiredAt.Add(-testLockTimeout), Now: expiredAt}
	if err := store.Renew(context.Background(), expired); !errors.Is(err, ErrLockLost) {
		t.Fatalf("expired renew: expected ErrLockLost, got %v", err)
	}
	if err := store.Complete(context.Background(), expired); !errors.Is(err, ErrLockLost) {
		t.Fatalf("expired complete: expected ErrLockLost, got %v", err)
	}
	if err := store.Fail(context.Background(), Failure{Lease: expired, LastError: "boom", AvailableAt: expiredAt}); !errors.Is(err, ErrLockLost) {
		t.Fatalf("expired fail: expected ErrLockLost, got %v", err)
	}
	record, _ := store.Record("event-1")
	if record.Status != "processing" || record.Attempts != 1 {
		t.Fatalf("expired lease changed the record: %s", describeRecord(record))
	}
}

// 续租必须让租约有效期实际前进：同一时刻重复续租不能被判成租约丢失。
func TestRenewExtendsLeaseWithinSameInstant(t *testing.T) {
	at := time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC)
	store := NewMemoryStore(testRecord("event-1", "wallet.balance.changed", at))
	claimed := claimOnce(t, store, "worker", at)
	lease := func(now time.Time) Lease {
		return Lease{EventID: "event-1", ClaimToken: claimed.ClaimToken, LockBefore: now.Add(-testLockTimeout), Now: now}
	}
	for i := 0; i < 3; i++ {
		if err := store.Renew(context.Background(), lease(at)); err != nil {
			t.Fatalf("renew %d: %v", i, err)
		}
	}
	record, _ := store.Record("event-1")
	if !record.LockedAt.After(at) {
		t.Fatalf("renew did not advance locked_at: %v", record.LockedAt)
	}
	// 续租后的有效期必须仍然可用：再过 LockTimeout-1s 仍可续租，超过则不行。
	if err := store.Renew(context.Background(), lease(at.Add(testLockTimeout-time.Second))); err != nil {
		t.Fatalf("renew inside extended lease: %v", err)
	}
	if err := store.Complete(context.Background(), Lease{EventID: "event-1", ClaimToken: claimed.ClaimToken, LockBefore: at.Add(2*testLockTimeout - time.Second), Now: at.Add(2 * testLockTimeout)}); !errors.Is(err, ErrLockLost) {
		t.Fatalf("complete beyond lease: expected ErrLockLost, got %v", err)
	}
}

// Token 生成失败时整批领取必须失败，且不能留下部分领取的记录。
func TestClaimTokenFailureLeavesRecordsUntouched(t *testing.T) {
	at := time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC)
	store := NewMemoryStore(testRecord("event-1", "wallet.balance.changed", at), testRecord("event-2", "wallet.balance.changed", at))
	calls := 0
	store.tokens = func() (string, error) {
		calls++
		if calls == 2 {
			return "", errors.New("entropy unavailable")
		}
		return fmt.Sprintf("%032x", calls), nil
	}
	if _, err := store.Claim(context.Background(), ClaimRequest{
		EventTypes: []string{"wallet.balance.changed"}, WorkerID: "worker", Limit: 10,
		LockBefore: at.Add(-testLockTimeout), Now: at,
	}); err == nil {
		t.Fatal("expected claim to fail when token generation fails")
	}
	for _, id := range []string{"event-1", "event-2"} {
		record, _ := store.Record(id)
		if record.Status != "pending" || record.Attempts != 0 || record.LockedBy != "" || !record.LockedAt.IsZero() {
			t.Fatalf("partial claim left %s modified: %s", id, describeRecord(record))
		}
	}
}

func TestConcurrentClaimsGrantSingleLease(t *testing.T) {
	at := time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC)
	store := NewMemoryStore(testRecord("event-1", "wallet.balance.changed", at))
	var mu sync.Mutex
	tokens := make([]string, 0, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			claimed, err := store.Claim(context.Background(), ClaimRequest{
				EventTypes: []string{"wallet.balance.changed"}, WorkerID: fmt.Sprintf("worker-%d", worker), Limit: 1,
				LockBefore: at.Add(-testLockTimeout), Now: at,
			})
			if err != nil {
				t.Errorf("claim error: %v", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, item := range claimed {
				tokens = append(tokens, item.ClaimToken)
			}
		}(i)
	}
	wg.Wait()
	if len(tokens) != 1 {
		t.Fatalf("concurrent claims granted %d leases, want 1", len(tokens))
	}
	record, _ := store.Record("event-1")
	if record.LockedBy != tokens[0] || record.Attempts != 1 {
		t.Fatalf("unexpected record after concurrent claims: %s", describeRecord(record))
	}
}

func TestClaimTokenFromCryptoRand(t *testing.T) {
	seen := map[string]struct{}{}
	for i := 0; i < 64; i++ {
		token, err := NewClaimToken()
		if err != nil {
			t.Fatal(err)
		}
		if !claimTokenPattern.MatchString(token) {
			t.Fatalf("claim token has unexpected format: %s", describeClaimToken(token))
		}
		if _, duplicate := seen[token]; duplicate {
			t.Fatalf("duplicate claim token generated on iteration %d", i)
		}
		seen[token] = struct{}{}
	}
}

// 测试失败日志只允许出现格式与存在性标记，不得出现 Token 原文。
func TestDescribeRecordOmitsClaimToken(t *testing.T) {
	at := time.Date(2026, 11, 13, 7, 0, 0, 0, time.UTC)
	const token = "0123456789abcdef0123456789abcdef"
	record := MemoryRecord{
		Event:       Event{ID: "event-1", EventType: "wallet.balance.changed", CreatedAt: at},
		Status:      "processing",
		AvailableAt: at,
		LockedAt:    at,
		LockedBy:    token,
		LastError:   "handler failed",
	}
	rendered := describeRecord(record) + " " + describeClaimToken(token)
	if strings.Contains(rendered, token) {
		t.Fatalf("diagnostic output leaked the claim token: %s", rendered)
	}
	if !strings.Contains(rendered, "locked_by_set=true") || !strings.Contains(rendered, "status=processing") {
		t.Fatalf("diagnostic output lost required fields: %s", rendered)
	}
}
