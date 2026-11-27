package mysqlrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
)

func TestMySQLIntegrationRegistrationTransaction(t *testing.T) {
	dsn := os.Getenv("UNA_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("UNA_TEST_MYSQL_DSN is not configured")
	}
	db, err := OpenMigrations(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	migration, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", "0001_auth_foundation.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(migration)); err != nil {
		t.Fatal(err)
	}

	suffix := fmt.Sprintf("%032x", time.Now().UnixNano())
	user := auth.User{ID: suffix, Email: suffix + "@example.com", PasswordHash: "$2a$04$abcdefghijklmnopqrstuuuuuuuuuuuuuuuuuuuuuuuuuuuuu", Role: "user", Status: "active", ProvisioningStatus: "token_pending", TokenVersion: 1, CreatedAt: time.Now().UTC().Truncate(time.Second)}
	event := auth.OutboxEvent{ID: fmt.Sprintf("%032x", time.Now().UnixNano()+1), AggregateID: user.ID, EventType: "newapi.token.provision_requested", Payload: map[string]string{"user_id": user.ID}, CreatedAt: user.CreatedAt}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM outbox_events WHERE id = ?", event.ID)
		_, _ = db.Exec("DELETE FROM wallets WHERE user_id = ?", user.ID)
		_, _ = db.Exec("DELETE FROM users WHERE id = ?", user.ID)
	})
	repo := New(db)
	if err := repo.CreateWithOutbox(ctx, user, event); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.ByID(ctx, user.ID)
	if err != nil || loaded.Email != user.Email {
		t.Fatalf("user was not persisted: %+v %v", loaded, err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM outbox_events WHERE id = ? AND aggregate_id = ? AND status = 'pending'", event.ID, user.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected one transactional outbox event, got %d", count)
	}
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM wallets WHERE user_id = ? AND balance = 0.0000 AND freeze_balance = 0.0000", user.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected one transactional zero-balance wallet, got %d", count)
	}
}

func TestMySQLIntegrationSlowQueryHonorsContextDeadline(t *testing.T) {
	dsn := os.Getenv("UNA_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("UNA_TEST_MYSQL_DSN is not configured")
	}
	db, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	var slept int
	err = db.QueryRowContext(ctx, "SELECT SLEEP(1)").Scan(&slept)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow query error = %v, want context deadline exceeded", err)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("slow query cancellation took %s, want <= 500ms", elapsed)
	}
}
