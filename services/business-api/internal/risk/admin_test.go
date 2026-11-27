package risk

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAdminEventOptimisticLockAndTerminalState(t *testing.T) {
	store := NewMemoryStore()
	at := time.Date(2026, 7, 20, 16, 0, 0, 0, time.UTC)
	store.events = []Event{{ID: 9, EventType: "login_failure", RiskLevel: "high", ActionTaken: "block", Status: EventOpen, Version: 1, CreatedAt: at}}
	service, err := NewAdminService(store, store)
	if err != nil {
		t.Fatal(err)
	}
	service.now = func() time.Time { return at }
	actor := AdminActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "operator"}
	accepted, err := service.Apply(context.Background(), EventCommand{EventID: 9, ExpectedVersion: 1, Action: EventAccept, Reason: "开始复核", Actor: actor})
	if err != nil || accepted.Status != EventInReview || accepted.Version != 2 {
		t.Fatalf("accept: %#v %v", accepted, err)
	}
	if _, err = service.Apply(context.Background(), EventCommand{EventID: 9, ExpectedVersion: 1, Action: EventResolve, Reason: "旧版本覆盖", Actor: actor}); !errors.Is(err, ErrEventConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	resolved, err := service.Apply(context.Background(), EventCommand{EventID: 9, ExpectedVersion: 2, Action: EventResolve, Reason: "确认解决", Resolution: map[string]any{"decision": "allow"}, Actor: actor})
	if err != nil || resolved.Status != EventResolved {
		t.Fatalf("resolve: %#v %v", resolved, err)
	}
	if _, err = service.Apply(context.Background(), EventCommand{EventID: 9, ExpectedVersion: 3, Action: EventDismiss, Reason: "非法终态变更", Actor: actor}); !errors.Is(err, ErrInvalidEventMove) {
		t.Fatalf("expected invalid transition, got %v", err)
	}
}
