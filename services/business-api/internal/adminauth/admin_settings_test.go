package adminauth

import (
	"context"
	"errors"
	"testing"
)

func TestLastActiveAdminCannotBeDowngraded(t *testing.T) {
	store := NewMemoryStore()
	id := "11111111111111111111111111111111"
	store.AddAccount(Account{ID: id, Email: "last@una.test", Role: "admin", Status: "active", TokenVersion: 4})
	_, err := store.MutateAdminAccount(context.Background(), MutateAdminCommand{ID: id, Role: "operator", ExpectedTokenVersion: 4, Actor: SettingsActor{UserID: "22222222222222222222222222222222", Role: "admin", Assurance: string(AssuranceStepUp)}})
	if !errors.Is(err, ErrLastActiveAdmin) {
		t.Fatalf("expected last admin protection, got %v", err)
	}
}
