package mysqlrepo

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/taskadmin"
)

// taskAdminColumns 是管理端可见列的固定期望值：不含 locked_by（ClaimToken）。
const taskAdminColumns = "id,aggregate_type,aggregate_id,event_type,status,attempts,available_at,locked_at,processed_at,COALESCE(last_error,''),created_at"

func TestListTasksSelectsOnlyVisibleColumns(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 11, 13, 7, 0, 0, 0, time.UTC)
	id, aggregateID := "aaaa0000000000000000000000000001", "bbbb0000000000000000000000000001"
	mock.ExpectQuery(regexp.QuoteMeta("SELECT "+taskAdminColumns+" FROM outbox_events WHERE 1=1 AND status=? AND event_type=? ORDER BY created_at DESC,id DESC LIMIT ?")).
		WithArgs("processing", "wallet.balance.changed", 10).
		WillReturnRows(sqlmock.NewRows([]string{"id", "aggregate_type", "aggregate_id", "event_type", "status", "attempts", "available_at", "locked_at", "processed_at", "last_error", "created_at"}).
			AddRow(id, "wallet", aggregateID, "wallet.balance.changed", "processing", 2, at, at, nil, "", at))
	tasks, err := New(db).ListTasks(context.Background(), taskadmin.Query{Status: "processing", EventType: "wallet.balance.changed", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("listed %d tasks, want 1", len(tasks))
	}
	if tasks[0].ID != id || tasks[0].Status != "processing" || tasks[0].Attempts != 2 || tasks[0].LockedAt == nil {
		t.Fatalf("unexpected task mapping: status=%s attempts=%d locked_at_set=%t", tasks[0].Status, tasks[0].Attempts, tasks[0].LockedAt != nil)
	}
	raw, err := json.Marshal(tasks)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("locked_by")) {
		t.Fatalf("task DTO must not serialize locked_by: %s", raw)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
