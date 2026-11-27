package mysqlrepo

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

func TestCreateWithOutboxCommitsOneTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	now := time.Date(2026, 7, 12, 1, 2, 3, 0, time.UTC)
	user := auth.User{ID: "0123456789abcdef0123456789abcdef", Email: "user@example.com", PasswordHash: "$2a$04$hash", Role: "user", Status: "active", ProvisioningStatus: "ready", TokenVersion: 1, CreatedAt: now}
	event := auth.OutboxEvent{ID: "abcdef0123456789abcdef0123456789", AggregateID: user.ID, EventType: "user.status.changed", Payload: map[string]any{"user_id": user.ID, "status": "active", "provisioning_status": "ready", "version": uint64(1)}, CreatedAt: now}

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO users (id, email, password_hash, role, status, provisioning_status, token_version, created_at, updated_at, email_verified_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")).
		WithArgs(user.ID, user.Email, user.PasswordHash, user.Role, user.Status, user.ProvisioningStatus, user.TokenVersion, now, now, user.EmailVerifiedAt).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO wallets (id, user_id, balance, freeze_balance, version, updated_at) VALUES (?, ?, 0.0000, 0.0000, 1, ?)")).
		WithArgs(user.ID, user.ID, now).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id,status,provisioning_status,gateway_state_version FROM users WHERE id=?`)).WithArgs(user.ID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status", "provisioning_status", "gateway_state_version"}).AddRow(user.ID, "active", "ready", 17))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO outbox_events (id, aggregate_type, aggregate_id, event_type, payload, status, attempts, available_at, created_at) VALUES (?, 'user', ?, ?, ?, 'pending', 0, ?, ?)")).
		WithArgs(event.ID, event.AggregateID, event.EventType, initialStatusPayload{user.ID, "active", "ready", 17}, now, now).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	if err := repo.CreateWithOutbox(context.Background(), user, event); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

type initialStatusPayload usercache.Snapshot

func (want initialStatusPayload) Match(value driver.Value) bool {
	payload, ok := value.([]byte)
	if !ok {
		return false
	}
	var got usercache.Snapshot
	return json.Unmarshal(payload, &got) == nil && got == usercache.Snapshot(want)
}

func TestCreateWithOutboxNormalizesDuplicateEmailError(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	user := auth.User{ID: "0123456789abcdef0123456789abcdef", Email: "user@example.com", CreatedAt: time.Now()}
	event := auth.OutboxEvent{ID: "abcdef0123456789abcdef0123456789", AggregateID: user.ID, Payload: map[string]string{}}

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO users").WillReturnError(&mysqlDriver.MySQLError{Number: 1062, Message: "Duplicate entry for key 'users.uk_users_email'"})
	mock.ExpectRollback()
	if err := repo.CreateWithOutbox(context.Background(), user, event); err != auth.ErrEmailExists {
		t.Fatalf("expected ErrEmailExists, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateStatusOutboxRollsBackOnSnapshotOrOutboxFailure(t *testing.T) {
	failure := errors.New("status event failure")
	for _, stage := range []string{"read", "invalid", "aggregate", "outbox"} {
		t.Run(stage, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			user := auth.User{ID: "user", Status: "active", ProvisioningStatus: "ready", TokenVersion: 99}
			event := auth.OutboxEvent{ID: "status-event", AggregateID: user.ID, EventType: usercache.EventTypeStatusChanged}
			if stage == "aggregate" {
				event.AggregateID = "another-user"
			}
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO users").WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectExec("INSERT INTO wallets").WillReturnResult(sqlmock.NewResult(1, 1))
			query := mock.ExpectQuery(regexp.QuoteMeta(`SELECT id,status,provisioning_status,gateway_state_version FROM users WHERE id=?`)).WithArgs(user.ID)
			if stage == "read" {
				query.WillReturnError(failure)
			} else {
				version := 17
				if stage == "invalid" {
					version = 0
				}
				query.WillReturnRows(sqlmock.NewRows([]string{"id", "status", "provisioning_status", "gateway_state_version"}).AddRow(user.ID, "active", "ready", version))
			}
			if stage == "outbox" {
				mock.ExpectExec("INSERT INTO outbox_events").WithArgs(event.ID, user.ID, event.EventType, initialStatusPayload{user.ID, "active", "ready", 17}, event.CreatedAt, event.CreatedAt).WillReturnError(failure)
			}
			mock.ExpectRollback()
			err = New(db).CreateWithOutbox(context.Background(), user, event)
			if (stage == "read" || stage == "outbox") && !errors.Is(err, failure) || (stage == "invalid" || stage == "aggregate") && !errors.Is(err, usercache.ErrInvalidSnapshot) {
				t.Fatalf("%s: %v", stage, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestByEmailScansUserAndMapsNotFound(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	now := time.Now().UTC().Truncate(time.Second)
	columns := []string{"id", "email", "password_hash", "role", "status", "provisioning_status", "token_version", "created_at", "email_verified_at"}
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + userColumns + " FROM users WHERE email = ? LIMIT 1")).WithArgs("user@example.com").
		WillReturnRows(sqlmock.NewRows(columns).AddRow("id", "user@example.com", "hash", "user", "active", "token_pending", 1, now, nil))
	user, err := repo.ByEmail(context.Background(), "user@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if user.Email != "user@example.com" || user.CreatedAt != now {
		t.Fatalf("unexpected user: %+v", user)
	}
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + userColumns + " FROM users WHERE id = ? LIMIT 1")).WithArgs("missing").WillReturnRows(sqlmock.NewRows(columns))
	if _, err := repo.ByID(context.Background(), "missing"); err != auth.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateWithOutboxRollsBackWhenEventInsertFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	now := time.Now().UTC()
	user := auth.User{ID: "0123456789abcdef0123456789abcdef", Email: "rollback@example.com", Role: "user", Status: "active", ProvisioningStatus: "token_pending", TokenVersion: 1, CreatedAt: now}
	event := auth.OutboxEvent{ID: "abcdef0123456789abcdef0123456789", AggregateID: user.ID, EventType: "newapi.token.provision_requested", Payload: map[string]string{"user_id": user.ID}, CreatedAt: now}
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO users").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO wallets").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO outbox_events").WillReturnError(errors.New("outbox unavailable"))
	mock.ExpectRollback()
	if err := repo.CreateWithOutbox(context.Background(), user, event); err == nil || !strings.Contains(err.Error(), "outbox") {
		t.Fatalf("expected outbox failure, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMySQLConfigForcesUTCSession(t *testing.T) {
	config, err := mysqlConfig("user:pass@tcp(localhost:3306)/unaapi?charset=utf8mb4&time_zone=%27%2B08%3A00%27", false)
	if err != nil {
		t.Fatal(err)
	}
	if !config.ParseTime || config.Loc != time.UTC {
		t.Fatalf("driver time conversion is not UTC: parseTime=%v loc=%v", config.ParseTime, config.Loc)
	}
	if got := config.Params["time_zone"]; got != "'+00:00'" {
		t.Fatalf("expected UTC MySQL session timezone, got %q", got)
	}
	if config.MultiStatements {
		t.Fatal("regular repository connection must not enable multiStatements")
	}
}

func TestMySQLMigrationConfigEnablesMultiStatements(t *testing.T) {
	config, err := mysqlConfig("user:pass@tcp(localhost:3306)/unaapi", true)
	if err != nil {
		t.Fatal(err)
	}
	if !config.MultiStatements {
		t.Fatal("migration connection must enable multiStatements")
	}
	if got := config.Params["time_zone"]; got != "'+00:00'" {
		t.Fatalf("expected UTC MySQL session timezone, got %q", got)
	}
}

func TestUpdatePasswordIncrementsTokenVersion(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	now := time.Now().UTC().Truncate(time.Second)
	columns := []string{"id", "email", "password_hash", "role", "status", "provisioning_status", "token_version", "created_at", "email_verified_at"}
	mock.ExpectExec(regexp.QuoteMeta("UPDATE users SET password_hash = ?, token_version = token_version + 1, updated_at = ? WHERE id = ?")).
		WithArgs("new-hash", now, "user-id").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + userColumns + " FROM users WHERE id = ? LIMIT 1")).WithArgs("user-id").
		WillReturnRows(sqlmock.NewRows(columns).AddRow("user-id", "user@example.com", "new-hash", "user", "active", "ready", 2, now, now))
	user, err := repo.UpdatePassword(context.Background(), "user-id", "new-hash", now)
	if err != nil {
		t.Fatal(err)
	}
	if user.PasswordHash != "new-hash" || user.TokenVersion != 2 || user.EmailVerifiedAt == nil {
		t.Fatalf("unexpected updated user: %+v", user)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpdatePasswordMapsMissingUser(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	now := time.Now().UTC()
	mock.ExpectExec("UPDATE users SET password_hash").WithArgs("hash", now, "missing").WillReturnResult(sqlmock.NewResult(0, 0))
	if _, err := repo.UpdatePassword(context.Background(), "missing", "hash", now); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
