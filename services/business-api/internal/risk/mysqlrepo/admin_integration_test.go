package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
	_ "github.com/go-sql-driver/mysql"
)

func TestRiskEventConcurrentDispositionMySQL(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	actor := "b7riskactor000000000000000000000"
	assignee := "b7riskassign00000000000000000000"
	at := time.Date(2026, 7, 20, 17, 0, 0, 0, time.UTC)
	for _, id := range []string{actor, assignee} {
		if _, err = db.Exec(`INSERT INTO users(id,email,password_hash,role,status,provisioning_status,token_version,must_change_password,email_verified_at,created_at,updated_at) VALUES(?,?,?,'admin','active','ready',1,FALSE,?,?,?)`, id, id+"@una.test", "hash", at, at, at); err != nil {
			t.Fatal(err)
		}
	}
	result, err := db.Exec(`INSERT INTO risk_events(request_id,event_type,risk_level,detail,action_taken,status,version,created_at) VALUES('b7-risk-request','login_failure_threshold','high',JSON_OBJECT('subject_hash','redacted'),'block','open',1,?)`, at)
	if err != nil {
		t.Fatal(err)
	}
	eventID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM audit_logs WHERE resource_type='risk_event' AND resource_id=?`, eventID)
		_, _ = db.Exec(`DELETE FROM risk_events WHERE id=?`, eventID)
		_, _ = db.Exec(`DELETE FROM users WHERE id IN (?,?)`, actor, assignee)
		_ = db.Close()
	})
	repo := New(db)
	commands := []risk.EventCommand{
		{EventID: eventID, ExpectedVersion: 1, Action: risk.EventAccept, Reason: "并发受理一", Actor: risk.AdminActor{UserID: actor, Role: "admin"}, At: at},
		{EventID: eventID, ExpectedVersion: 1, Action: risk.EventAssign, AssigneeID: assignee, Reason: "并发受理二", Actor: risk.AdminActor{UserID: actor, Role: "admin"}, At: at},
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range commands {
		wg.Add(1)
		go func(index int) { defer wg.Done(); _, errs[index] = repo.ApplyRiskEventCommand(ctx, commands[index]) }(i)
	}
	wg.Wait()
	success, conflict := 0, 0
	for _, callErr := range errs {
		if callErr == nil {
			success++
		} else if errors.Is(callErr, risk.ErrEventConflict) {
			conflict++
		} else {
			t.Fatalf("unexpected concurrent error: %v", callErr)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("success=%d conflict=%d errors=%v", success, conflict, errs)
	}
	var version uint64
	var auditCount int
	if err = db.QueryRow(`SELECT version FROM risk_events WHERE id=?`, eventID).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE resource_type='risk_event' AND resource_id=? AND outcome='succeeded'`, eventID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if version != 2 || auditCount != 1 {
		t.Fatalf("version=%d audit=%d", version, auditCount)
	}
}
