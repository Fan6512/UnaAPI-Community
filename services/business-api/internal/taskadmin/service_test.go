package taskadmin

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRetryOnlyDeadLetterTasks(t *testing.T) {
	store := NewMemory()
	at := time.Date(2026, 7, 20, 16, 0, 0, 0, time.UTC)
	deadID := "11111111111111111111111111111111"
	doneID := "22222222222222222222222222222222"
	store.Add(Task{ID: deadID, Status: "dead_letter", Attempts: 8})
	store.Add(Task{ID: doneID, Status: "completed"})
	service, err := NewService(store)
	if err != nil {
		t.Fatal(err)
	}
	service.now = func() time.Time { return at }
	actor := Actor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "operator"}
	value, err := service.Retry(context.Background(), actor, deadID, "人工重试")
	if err != nil || value.Status != "retry" || value.Attempts != 0 {
		t.Fatalf("retry: %#v %v", value, err)
	}
	if _, err = service.Retry(context.Background(), actor, doneID, "错误重试"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
}
