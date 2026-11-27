package mysqlrepo

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/taskadmin"
	_ "github.com/go-sql-driver/mysql"
)

// TestTaskAdminHidesClaimTokenMySQL8 在真实 MySQL 8.4 上验证：
// outbox_events.locked_by 写入 ClaimToken 后，管理端列表/重试路径既不查询该列，
// 也不在 DTO、JSON 或错误信息中回显它，同时状态筛选、死信重试与审计保持原样。
func TestTaskAdminHidesClaimTokenMySQL8(t *testing.T) {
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

	// 合成 ClaimToken：仅用于证明它不会出现在管理端输出中，不是任何真实凭证。
	const claimToken = "0123456789abcdef0123456789abcdef"
	const eventType = "p74.taskadmin.claim_token"
	processingID, deadLetterID, actorID := taskAdminEventID(t), taskAdminEventID(t), taskAdminEventID(t)
	defer func() {
		// 顺序受外键约束：audit_logs.actor_user_id → users.id。
		if _, err := db.ExecContext(context.Background(), `DELETE FROM audit_logs WHERE resource_id IN (?,?)`, processingID, deadLetterID); err != nil {
			t.Logf("cleanup audit rows failed: %v", err)
		}
		if _, err := db.ExecContext(context.Background(), `DELETE FROM outbox_events WHERE id IN (?,?)`, processingID, deadLetterID); err != nil {
			t.Logf("cleanup outbox rows failed: %v", err)
		}
		if _, err := db.ExecContext(context.Background(), `DELETE FROM users WHERE id=?`, actorID); err != nil {
			t.Logf("cleanup audit actor failed: %v", err)
		}
	}()
	now := time.Now().UTC()
	if _, err := db.ExecContext(ctx, `INSERT INTO users(id,email,password_hash) VALUES(?,?,?)`, actorID, "p74-"+actorID+"@example.test", "synthetic-not-a-credential"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,locked_at,locked_by,created_at) VALUES(?,?,?,?,?,'processing',2,?,?,?,?)`,
		processingID, "task_admin", processingID, eventType, []byte(`{}`), now, now, claimToken, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,last_error,created_at) VALUES(?,?,?,?,?,'dead_letter',8,?,'boom',?)`,
		deadLetterID, "task_admin", deadLetterID, eventType, []byte(`{}`), now, now); err != nil {
		t.Fatal(err)
	}

	repo := New(db)
	tasks, err := repo.ListTasks(ctx, taskadmin.Query{Status: "processing", EventType: eventType, Limit: 10})
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	if len(tasks) != 1 || tasks[0].ID != processingID {
		t.Fatalf("status filter returned %d tasks, want the processing row", len(tasks))
	}
	if tasks[0].Status != "processing" || tasks[0].Attempts != 2 || tasks[0].LockedAt == nil || tasks[0].CanRetry {
		t.Fatalf("unexpected task mapping: status=%s attempts=%d locked_at_set=%t can_retry=%t", tasks[0].Status, tasks[0].Attempts, tasks[0].LockedAt != nil, tasks[0].CanRetry)
	}
	assertNoClaimToken(t, "list", tasks)

	all, err := repo.ListTasks(ctx, taskadmin.Query{EventType: eventType, Limit: 10})
	if err != nil {
		t.Fatalf("list all tasks: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("unfiltered list returned %d tasks, want 2", len(all))
	}
	assertNoClaimToken(t, "unfiltered list", all)

	retried, err := repo.RetryTask(ctx, taskadmin.RetryCommand{ID: deadLetterID, Reason: "p74 claim token regression", Actor: taskadmin.Actor{UserID: actorID, Role: "admin", RequestID: "p74-claim-token"}, At: now})
	if err != nil {
		t.Fatalf("retry dead letter: %v", err)
	}
	if retried.Status != "retry" || retried.Attempts != 0 || retried.LastError != "" || retried.CanRetry {
		t.Fatalf("unexpected retried task: status=%s attempts=%d can_retry=%t", retried.Status, retried.Attempts, retried.CanRetry)
	}
	assertNoClaimToken(t, "retry", []taskadmin.Task{retried})
	var audits int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs WHERE action='task.retry' AND resource_id=?`, deadLetterID).Scan(&audits); err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	if audits != 1 {
		t.Fatalf("task retry wrote %d audit rows, want 1", audits)
	}
	// 重试只清空死信行自己的租约字段，不得影响仍在 processing 的行。
	var lockedBy string
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(locked_by,'') FROM outbox_events WHERE id=?`, processingID).Scan(&lockedBy); err != nil {
		t.Fatal(err)
	}
	if lockedBy != claimToken {
		t.Fatal("retry of another task changed the processing row claim token")
	}
}

// assertNoClaimToken 只报告是否存在泄露，不打印 Token 本身。
func assertNoClaimToken(t *testing.T, stage string, tasks []taskadmin.Task) {
	t.Helper()
	raw, err := json.Marshal(tasks)
	if err != nil {
		t.Fatalf("%s: marshal tasks: %v", stage, err)
	}
	if bytes.Contains(raw, []byte("locked_by")) {
		t.Fatalf("%s: task JSON still carries a locked_by field", stage)
	}
	if bytes.Contains(raw, []byte("0123456789abcdef0123456789abcdef")) {
		t.Fatalf("%s: task JSON leaked the stored claim token", stage)
	}
}

func taskAdminEventID(t *testing.T) string {
	t.Helper()
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(buf[:])
}
