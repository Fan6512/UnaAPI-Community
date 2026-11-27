package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CompatibilityState 描述受控准入检查的生命周期；生产目录仍由模型自身的 v1_status 决定。
type CompatibilityState string

const (
	CompatibilityCandidate CompatibilityState = "candidate"
	CompatibilityCanary    CompatibilityState = "canary"
	CompatibilityEnabled   CompatibilityState = "enabled"
	CompatibilityFailed    CompatibilityState = "failed"
)

var ErrCompatibilityTransition = errors.New("compatibility state transition rejected")

// CompatibilityKey 限定可复用验证结论的边界，任何一项变化都必须重新 canary。
type CompatibilityKey struct {
	ChannelID        string
	AdapterProtocol  string
	CapabilityClass  CapabilityClass
	RequestType      RequestType
	BillingUnit      PricingUnit
	LogSchemaVersion string
}

// CapabilityClass is part of a compatibility conclusion. A request shape alone
// cannot prove whether vision or tool-call behavior may be reused safely.
type CapabilityClass string

const (
	CapabilityTextOnly       CapabilityClass = "text_only"
	CapabilityVision         CapabilityClass = "vision"
	CapabilityToolCalling    CapabilityClass = "tool_calling"
	CapabilityVisionToolCall CapabilityClass = "vision_tool_calling"
	CapabilityUnverified     CapabilityClass = "unverified"
)

func (k CompatibilityKey) Normalize() CompatibilityKey {
	k.ChannelID = strings.TrimSpace(k.ChannelID)
	k.AdapterProtocol = strings.TrimSpace(strings.ToLower(k.AdapterProtocol))
	k.CapabilityClass = CapabilityClass(strings.TrimSpace(strings.ToLower(string(k.CapabilityClass))))
	k.RequestType = RequestType(strings.TrimSpace(strings.ToLower(string(k.RequestType))))
	k.BillingUnit = PricingUnit(strings.TrimSpace(strings.ToLower(string(k.BillingUnit))))
	k.LogSchemaVersion = strings.TrimSpace(k.LogSchemaVersion)
	return k
}

func (k CompatibilityKey) Validate() error {
	k = k.Normalize()
	if k.ChannelID == "" || len(k.ChannelID) > 64 || k.AdapterProtocol == "" || len(k.AdapterProtocol) > 64 || k.LogSchemaVersion == "" || len(k.LogSchemaVersion) > 64 {
		return fmt.Errorf("%w: compatibility key fields are required", ErrValidation)
	}
	switch k.CapabilityClass {
	case CapabilityTextOnly, CapabilityVision, CapabilityToolCalling, CapabilityVisionToolCall, CapabilityUnverified:
	default:
		return fmt.Errorf("%w: invalid capability class %q", ErrValidation, k.CapabilityClass)
	}
	switch k.RequestType {
	case RequestChat, RequestImage, RequestVideo, RequestEmbedding, RequestAudioSpeech, RequestAudioTranscription, RequestRerank, RequestModeration, RequestOther:
	default:
		return fmt.Errorf("%w: invalid request type %q", ErrValidation, k.RequestType)
	}
	switch k.BillingUnit {
	case PerToken, PerImage, PerSecond, PerRequest:
	default:
		return fmt.Errorf("%w: invalid billing unit %q", ErrValidation, k.BillingUnit)
	}
	return nil
}

func (k CompatibilityKey) String() string {
	k = k.Normalize()
	return strings.Join([]string{k.ChannelID, k.AdapterProtocol, string(k.CapabilityClass), string(k.RequestType), string(k.BillingUnit), k.LogSchemaVersion}, "|")
}

// AutomaticallyCanary is deliberately narrower than the persisted contract.
// Complex capabilities require an explicit review until their end-to-end
// verifier proves the model, adapter and billing behavior together.
func (k CompatibilityKey) AutomaticallyCanary() bool {
	k = k.Normalize()
	return k.CapabilityClass == CapabilityTextOnly && k.RequestType == RequestChat && k.BillingUnit == PerToken
}

