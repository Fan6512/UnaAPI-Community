package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
)

// ErrLockLost 是 outbox.ErrLockLost 的别名：两种 Store 必须返回同一错误语义。
var ErrLockLost = outbox.ErrLockLost

type Repository struct{ db *sql.DB }

func New(db *sql.DB) *Repository { return &Repository{db: db} }

func (r *Repository) Claim(ctx context.Context, request outbox.ClaimRequest) (claimed []outbox.ClaimedEvent, err error) {
	if request.Limit <= 0 || request.WorkerID == "" || len(request.EventTypes) == 0 {
		return nil, errors.New("invalid outbox claim request")
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, fmt.Errorf("begin outbox claim: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(request.EventTypes)), ",")
	query := `SELECT id,aggregate_type,aggregate_id,event_type,payload,attempts,created_at
FROM outbox_events
WHERE event_type IN (` + placeholders + `)`
	args := make([]any, 0, len(request.EventTypes)+3)
	for _, eventType := range request.EventTypes {
		args = append(args, eventType)
	}
	if request.EventID != "" {
		query += ` AND id=?`
		args = append(args, request.EventID)
	}
	query += ` AND ((status IN ('pending','retry') AND available_at<=?) OR (status='processing' AND locked_at<=?))
ORDER BY created_at,id
LIMIT ? FOR UPDATE SKIP LOCKED`
	args = append(args, request.Now, request.LockBefore, request.Limit)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("select outbox batch: %w", err)
	}
	events := make([]outbox.Event, 0)
	for rows.Next() {
		var event outbox.Event
		var payload []byte
		if scanErr := rows.Scan(&event.ID, &event.AggregateType, &event.AggregateID, &event.EventType, &payload, &event.Attempts, &event.CreatedAt); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan outbox event: %w", scanErr)
		}
		event.Payload = append(event.Payload[:0], payload...)
		events = append(events, event)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate outbox batch: %w", rowsErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return nil, fmt.Errorf("close outbox batch: %w", closeErr)
	}
	claimed = make([]outbox.ClaimedEvent, 0, len(events))
	for i := range events {
		// 每个事件独立生成 Token；任一失败都返回错误，由事务整体回滚。
		token, tokenErr := outbox.NewClaimToken()
		if tokenErr != nil {
			return nil, tokenErr
		}
		result, execErr := tx.ExecContext(ctx, `UPDATE outbox_events SET status='processing',attempts=attempts+1,locked_at=?,locked_by=?,last_error=NULL WHERE id=?`, request.Now, token, events[i].ID)
		if execErr != nil {
			return nil, fmt.Errorf("lock outbox event %s: %w", events[i].ID, execErr)
		}
		affected, affectedErr := result.RowsAffected()
		if affectedErr != nil || affected != 1 {
			return nil, ErrLockLost
		}
		events[i].Attempts++
		claimed = append(claimed, outbox.ClaimedEvent{Event: events[i], ClaimToken: token})
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit outbox claim: %w", err)
	}
	return claimed, nil
}

// Renew 原子续租：Token、processing 状态、未过期租约三者必须同时成立。
// locked_at 是无小数秒的 TIMESTAMP，同一秒内重复续租时 GREATEST 保证取值实际前进，
// 否则 RowsAffected=0 会被误判成 ErrLockLost。
func (r *Repository) Renew(ctx context.Context, lease outbox.Lease) error {
	result, err := r.db.ExecContext(ctx, `UPDATE outbox_events SET locked_at=GREATEST(?,locked_at + INTERVAL 1 SECOND) WHERE id=? AND status='processing' AND locked_by=? AND locked_at>?`, lease.Now, lease.EventID, lease.ClaimToken, lease.LockBefore)
	if err != nil {
		return fmt.Errorf("renew outbox event: %w", err)
	}
	return requireOne(result)
}

func (r *Repository) Complete(ctx context.Context, lease outbox.Lease) error {
	result, err := r.db.ExecContext(ctx, `UPDATE outbox_events SET status='completed',processed_at=?,locked_at=NULL,locked_by=NULL,last_error=NULL WHERE id=? AND status='processing' AND locked_by=? AND locked_at>?`, lease.Now, lease.EventID, lease.ClaimToken, lease.LockBefore)
	if err != nil {
		return fmt.Errorf("complete outbox event: %w", err)
	}
	return requireOne(result)
}
func (r *Repository) Fail(ctx context.Context, failure outbox.Failure) error {
	var result sql.Result
	var err error
	if failure.DeadLetter {
		result, err = r.db.ExecContext(ctx, `UPDATE outbox_events SET status='dead_letter',processed_at=?,locked_at=NULL,locked_by=NULL,last_error=? WHERE id=? AND status='processing' AND locked_by=? AND locked_at>?`, failure.Now, failure.LastError, failure.EventID, failure.ClaimToken, failure.LockBefore)
	} else if failure.PreserveAttempts {
		result, err = r.db.ExecContext(ctx, `UPDATE outbox_events SET status='retry',attempts=CASE WHEN attempts>0 THEN attempts-1 ELSE 0 END,available_at=?,locked_at=NULL,locked_by=NULL,last_error=? WHERE id=? AND status='processing' AND locked_by=? AND locked_at>?`, failure.AvailableAt, failure.LastError, failure.EventID, failure.ClaimToken, failure.LockBefore)
	} else {
		result, err = r.db.ExecContext(ctx, `UPDATE outbox_events SET status='retry',available_at=?,locked_at=NULL,locked_by=NULL,last_error=? WHERE id=? AND status='processing' AND locked_by=? AND locked_at>?`, failure.AvailableAt, failure.LastError, failure.EventID, failure.ClaimToken, failure.LockBefore)
	}
	if err != nil {
		return fmt.Errorf("record outbox failure: %w", err)
	}
	return requireOne(result)
}
func requireOne(result sql.Result) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return ErrLockLost
	}
	return nil
}
