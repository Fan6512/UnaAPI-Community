package adminops

import (
	"context"
	"errors"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

var (
	ErrValidation = errors.New("admin operations validation failed")
	ErrNotFound   = errors.New("admin request log not found")
)

type RequestQuery struct {
	UserID, APIKeyID, Model, Channel, RequestID string
	RequestType                                 billing.RequestType
	Status                                      billing.RequestStatus
	From, To                                    time.Time
	BeforeCreatedAt                             time.Time
	BeforeID                                    string
	Limit                                       int
}

type RequestPage struct {
	Items         []billing.RequestLog
	NextCreatedAt time.Time
	NextID        string
}

type OperationQuery struct {
	Kind, Status string
	From, To     time.Time
	Limit        int
}

type Operation struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Status      string    `json:"status"`
	ReasonCode  string    `json:"reason_code"`
	ReferenceID string    `json:"reference_id"`
	Attempts    uint64    `json:"attempts"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Repository interface {
	ListAdminRequests(context.Context, RequestQuery) (RequestPage, error)
	GetAdminRequest(context.Context, string) (billing.RequestLog, error)
	ListAdminOperations(context.Context, OperationQuery) ([]Operation, error)
}
