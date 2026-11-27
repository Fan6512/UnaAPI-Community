package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/taskadmin"
)

type Repository struct{ db *sql.DB }

func New(db *sql.DB) *Repository { return &Repository{db: db} }

// taskColumns 显式列出对外可见列；locked_by 保存的是 Outbox 领取凭证（ClaimToken），
// 任何管理端查询都不得读取该列，避免经由 API 响应、日志或错误信息泄露。
const taskColumns = `id,aggregate_type,aggregate_id,event_type,status,attempts,available_at,locked_at,processed_at,COALESCE(last_error,''),created_at`

func (r *Repository) ListTasks(ctx context.Context, query taskadmin.Query) ([]taskadmin.Task, error) {
	where, args := []string{"1=1"}, make([]any, 0, 3)
	if query.Status != "" {
		where = append(where, "status=?")
		args = append(args, query.Status)
	}
	if query.EventType != "" {
		where = append(where, "event_type=?")
		args = append(args, query.EventType)
	}
	args = append(args, query.Limit)
	rows, err := r.db.QueryContext(ctx, "SELECT "+taskColumns+" FROM outbox_events WHERE "+strings.Join(where, " AND ")+" ORDER BY created_at DESC,id DESC LIMIT ?", args...)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()
	items := make([]taskadmin.Task, 0, query.Limit)
	for rows.Next() {
		value, scanErr := scanTask(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, value)
	}
	return items, rows.Err()
}
func (r *Repository) RetryTask(ctx context.Context, command taskadmin.RetryCommand) (taskadmin.Task, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return taskadmin.Task{}, err
	}
	defer tx.Rollback()
	current, err := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM outbox_events WHERE id=? FOR UPDATE", command.ID))
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, taskadmin.ErrNotFound) {
		return taskadmin.Task{}, taskadmin.ErrNotFound
	}
	if err != nil {
		return taskadmin.Task{}, err
	}
	if current.Status != "dead_letter" {
		return taskadmin.Task{}, taskadmin.ErrConflict
	}
	result, err := tx.ExecContext(ctx, `UPDATE outbox_events SET status='retry',attempts=0,available_at=?,locked_at=NULL,locked_by=NULL,processed_at=NULL,last_error=NULL WHERE id=? AND status='dead_letter'`, command.At, command.ID)
	if err != nil {
		return taskadmin.Task{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return taskadmin.Task{}, taskadmin.ErrConflict
	}
	next := current
	next.Status = "retry"
	next.Attempts = 0
	next.AvailableAt = command.At
	next.LockedAt = nil
	next.ProcessedAt = nil
	next.LastError = ""
	next.CanRetry = false
	before, _ := json.Marshal(map[string]any{"status": current.Status, "attempts": current.Attempts, "last_error": redactError(current.LastError)})
	after, _ := json.Marshal(map[string]any{"status": next.Status, "attempts": next.Attempts})
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,outcome,before_json,after_json,request_id,ip,created_at) VALUES(?,?,?,?,?,?,'succeeded',?,?,?,?,?)`, command.Actor.UserID, command.Actor.Role, "task.retry", "outbox_event", command.ID, command.Reason, before, after, nullString(command.Actor.RequestID), nullString(command.Actor.IP), command.At)
	if err != nil {
		return taskadmin.Task{}, err
	}
	if err = tx.Commit(); err != nil {
		return taskadmin.Task{}, err
	}
	return next, nil
}
func (r *Repository) RecordTaskAudit(ctx context.Context, a taskadmin.Audit) error {
	before, _ := json.Marshal(a.Before)
	after, _ := json.Marshal(a.After)
	_, err := r.db.ExecContext(ctx, `INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,outcome,before_json,after_json,request_id,ip,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, nullString(a.Actor.UserID), nullString(a.Actor.Role), a.Action, "outbox_event", a.ResourceID, nullString(a.Reason), a.Outcome, before, after, nullString(a.Actor.RequestID), nullString(a.Actor.IP), a.At)
	return err
}

type scanner interface{ Scan(...any) error }

func scanTask(row scanner) (taskadmin.Task, error) {
	var value taskadmin.Task
	var locked, processed sql.NullTime
	if err := row.Scan(&value.ID, &value.AggregateType, &value.AggregateID, &value.EventType, &value.Status, &value.Attempts, &value.AvailableAt, &locked, &processed, &value.LastError, &value.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return taskadmin.Task{}, taskadmin.ErrNotFound
		}
		return taskadmin.Task{}, err
	}
	if locked.Valid {
		value.LockedAt = &locked.Time
	}
	if processed.Valid {
		value.ProcessedAt = &processed.Time
	}
	value.LastError = redactError(value.LastError)
	value.CanRetry = value.Status == "dead_letter"
	value.CanCancel = false
	return value, nil
}
func redactError(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 300 {
		value = value[:300]
	}
	lower := strings.ToLower(value)
	for _, needle := range []string{"password", "secret", "token", "credential", "authorization", "api key", "apikey"} {
		if strings.Contains(lower, needle) {
			return "敏感错误已脱敏"
		}
	}
	return value
}
func nullString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}
