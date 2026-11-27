package useradmin

import (
	"context"
	"errors"
	"time"
)

var (
	ErrValidation = errors.New("user admin validation failed")
	ErrNotFound   = errors.New("user not found")
	ErrConflict   = errors.New("user version conflict")
	ErrForbidden  = errors.New("user admin forbidden")
)

type User struct {
	ID                  string     `json:"id"`
	Email               string     `json:"email"`
	Role                string     `json:"role"`
	Status              string     `json:"status"`
	ProvisioningStatus  string     `json:"provisioning_status"`
	TokenVersion        int64      `json:"token_version"`
	GatewayStateVersion uint64     `json:"gateway_state_version"`
	CreatedAt           time.Time  `json:"created_at"`
	EmailVerifiedAt     *time.Time `json:"email_verified_at,omitempty"`
}

type Query struct {
	Search, Status, Role string
	Page, PageSize       int
}
type Page struct {
	Items    []User `json:"items"`
	Page     int    `json:"page"`
	PageSize int    `json:"page_size"`
	Total    int64  `json:"total"`
}
type Actor struct{ UserID, Role, Assurance, RequestID, IP string }
type Mutation struct {
	UserID                       string
	ExpectedTokenVersion         int64
	Status, Role, Reason, Action string
	Actor                        Actor
	At                           time.Time
}
type SecurityEvent struct {
	ID          uint64    `json:"id"`
	Action      string    `json:"action"`
	Outcome     string    `json:"outcome"`
	Reason      string    `json:"reason,omitempty"`
	ActorUserID string    `json:"actor_user_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type Repository interface {
	ListUsers(context.Context, Query) (Page, error)
	GetUser(context.Context, string) (User, error)
	ApplyUserMutation(context.Context, Mutation) (User, error)
	ListSecurityEvents(context.Context, string, int) ([]SecurityEvent, error)
}
