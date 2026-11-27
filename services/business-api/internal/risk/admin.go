package risk

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

var (
	ErrEventNotFound   = errors.New("risk event not found")
	ErrAdminValidation = errors.New("risk admin validation failed")
	ErrAdminForbidden  = errors.New("risk admin forbidden")
)

type EventAction string

const (
	EventAccept  EventAction = "accept"
	EventAssign  EventAction = "assign"
	EventResolve EventAction = "resolve"
	EventDismiss EventAction = "dismiss"
)

type AdminActor struct {
	UserID, Role, Assurance, RequestID, IP string
}

type EventQuery struct {
	Status     EventStatus
	RiskLevel  string
	AssignedTo string
	Limit      int
}

type EventCommand struct {
	EventID         int64
	ExpectedVersion uint64
	Action          EventAction
	AssigneeID      string
	Reason          string
	Resolution      map[string]any
	Actor           AdminActor
	At              time.Time
}

type AdminRepository interface {
	ListAdminRiskEvents(context.Context, EventQuery) ([]Event, error)
	ApplyRiskEventCommand(context.Context, EventCommand) (Event, error)
}

type AdminService struct {
	repository AdminRepository
	audits     EventRepository
	now        func() time.Time
}

func NewAdminService(repository AdminRepository, audits EventRepository) (*AdminService, error) {
	if repository == nil || audits == nil {
		return nil, errors.New("risk admin repositories are required")
	}
	return &AdminService{repository: repository, audits: audits, now: time.Now}, nil
}

func (s *AdminService) List(ctx context.Context, query EventQuery) ([]Event, error) {
	query.RiskLevel = strings.TrimSpace(query.RiskLevel)
	query.AssignedTo = strings.TrimSpace(query.AssignedTo)
	if query.Limit <= 0 {
		query.Limit = 50
	}
	if query.Limit > 100 || !validAdminEventStatus(query.Status, true) || !validRiskLevel(query.RiskLevel, true) || query.AssignedTo != "" && len(query.AssignedTo) != 32 {
		return nil, ErrAdminValidation
	}
	return s.repository.ListAdminRiskEvents(ctx, query)
}

func (s *AdminService) Apply(ctx context.Context, command EventCommand) (Event, error) {
	command.AssigneeID = strings.TrimSpace(command.AssigneeID)
	command.Reason = strings.TrimSpace(command.Reason)
	command.At = s.now().UTC()
	if command.EventID <= 0 || command.ExpectedVersion == 0 || !validReason(command.Reason) || command.Actor.UserID == "" || command.Actor.Role != "operator" && command.Actor.Role != "admin" {
		s.reject(ctx, command, ErrAdminValidation)
		return Event{}, ErrAdminValidation
	}
	switch command.Action {
	case EventAccept:
		command.AssigneeID = command.Actor.UserID
	case EventAssign:
		if len(command.AssigneeID) != 32 {
			s.reject(ctx, command, ErrAdminValidation)
			return Event{}, ErrAdminValidation
		}
	case EventResolve, EventDismiss:
		if len(command.Resolution) == 0 {
			command.Resolution = map[string]any{"reason": command.Reason}
		}
	default:
		s.reject(ctx, command, ErrAdminValidation)
		return Event{}, ErrAdminValidation
	}
	value, err := s.repository.ApplyRiskEventCommand(ctx, command)
	if err != nil {
		s.reject(ctx, command, err)
	}
	return value, err
}

func (s *AdminService) reject(ctx context.Context, command EventCommand, cause error) {
	outcome := AuditRejected
	if !errors.Is(cause, ErrAdminValidation) && !errors.Is(cause, ErrAdminForbidden) && !errors.Is(cause, ErrEventConflict) && !errors.Is(cause, ErrInvalidEventMove) && !errors.Is(cause, ErrEventNotFound) {
		outcome = AuditFailed
	}
	actorID := command.Actor.UserID
	_ = s.audits.RecordAuditLog(ctx, AuditLog{ActorUserID: &actorID, ActorRole: command.Actor.Role, Action: "risk.event." + string(command.Action), ResourceType: "risk_event", ResourceID: eventResourceID(command.EventID), Reason: command.Reason, Outcome: outcome, ResourceVersion: command.ExpectedVersion, Before: map[string]any{}, After: map[string]any{"error_code": adminRiskErrorCode(cause)}, RequestID: command.Actor.RequestID, IP: command.Actor.IP, CreatedAt: command.At})
}

func validAdminEventStatus(value EventStatus, empty bool) bool {
	return empty && value == "" || value == EventOpen || value == EventInReview || value == EventResolved || value == EventDismissed
}
func validRiskLevel(value string, empty bool) bool {
	return empty && value == "" || value == "low" || value == "medium" || value == "high" || value == "critical"
}
func validReason(value string) bool {
	n := len([]rune(value))
	return n >= 2 && n <= 500
}
func eventResourceID(id int64) string {
	if id <= 0 {
		return "unknown"
	}
	return strconv.FormatInt(id, 10)
}

func adminRiskErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrAdminValidation):
		return "validation_error"
	case errors.Is(err, ErrAdminForbidden):
		return "forbidden"
	case errors.Is(err, ErrEventNotFound):
		return "not_found"
	case errors.Is(err, ErrEventConflict):
		return "version_conflict"
	case errors.Is(err, ErrInvalidEventMove):
		return "invalid_transition"
	default:
		return "internal_error"
	}
}
