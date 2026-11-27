package taskadmin

import (
	"context"
	"errors"
	"strings"
	"time"
)

var (
	ErrValidation = errors.New("task admin validation failed")
	ErrNotFound   = errors.New("task not found")
	ErrConflict   = errors.New("task state conflict")
	ErrForbidden  = errors.New("task admin forbidden")
)

type Task struct {
	ID            string     `json:"id"`
	AggregateType string     `json:"aggregate_type"`
	AggregateID   string     `json:"aggregate_id"`
	EventType     string     `json:"event_type"`
	Status        string     `json:"status"`
	Attempts      uint32     `json:"attempts"`
	AvailableAt   time.Time  `json:"available_at"`
	LockedAt      *time.Time `json:"locked_at,omitempty"`
	ProcessedAt   *time.Time `json:"processed_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	CanRetry      bool       `json:"can_retry"`
	CanCancel     bool       `json:"can_cancel"`
}

type Query struct {
	Status, EventType string
	Limit             int
}
type Actor struct{ UserID, Role, Assurance, RequestID, IP string }
type RetryCommand struct {
	ID, Reason string
	Actor      Actor
	At         time.Time
}
type Audit struct {
	Actor                               Actor
	Action, ResourceID, Reason, Outcome string
	Before, After                       map[string]any
	At                                  time.Time
}

type Repository interface {
	ListTasks(context.Context, Query) ([]Task, error)
	RetryTask(context.Context, RetryCommand) (Task, error)
	RecordTaskAudit(context.Context, Audit) error
}

type Service struct {
	repository Repository
	now        func() time.Time
}

func NewService(repository Repository) (*Service, error) {
	if repository == nil {
		return nil, errors.New("task admin repository is required")
	}
	return &Service{repository: repository, now: time.Now}, nil
}
func (s *Service) List(ctx context.Context, query Query) ([]Task, error) {
	query.Status, query.EventType = strings.TrimSpace(query.Status), strings.TrimSpace(query.EventType)
	if query.Limit <= 0 {
		query.Limit = 50
	}
	if query.Limit > 100 || query.Status != "" && !validStatus(query.Status) || len(query.EventType) > 100 {
		return nil, ErrValidation
	}
	return s.repository.ListTasks(ctx, query)
}
func (s *Service) Retry(ctx context.Context, actor Actor, id, reason string) (Task, error) {
	id, reason = strings.TrimSpace(id), strings.TrimSpace(reason)
	command := RetryCommand{ID: id, Reason: reason, Actor: actor, At: s.now().UTC()}
	if len(id) != 32 || !validReason(reason) || actor.Role != "operator" && actor.Role != "admin" {
		s.auditFailure(ctx, command, ErrValidation)
		return Task{}, ErrValidation
	}
	value, err := s.repository.RetryTask(ctx, command)
	if err != nil {
		s.auditFailure(ctx, command, err)
	}
	return value, err
}
func (s *Service) auditFailure(ctx context.Context, command RetryCommand, cause error) {
	outcome := "rejected"
	if !errors.Is(cause, ErrValidation) && !errors.Is(cause, ErrForbidden) && !errors.Is(cause, ErrConflict) && !errors.Is(cause, ErrNotFound) {
		outcome = "failed"
	}
	_ = s.repository.RecordTaskAudit(ctx, Audit{Actor: command.Actor, Action: "task.retry", ResourceID: defaultResource(command.ID), Reason: command.Reason, Outcome: outcome, Before: map[string]any{}, After: map[string]any{"error_code": taskErrorCode(cause)}, At: command.At})
}
func validStatus(value string) bool {
	return value == "pending" || value == "processing" || value == "retry" || value == "completed" || value == "dead_letter"
}
func validReason(value string) bool { n := len([]rune(value)); return n >= 2 && n <= 500 }
func defaultResource(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}

func taskErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrValidation):
		return "validation_error"
	case errors.Is(err, ErrForbidden):
		return "forbidden"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrConflict):
		return "state_conflict"
	default:
		return "internal_error"
	}
}
