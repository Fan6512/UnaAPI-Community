package mysqlrepo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
)

// TestClaimTokenFencesSameWorkerAfterReclaimMySQL8 是 P7-4 的真实 MySQL 8.4 验收用例。
// 表结构由 P7-5 资源门禁（scripts/ci/run-mysql-resource-tests.sh）跑完 migrations 后提供，
// 本用例只插入并清理自己的一行，不使用独立自建表。
func TestClaimTokenFencesSameWorkerAfterReclaimMySQL8(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not configured")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}

	const eventType = "p74.claim_token.fence"
	const worker = "same-worker"
	id := p74EventID(t)
	defer func() {
		if _, err := db.ExecContext(context.Background(), `DELETE FROM outbox_events WHERE id=?`, id); err != nil {
			t.Logf("cleanup failed for %s: %v", id, err)
		}
	}()
	now := time.Now().UTC()
	if _, err := db.ExecContext(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		id, "claim_token", id, eventType, []byte(`{}`), "pending", 0, now.Add(-time.Minute), now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	claimFor := func(at time.Time) []outbox.ClaimedEvent {
		t.Helper()
		claimed, claimErr := repo.Claim(ctx, outbox.ClaimRequest{EventTypes: []string{eventType}, EventID: id, WorkerID: worker, Limit: 1, LockBefore: at.Add(-30 * time.Second), Now: at})
		if claimErr != nil {
			t.Fatalf("claim: %v", claimErr)
		}
		return claimed
	}
	rowState := func() (status string, attempts uint32, lockedBy sql.NullString, lockedAt sql.NullTime, processedAt sql.NullTime) {
		t.Helper()
		if err := db.QueryRowContext(ctx, `SELECT status,attempts,locked_by,locked_at,processed_at FROM outbox_events WHERE id=?`, id).Scan(&status, &attempts, &lockedBy, &lockedAt, &processedAt); err != nil {
			t.Fatalf("read row state: %v", err)
		}
		return status, attempts, lockedBy, lockedAt, processedAt
	}

	// 1-3. A 用 same-worker 领取，并记录领取凭证。
	first := claimFor(now)
	if len(first) != 1 {
		t.Fatalf("first claim returned %d events", len(first))
	}
	tokenA := first[0].ClaimToken
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(tokenA) {
		t.Fatalf("first claim token has unexpected format: len=%d hex32=%t", len(tokenA), regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(tokenA))
	}
	status, attempts, lockedBy, _, _ := rowState()
	if status != "processing" || attempts != 1 || lockedBy.String != tokenA {
		t.Fatalf("after first claim: status=%s attempts=%d locked_by_matches_token=%t", status, attempts, lockedBy.String == tokenA)
	}
	if lockedBy.String == worker {
		t.Fatal("locked_by must store the claim token, not the worker id")
	}

	// 4. 推进测试时间：把 locked_at 回拨一分钟，模拟 A 的租约过期（不改 status/attempts/token）。
	if _, err := db.ExecContext(ctx, `UPDATE outbox_events SET locked_at=locked_at - INTERVAL 60 SECOND WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}

	// 5-6. 已过期但尚未被接管：A 的续租与三种确认必须全部失败。
	expiredA := outbox.Lease{EventID: id, ClaimToken: tokenA, LockBefore: now.Add(-30 * time.Second), Now: now}
	if err := repo.Renew(ctx, expiredA); !errors.Is(err, ErrLockLost) {
		t.Fatalf("expired renew: expected ErrLockLost, got %v", err)
	}
	if err := repo.Complete(ctx, expiredA); !errors.Is(err, ErrLockLost) {
		t.Fatalf("expired complete: expected ErrLockLost, got %v", err)
	}
	for name, failure := range map[string]outbox.Failure{
		"retry":      {Lease: expiredA, LastError: "expired", AvailableAt: now.Add(time.Second)},
		"deadletter": {Lease: expiredA, LastError: "expired", DeadLetter: true},
		"deferred":   {Lease: expiredA, LastError: "expired", AvailableAt: now.Add(time.Second), PreserveAttempts: true},
	} {
		if err := repo.Fail(ctx, failure); !errors.Is(err, ErrLockLost) {
			t.Fatalf("expired %s fail: expected ErrLockLost, got %v", name, err)
		}
	}
	status, attempts, lockedBy, _, _ = rowState()
	if status != "processing" || attempts != 1 || lockedBy.String != tokenA {
		t.Fatalf("expired lease changed the row: status=%s attempts=%d locked_by_matches_token=%t", status, attempts, lockedBy.String == tokenA)
	}

	// 7-8. B 用完全相同的 WorkerID 接管，必须拿到不同的 Token，并写入 locked_by。
	second := claimFor(now)
	if len(second) != 1 {
		t.Fatalf("second claim returned %d events", len(second))
	}
	tokenB := second[0].ClaimToken
	if tokenB == tokenA {
		t.Fatal("reclaim reused the previous claim token")
	}
	status, attempts, lockedBy, _, _ = rowState()
	if status != "processing" || attempts != 2 || lockedBy.String != tokenB {
		t.Fatalf("after reclaim: status=%s attempts=%d locked_by_matches_new_token=%t", status, attempts, lockedBy.String == tokenB)
	}

	// 9-12. 接管后旧 Token 的续租与三种确认仍然必须全部失败（此时租约并不过期，只有 Token 不匹配）。
	reclaimed := outbox.Failure{Lease: expiredA, LastError: "stale", AvailableAt: now.Add(time.Second)}
	if err := repo.Renew(ctx, reclaimed.Lease); !errors.Is(err, ErrLockLost) {
		t.Fatalf("stale renew: expected ErrLockLost, got %v", err)
	}
	if err := repo.Complete(ctx, reclaimed.Lease); !errors.Is(err, ErrLockLost) {
		t.Fatalf("stale complete: expected ErrLockLost, got %v", err)
	}
	for name, failure := range map[string]outbox.Failure{
		"retry":      reclaimed,
		"deadletter": {Lease: reclaimed.Lease, LastError: "stale", DeadLetter: true},
		"deferred":   {Lease: reclaimed.Lease, LastError: "stale", PreserveAttempts: true, AvailableAt: now.Add(time.Second)},
	} {
		if err := repo.Fail(ctx, failure); !errors.Is(err, ErrLockLost) {
			t.Fatalf("stale %s fail: expected ErrLockLost, got %v", name, err)
		}
	}
	status, attempts, lockedBy, lockedAtBefore, _ := rowState()
	if status != "processing" || attempts != 2 || lockedBy.String != tokenB {
		t.Fatalf("stale token changed the row: status=%s attempts=%d locked_by_matches_new_token=%t", status, attempts, lockedBy.String == tokenB)
	}

	// 13-14. B 用新 Token 续租并完成，最终状态必须干净。
	// 13. B 用新 Token、同一个测试时间续租：locked_at 必须严格前进（秒级 TIMESTAMP）。
	current := outbox.Lease{EventID: id, ClaimToken: tokenB, LockBefore: now.Add(-30 * time.Second), Now: now}
	if err := repo.Renew(ctx, current); err != nil {
		t.Fatalf("current renew: %v", err)
	}
	_, _, _, lockedAtAfter, _ := rowState()
	if !lockedAtBefore.Valid || !lockedAtAfter.Valid || !lockedAtAfter.Time.After(lockedAtBefore.Time) {
		t.Fatalf("renew must strictly advance locked_at: before_valid=%t after_valid=%t before=%v after=%v", lockedAtBefore.Valid, lockedAtAfter.Valid, lockedAtBefore.Time, lockedAtAfter.Time)
	}
	if err := repo.Complete(ctx, current); err != nil {
		t.Fatalf("current complete: %v", err)
	}
	status, attempts, lockedBy, lockedAtFinal, processedAt := rowState()
	if status != "completed" || attempts != 2 {
		t.Fatalf("final state: status=%s attempts=%d", status, attempts)
	}
	if lockedBy.Valid || lockedAtFinal.Valid {
		t.Fatalf("completed row must release the lease: locked_by_set=%t locked_at_set=%t", lockedBy.Valid, lockedAtFinal.Valid)
	}
	if !processedAt.Valid {
		t.Fatal("completed row must carry processed_at")
	}
	// 只记录事件 ID 与尝试次数：ClaimToken 不进日志。
	fmt.Fprintf(os.Stderr, "P74_CLAIM_TOKEN_FENCE_OK event=%s attempts=%d\n", id, attempts)
}

func p74EventID(t *testing.T) string {
	t.Helper()
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(buf[:])
}
