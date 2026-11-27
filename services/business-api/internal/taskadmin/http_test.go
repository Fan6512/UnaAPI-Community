package taskadmin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// 管理端任务列表不得出现 locked_by：该列在 P7-4 之后保存的是 Outbox 领取凭证（ClaimToken）。
func TestTaskListResponseOmitsClaimTokenField(t *testing.T) {
	gin.SetMode(gin.TestMode)
	at := time.Date(2026, 11, 13, 7, 0, 0, 0, time.UTC)
	repo := NewMemory()
	repo.Add(Task{ID: strings.Repeat("a", 32), AggregateType: "wallet", AggregateID: strings.Repeat("b", 32), EventType: "wallet.balance.changed", Status: "processing", Attempts: 2, AvailableAt: at, LockedAt: &at, CreatedAt: at})
	repo.Add(Task{ID: strings.Repeat("c", 32), AggregateType: "wallet", AggregateID: strings.Repeat("d", 32), EventType: "wallet.balance.changed", Status: "pending", CreatedAt: at})
	repo.Add(Task{ID: strings.Repeat("e", 32), AggregateType: "wallet", AggregateID: strings.Repeat("f", 32), EventType: "wallet.balance.changed", Status: "dead_letter", Attempts: 8, LastError: "boom", CreatedAt: at})
	service, err := NewService(repo)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	NewHandler(service).RegisterRoutes(router.Group("/admin"), func(c *gin.Context) { c.Next() })

	for _, filter := range []string{"processing", "pending", "dead_letter"} {
		body := taskListBody(t, router, "/admin/tasks?limit=10&status="+filter)
		if strings.Contains(body, "locked_by") {
			t.Fatalf("task list for %q must not expose locked_by", filter)
		}
		items := decodeTaskList(t, body)
		if len(items) != 1 {
			t.Fatalf("status filter %q returned %d tasks, want 1", filter, len(items))
		}
		if _, leaked := items[0]["locked_by"]; leaked {
			t.Fatalf("task list for %q contains a locked_by key", filter)
		}
		if items[0]["status"] != filter {
			t.Fatalf("status filter %q returned status %v", filter, items[0]["status"])
		}
	}

	all := decodeTaskList(t, taskListBody(t, router, "/admin/tasks?limit=10"))
	if len(all) != 3 {
		t.Fatalf("unfiltered list returned %d tasks, want 3", len(all))
	}
	for _, key := range []string{"id", "aggregate_type", "aggregate_id", "event_type", "status", "attempts", "available_at", "created_at", "can_retry", "can_cancel"} {
		if _, ok := all[0][key]; !ok {
			t.Fatalf("task response lost field %q", key)
		}
	}
}

func taskListBody(t *testing.T, router *gin.Engine, path string) string {
	t.Helper()
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET %s returned %d", path, recorder.Code)
	}
	return recorder.Body.String()
}

func decodeTaskList(t *testing.T, body string) []map[string]any {
	t.Helper()
	var payload struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("decode task list: %v", err)
	}
	return payload.Data
}
