package adminaudit

import (
	"context"
	"errors"
	"strings"
	"time"
)

var ErrValidation = errors.New("admin audit validation failed")

type Entry struct {
	ID              uint64         `json:"id"`
	ActorUserID     string         `json:"actor_user_id,omitempty"`
	ActorRole       string         `json:"actor_role,omitempty"`
	Action          string         `json:"action"`
	ResourceType    string         `json:"resource_type"`
	ResourceID      string         `json:"resource_id"`
	Reason          string         `json:"reason,omitempty"`
	IdempotencyKey  string         `json:"idempotency_key,omitempty"`
	Outcome         string         `json:"outcome"`
	ResourceVersion *uint64        `json:"resource_version,omitempty"`
	Before          map[string]any `json:"before"`
	After           map[string]any `json:"after"`
	RequestID       string         `json:"request_id,omitempty"`
	IP              string         `json:"ip,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
}
type Query struct {
	Actor, Action, ResourceType, ResourceID, Outcome string
	From, To                                         *time.Time
	Limit                                            int
}
type Repository interface {
	ListAudit(context.Context, Query) ([]Entry, error)
}
type Service struct{ repository Repository }

func NewService(repository Repository) (*Service, error) {
	if repository == nil {
		return nil, errors.New("admin audit repository is required")
	}
	return &Service{repository: repository}, nil
}
func (s *Service) List(ctx context.Context, query Query) ([]Entry, error) {
	query.Actor = strings.TrimSpace(query.Actor)
	query.Action = strings.TrimSpace(query.Action)
	query.ResourceType = strings.TrimSpace(query.ResourceType)
	query.ResourceID = strings.TrimSpace(query.ResourceID)
	query.Outcome = strings.TrimSpace(query.Outcome)
	if query.Limit <= 0 {
		query.Limit = 50
	}
	if query.Limit > 100 || query.Actor != "" && len(query.Actor) != 32 || len(query.Action) > 100 || len(query.ResourceType) > 64 || len(query.ResourceID) > 100 || query.Outcome != "" && query.Outcome != "succeeded" && query.Outcome != "rejected" && query.Outcome != "failed" || query.From != nil && query.To != nil && query.From.After(*query.To) {
		return nil, ErrValidation
	}
	return s.repository.ListAudit(ctx, query)
}
