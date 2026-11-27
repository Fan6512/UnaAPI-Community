package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

const userColumns = "id, email, password_hash, role, status, provisioning_status, token_version, created_at, email_verified_at"

type Repository struct {
	db *sql.DB
}

func New(db *sql.DB) *Repository {
	return &Repository{db: db}
}

func Open(dsn string) (*sql.DB, error) {
	return open(dsn, false)
}

func OpenMigrations(dsn string) (*sql.DB, error) {
	return open(dsn, true)
}

func open(dsn string, multiStatements bool) (*sql.DB, error) {
	config, err := mysqlConfig(dsn, multiStatements)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("mysql", config.FormatDSN())
	if err != nil {
		return nil, fmt.Errorf("open mysql: %w", err)
	}
	return db, nil
}

func mysqlConfig(dsn string, multiStatements bool) (*mysqlDriver.Config, error) {
	config, err := mysqlDriver.ParseDSN(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse MYSQL_DSN: %w", err)
	}
	config.ParseTime = true
	config.Loc = time.UTC
	config.MultiStatements = multiStatements
	if config.Params == nil {
		config.Params = make(map[string]string)
	}
	// Loc controls conversion in the driver; time_zone also pins the MySQL session
	// so TIMESTAMP values do not depend on the server's global timezone.
	config.Params["time_zone"] = "'+00:00'"
	return config, nil
}

func (r *Repository) CreateWithOutbox(ctx context.Context, user auth.User, events ...auth.OutboxEvent) (err error) {
	if len(events) == 0 {
		return errors.New("at least one registration outbox event is required")
	}
	payloads := make([][]byte, len(events))
	for i, event := range events {
		payloads[i], err = json.Marshal(event.Payload)
		if err != nil {
			return fmt.Errorf("marshal outbox payload: %w", err)
		}
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin registration transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx,
		"INSERT INTO users (id, email, password_hash, role, status, provisioning_status, token_version, created_at, updated_at, email_verified_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		user.ID, user.Email, user.PasswordHash, user.Role, user.Status, user.ProvisioningStatus, user.TokenVersion, user.CreatedAt, user.CreatedAt, user.EmailVerifiedAt,
	)
	if err != nil {
		if isDuplicateEmail(err) {
			return auth.ErrEmailExists
		}
		return fmt.Errorf("insert user: %w", err)
	}
	_, err = tx.ExecContext(ctx,
		"INSERT INTO wallets (id, user_id, balance, freeze_balance, version, updated_at) VALUES (?, ?, 0.0000, 0.0000, 1, ?)",
		user.ID, user.ID, user.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert user wallet: %w", err)
	}
	for i, event := range events {
		if event.EventType == usercache.EventTypeStatusChanged {
			var snapshot usercache.Snapshot
			if err = tx.QueryRowContext(ctx, `SELECT id,status,provisioning_status,gateway_state_version FROM users WHERE id=?`, user.ID).Scan(&snapshot.UserID, &snapshot.Status, &snapshot.ProvisioningStatus, &snapshot.Version); err != nil {
				return fmt.Errorf("read initial user status: %w", err)
			}
			if err = usercache.Validate(snapshot); err != nil {
				return err
			}
			if event.AggregateID != snapshot.UserID {
				return usercache.ErrInvalidSnapshot
			}
			payloads[i], err = json.Marshal(snapshot)
			if err != nil {
				return fmt.Errorf("marshal initial user status: %w", err)
			}
		}
		_, err = tx.ExecContext(ctx,
			"INSERT INTO outbox_events (id, aggregate_type, aggregate_id, event_type, payload, status, attempts, available_at, created_at) VALUES (?, 'user', ?, ?, ?, 'pending', 0, ?, ?)",
			event.ID, event.AggregateID, event.EventType, payloads[i], event.CreatedAt, event.CreatedAt,
		)
		if err != nil {
			return fmt.Errorf("insert registration outbox event %s: %w", event.EventType, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit registration transaction: %w", err)
	}
	return nil
}
func (r *Repository) ByEmail(ctx context.Context, email string) (auth.User, error) {
	return scanUser(r.db.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE email = ? LIMIT 1", email))
}

func (r *Repository) ByID(ctx context.Context, id string) (auth.User, error) {
	return scanUser(r.db.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ? LIMIT 1", id))
}

func (r *Repository) UpdatePassword(ctx context.Context, userID, passwordHash string, at time.Time) (auth.User, error) {
	result, err := r.db.ExecContext(ctx, "UPDATE users SET password_hash = ?, token_version = token_version + 1, updated_at = ? WHERE id = ?", passwordHash, at, userID)
	if err != nil {
		return auth.User{}, fmt.Errorf("update password: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return auth.User{}, fmt.Errorf("read updated password row count: %w", err)
	}
	if affected == 0 {
		return auth.User{}, auth.ErrNotFound
	}
	return r.ByID(ctx, userID)
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(row rowScanner) (auth.User, error) {
	var user auth.User
	if err := row.Scan(&user.ID, &user.Email, &user.PasswordHash, &user.Role, &user.Status, &user.ProvisioningStatus, &user.TokenVersion, &user.CreatedAt, &user.EmailVerifiedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return auth.User{}, auth.ErrNotFound
		}
		return auth.User{}, fmt.Errorf("scan user: %w", err)
	}
	return user, nil
}

func isDuplicateEmail(err error) bool {
	var mysqlErr *mysqlDriver.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 && strings.Contains(strings.ToLower(mysqlErr.Message), "uk_users_email")
}