type CompatibilityCheck struct {
	ID          string
	Model       string
	Key         CompatibilityKey
	State       CompatibilityState
	EvidenceRef string
	Reason      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (c CompatibilityCheck) Validate() error {
	if strings.TrimSpace(c.Model) == "" || len(c.Model) > 100 {
		return fmt.Errorf("%w: compatibility model is required", ErrValidation)
	}
	if err := c.Key.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(c.EvidenceRef) == "" || len(c.EvidenceRef) > 500 {
		return fmt.Errorf("%w: compatibility evidence reference is required", ErrValidation)
	}
	switch c.State {
	case CompatibilityCandidate, CompatibilityCanary, CompatibilityEnabled, CompatibilityFailed:
		return nil
	default:
		return fmt.Errorf("%w: invalid compatibility state %q", ErrValidation, c.State)
	}
}

func CanTransitionCompatibility(from, to CompatibilityState) bool {
	if from == to {
		return true
	}
	switch from {
	case CompatibilityCandidate:
		return to == CompatibilityCanary || to == CompatibilityFailed
	case CompatibilityCanary:
		return to == CompatibilityEnabled || to == CompatibilityFailed
	case CompatibilityEnabled:
		return to == CompatibilityFailed
	case CompatibilityFailed:
		return to == CompatibilityCandidate
	default:
		return false
	}
}

type CompatibilityQuery struct {
	Model string
	State CompatibilityState
	Limit int
}

// CompatibilityRepository 是兼容组检查记录的唯一持久化 owner。
type CompatibilityRepository interface {
	ListCompatibility(context.Context, CompatibilityQuery) ([]CompatibilityCheck, error)
	GetCompatibility(context.Context, string) (CompatibilityCheck, error)
	CreateCompatibility(context.Context, CompatibilityCheck) (CompatibilityCheck, error)
	TransitionCompatibility(context.Context, string, CompatibilityState, CompatibilityState, string) (CompatibilityCheck, error)
	RecordCompatibilityReview(context.Context, string, CompatibilityState, string, string) (CompatibilityCheck, error)
}

type CompatibilityActor struct {
	UserID, Role, Assurance string
}

type CompatibilityService struct {
	repo CompatibilityRepository
	now  func() time.Time
}

func NewCompatibilityService(repo CompatibilityRepository) (*CompatibilityService, error) {
	if repo == nil {
		return nil, errors.New("compatibility repository is required")
	}
	return &CompatibilityService{repo: repo, now: func() time.Time { return time.Now().UTC() }}, nil
}

func (s *CompatibilityService) List(ctx context.Context, query CompatibilityQuery) ([]CompatibilityCheck, error) {
	query.Model = strings.TrimSpace(query.Model)
	if len(query.Model) > 100 || query.Limit < 0 || query.Limit > 100 {
		return nil, ErrValidation
	}
	if query.State != "" {
		switch query.State {
		case CompatibilityCandidate, CompatibilityCanary, CompatibilityEnabled, CompatibilityFailed:
		default:
			return nil, ErrValidation
		}
	}
	if query.Limit == 0 {
		query.Limit = 50
	}
	return s.repo.ListCompatibility(ctx, query)
}

func (s *CompatibilityService) Create(ctx context.Context, actor CompatibilityActor, check CompatibilityCheck) (CompatibilityCheck, error) {
	if actor.Role != "admin" || actor.Assurance != "step_up" {
		return CompatibilityCheck{}, ErrAdminPricingForbidden
	}
	check.State = CompatibilityCandidate
	if err := check.Validate(); err != nil {
		return CompatibilityCheck{}, err
	}
	check.Reason = strings.TrimSpace(check.Reason)
	check.CreatedAt = s.now()
	return s.repo.CreateCompatibility(ctx, check)
}

func (s *CompatibilityService) Transition(ctx context.Context, actor CompatibilityActor, id string, from, to CompatibilityState, reason string) (CompatibilityCheck, error) {
	if actor.Role != "admin" || actor.Assurance != "step_up" {
		return CompatibilityCheck{}, ErrAdminPricingForbidden
	}
	id, reason = strings.TrimSpace(id), strings.TrimSpace(reason)
	if len(id) != 32 || len(reason) < 2 || len(reason) > 255 || !CanTransitionCompatibility(from, to) {
		return CompatibilityCheck{}, ErrValidation
	}
	return s.repo.TransitionCompatibility(ctx, id, from, to, reason)
}
