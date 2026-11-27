package adminauth

import (
	"context"
	"testing"
	"time"
)

func TestViewerPermissionsAreExplicitAndAdminHasKnownPermissions(t *testing.T) {
	store := NewMemoryStore()
	viewerID := "11111111111111111111111111111111"
	store.AddAccount(Account{ID: viewerID, Email: "viewer@una.test", Role: "viewer", Status: "active"})
	principal := Principal{UserID: viewerID, Role: "viewer"}
	if HasPermission(context.Background(), store, principal, PermLogsRead) {
		t.Fatal("viewer must not receive an implicit permission")
	}
	_, err := store.ReplacePermissions(context.Background(), ReplacePermissionsCommand{AdminID: viewerID, Permissions: []Permission{PermLogsRead, PermLogsRead}, Actor: SettingsActor{UserID: "22222222222222222222222222222222", Role: "admin"}, At: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if !HasPermission(context.Background(), store, principal, PermLogsRead) {
		t.Fatal("explicit viewer grant was not honored")
	}
	if HasPermission(context.Background(), store, principal, PermBillingAdjust) {
		t.Fatal("viewer received an unrelated permission")
	}
	if !HasPermission(context.Background(), store, Principal{Role: "admin"}, PermBillingAdjust) {
		t.Fatal("admin must retain known permissions")
	}
	if HasPermission(context.Background(), store, Principal{Role: "admin"}, Permission("unknown:permission")) {
		t.Fatal("unknown permissions must not be allowed")
	}
}

func TestReplacePermissionsRejectsAdminAndUnknownPermission(t *testing.T) {
	store := NewMemoryStore()
	adminID := "11111111111111111111111111111111"
	store.AddAccount(Account{ID: adminID, Email: "admin@una.test", Role: "admin", Status: "active"})
	_, err := store.ReplacePermissions(context.Background(), ReplacePermissionsCommand{AdminID: adminID, Permissions: []Permission{PermLogsRead}})
	if err != ErrAdminAccountNotFound {
		t.Fatalf("admin permission replacement: %v", err)
	}
	viewerID := "22222222222222222222222222222222"
	store.AddAccount(Account{ID: viewerID, Email: "viewer@una.test", Role: "viewer", Status: "active"})
	_, err = store.ReplacePermissions(context.Background(), ReplacePermissionsCommand{AdminID: viewerID, Permissions: []Permission{"unknown:permission"}})
	if err != ErrAdminSettingsValidation {
		t.Fatalf("unknown permission: %v", err)
	}
}
