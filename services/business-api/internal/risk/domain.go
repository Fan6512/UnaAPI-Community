package risk

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrBlocked          = errors.New("risk policy blocked request")
	ErrReviewRequired   = errors.New("risk policy requires review")
	ErrCaptchaRequired  = errors.New("risk policy requires captcha")
	ErrLoginFrozen      = errors.New("login temporarily frozen")
	ErrInvalidRule      = errors.New("invalid risk rule")
	ErrDisposableEmail  = errors.New("email domain is not allowed")
	ErrEventConflict    = errors.New("risk event version conflict")
	ErrInvalidEventMove = errors.New("invalid risk event status transition")
)

type Scope string
type Action string
type EventStatus string
type AuditOutcome string

const (
	ScopeRegister  Scope  = "register"
	ScopeLogin     Scope  = "login"
	ScopeAPI       Scope  = "api"
	ScopePayment   Scope  = "payment"
	ScopeVideo     Scope  = "video"
	ScopeContent   Scope  = "content"
	ScopeReferral  Scope  = "referral"
	ScopeWithdrawal Scope = "withdrawal"
	ActionAllow    Action = "allow"
	ActionCaptcha  Action = "captcha"
	ActionThrottle Action = "throttle"
	ActionReview   Action = "require_review"
	ActionBlock    Action = "block"
	ActionSuspend  Action = "suspend"

	EventOpen      EventStatus = "open"
	EventInReview  EventStatus = "in_review"
	EventResolved  EventStatus = "resolved"
	EventDismissed EventStatus = "dismissed"

	AuditSucceeded AuditOutcome = "succeeded"
	AuditRejected  AuditOutcome = "rejected"
	AuditFailed    AuditOutcome = "failed"
)

var eventTransitions = map[EventStatus][]EventStatus{
	EventOpen:      {EventInReview, EventResolved, EventDismissed},
	EventInReview:  {EventOpen, EventResolved, EventDismissed},
	EventResolved:  nil,
	EventDismissed: nil,
}

// CanTransitionEventStatus 保持风险事件状态迁移受控且可审计。
func CanTransitionEventStatus(from, to EventStatus) bool {
	for _, candidate := range eventTransitions[from] {
		if candidate == to {
			return true
		}
	}
	return false
}

type Condition struct {
	Dimension     string `json:"dimension"`
	Stage         string `json:"stage"`
	WindowSeconds int64  `json:"window_seconds"`
	TriggerCount  int64  `json:"trigger_count"`
	FreezeSeconds int64  `json:"freeze_seconds,omitempty"`
}

type Rule struct {
	ID               int64
	RuleKey          string
	Version          int
	SupersedesRuleID *int64
	Name             string
	Scope            Scope
	Condition        Condition
	Action           Action
	Priority         int
	Status           string
	EffectiveAt      time.Time
	CreatedBy        *string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (r Rule) Validate() error {
	if r.RuleKey == "" || r.Version < 1 || r.Name == "" || r.Condition.Dimension == "" || r.Condition.Stage == "" || r.Condition.WindowSeconds <= 0 || r.Condition.TriggerCount <= 0 {
		return ErrInvalidRule
	}
	switch r.Scope {
	case ScopeRegister, ScopeLogin, ScopeAPI, ScopePayment, ScopeVideo, ScopeContent, ScopeReferral, ScopeWithdrawal:
	default:
		return ErrInvalidRule
	}
	switch r.Action {
	case ActionAllow, ActionCaptcha, ActionThrottle, ActionReview, ActionBlock, ActionSuspend:
	default:
		return ErrInvalidRule
	}
	if r.Status != "active" && r.Status != "disabled" {
		return ErrInvalidRule
	}
	return nil
}

func (r Rule) ConditionJSON() ([]byte, error) { return json.Marshal(r.Condition) }

type RequestContext struct {
	RequestID       string
	IP              string
	UserAgent       string
	DeviceID        string
	CaptchaVerified bool
}

type Decision struct {
	Action      Action
	Rule        *Rule
	Count       int64
	FrozenUntil *time.Time
	Enforced    bool
}

// Event 同时承载风控事实与运营处置状态；原始 detail 仍须保持脱敏。
type Event struct {
	ID            int64          `json:"id"`
	UserID        *string        `json:"user_id,omitempty"`
	APIKeyID      *string        `json:"api_key_id,omitempty"`
	RequestID     string         `json:"request_id,omitempty"`
	EventType     string         `json:"event_type"`
	RiskLevel     string         `json:"risk_level"`
	RuleID        *int64         `json:"rule_id,omitempty"`
	Detail        map[string]any `json:"detail"`
	ActionTaken   string         `json:"action_taken"`
	Status        EventStatus    `json:"status"`
	Version       uint64         `json:"version"`
	AssignedTo    *string        `json:"assigned_to,omitempty"`
	ResolvedBy    *string        `json:"resolved_by,omitempty"`
	ResolvedAt    *time.Time     `json:"resolved_at,omitempty"`
	Resolution    map[string]any `json:"resolution,omitempty"`
	IP            string         `json:"ip,omitempty"`
	UserAgentHash string         `json:"user_agent_hash,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
}

// AuditLog 是管理写操作的统一审计信封。
type AuditLog struct {
	ActorUserID     *string
	ActorRole       string
	Action          string
	ResourceType    string
	ResourceID      string
	Reason          string
	IdempotencyKey  string
	Outcome         AuditOutcome
	ResourceVersion uint64
	Before          map[string]any
	After           map[string]any
	RequestID       string
	IP              string
	CreatedAt       time.Time
}

type RuleRepository interface {
	ActiveRules(ctx context.Context, scope Scope, at time.Time) ([]Rule, error)
	CreateVersion(ctx context.Context, rule Rule, audit AuditLog) (Rule, error)
}

type CounterRepository interface {
	Observe(ctx context.Context, key string, at time.Time, window time.Duration) (int64, error)
	Count(ctx context.Context, key string, at time.Time, window time.Duration) (int64, error)
	Clear(ctx context.Context, keys ...string) error
	Freeze(ctx context.Context, key string, until time.Time) error
	FrozenUntil(ctx context.Context, key string, at time.Time) (*time.Time, error)
	ClearFreeze(ctx context.Context, key string) error
}

type EventRepository interface {
	RecordRiskEvent(ctx context.Context, event Event) error
	RecordAuditLog(ctx context.Context, audit AuditLog) error
}

// AdminEventRepository 为后续管理端队列提供带乐观锁的处置边界。
type AdminEventRepository interface {
	ListRiskEvents(ctx context.Context, status EventStatus, limit int) ([]Event, error)
	TransitionRiskEvent(ctx context.Context, eventID int64, expectedVersion uint64, to EventStatus, actorID string, resolution map[string]any, at time.Time, audit AuditLog) (Event, error)
}
