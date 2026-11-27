package mysqlrepo

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
)

type Source struct{ db *sql.DB }

func New(db *sql.DB) *Source { return &Source{db: db} }

func (s *Source) WithUserSnapshot(ctx context.Context, userID string, apply func(context.Context, usercache.Snapshot) error) error {
	if s.db == nil || userID == "" || len(userID) > 32 || apply == nil {
		return fmt.Errorf("user snapshot database, user and callback are required")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin user snapshot: %w", err)
	}
	defer tx.Rollback()
	var current usercache.Snapshot
	// ApplyUserMutation locks this same users row FOR UPDATE through status/version/outbox commit.
	err = tx.QueryRowContext(ctx, `SELECT id,status,provisioning_status,gateway_state_version FROM users WHERE id=? FOR SHARE`, userID).Scan(&current.UserID, &current.Status, &current.ProvisioningStatus, &current.Version)
	if err != nil {
		return fmt.Errorf("lock user snapshot: %w", err)
	}
	if err := apply(ctx, current); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit user snapshot: %w", err)
	}
	return nil
}

func (s *Source) ListUserSnapshots(ctx context.Context, afterID string, limit int) ([]usercache.Snapshot, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("user snapshot limit must be positive")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,status,provisioning_status,gateway_state_version FROM users WHERE id>? ORDER BY id LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("query user gateway state snapshots: %w", err)
	}
	defer rows.Close()
	result := make([]usercache.Snapshot, 0)
	for rows.Next() {
		var item usercache.Snapshot
		if err := rows.Scan(&item.UserID, &item.Status, &item.ProvisioningStatus, &item.Version); err != nil {
			return nil, fmt.Errorf("scan user gateway state snapshot: %w", err)
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate user gateway state snapshots: %w", err)
	}
	return result, nil
}
