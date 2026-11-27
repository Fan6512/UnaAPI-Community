package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	_ "github.com/go-sql-driver/mysql"
)

func TestLastActiveAdminProtectionMySQL(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 7, 20, 17, 30, 0, 0, time.UTC)
	actor := "b7adminactor00000000000000000000"
	first := "b7adminfirst00000000000000000000"
	last := "b7adminlast000000000000000000000"
	rows := []struct{ id, role, status string }{{actor, "admin", "suspended"}, {first, "admin", "active"}, {last, "admin", "active"}}
	for _, row := range rows {
		if _, err = db.Exec(`INSERT INTO users(id,email,password_hash,role,status,provisioning_status,token_version,must_change_password,email_verified_at,created_at,updated_at) VALUES(?,?,?,?,?,'ready',1,FALSE,?,?,?)`, row.id, row.id+"@una.test", "hash", row.role, row.status, at, at, at); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM audit_logs WHERE actor_user_id=?`, actor)
		_, _ = db.Exec(`DELETE FROM users WHERE id IN (?,?,?)`, actor, first, last)
		_ = db.Close()
	})
	repo := New(db)
	ctx := context.Background()
	if _, err = repo.MutateAdminAccount(ctx, adminauth.MutateAdminCommand{ID: first, Status: "suspended", Reason: "停用第一管理员", Action: "admin.account.status.update", ExpectedTokenVersion: 1, Actor: adminauth.SettingsActor{UserID: actor, Role: "admin", Assurance: string(adminauth.AssuranceStepUp)}, At: at}); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.MutateAdminAccount(ctx, adminauth.MutateAdminCommand{ID: last, Role: "operator", Reason: "尝试降级最后管理员", Action: "admin.account.role.update", ExpectedTokenVersion: 1, Actor: adminauth.SettingsActor{UserID: actor, Role: "admin", Assurance: string(adminauth.AssuranceStepUp)}, At: at}); !errors.Is(err, adminauth.ErrLastActiveAdmin) {
		t.Fatalf("expected last admin protection, got %v", err)
	}
	var role, status string
	var version int64
	if err = db.QueryRow(`SELECT role,status,token_version FROM users WHERE id=?`, last).Scan(&role, &status, &version); err != nil {
		t.Fatal(err)
	}
	if role != "admin" || status != "active" || version != 1 {
		t.Fatalf("last admin changed: %s %s v%d", role, status, version)
	}
}
