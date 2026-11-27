package apikey

import (
	"context"
	"errors"
	"time"
)

var (
	ErrValidation            = errors.New("api key validation failed")
	ErrNotFound              = errors.New("api key not found")
	ErrConflict              = errors.New("api key conflict")
	ErrDeliveryNotFound      = errors.New("api key delivery not found")
	ErrDeliveryUnavailable   = errors.New("api key delivery unavailable")
	ErrSecretRecoveryPending = errors.New("api key secret recovery pending")
	ErrSecretExpired         = errors.New("api key secret expired")
)

type Status string

const (
	StatusPending           Status = "pending"
	StatusActive            Status = "active"
	StatusRevocationPending Status = "revocation_pending"
	StatusRevoked           Status = "revoked"
)

type DeliveryStatus string

const (
	DeliveryNotReady DeliveryStatus = "not_ready"
	DeliveryReady    DeliveryStatus = "ready"
	DeliveryConsumed DeliveryStatus = "consumed"
	DeliveryExpired  DeliveryStatus = "expired"
)

type OperationStatus string

const (
	OperationPending           OperationStatus = "pending"
	OperationProvisioning      OperationStatus = "provisioning"
	OperationRetryWait         OperationStatus = "retry_wait"
	OperationFailed            OperationStatus = "failed"
	OperationActive            OperationStatus = "active"
	OperationRevocationPending OperationStatus = "revocation_pending"
	OperationRevoked           OperationStatus = "revoked"
)

const (
	EventProvisionRequested  = "api_key.provision.requested.v1"
	EventRecoveryRequested   = "api_key.delivery.recovery-requested.v1"
	EventRevokeRequested     = "api_key.revoke.requested.v1"
	ProvisionContractVersion = "api-key-provision.v1"
	RevokeContractVersion    = "api-key-revoke.v1"
)

type APIKey struct {
	ID                   string         `json:"id"`
	UserID               string         `json:"-"`
	Name                 string         `json:"name"`
	ProvisionOperationID string         `json:"-"`
	KeyPrefix            string         `json:"key_prefix,omitempty"`
	KeySuffix            string         `json:"key_suffix,omitempty"`
	KeyHashSecure        string         `json:"-"`
	KeyHashLookup        string         `json:"-"`
	HMACVersion          string         `json:"-"`
	NewAPITokenID        string         `json:"-"`
	NewAPITokenName      string         `json:"-"`
	Status               Status         `json:"status"`
	DeliveryStatus       DeliveryStatus `json:"delivery_status"`
	DeliveryExpiresAt    *time.Time     `json:"delivery_expires_at,omitempty"`
	DeliveryConsumedAt   *time.Time     `json:"delivery_consumed_at,omitempty"`
	LastErrorCode        string         `json:"last_error_code,omitempty"`
	LastError            string         `json:"-"`
	LastUsedAt           *time.Time     `json:"last_used_at,omitempty"`
	RevokedAt            *time.Time     `json:"revoked_at,omitempty"`
	CreatedAt            time.Time      `json:"created_at"`
	UpdatedAt            time.Time      `json:"updated_at"`
}

type Repository interface {
	CreatePendingWithOutbox(context.Context, APIKey, OutboxEvent) error
	ListByUser(context.Context, string) ([]APIKey, error)
	GetByIDAndUserID(context.Context, string, string) (APIKey, error)
	GetOperationByIDAndUserID(context.Context, string, string) (Operation, error)
	MarkDeliveryReadyAndActive(context.Context, Activation) error
	CompareAndConsumeDelivery(context.Context, string, string, time.Time) (bool, error)
	RequestRevocationWithOutbox(context.Context, string, string, OutboxEvent, time.Time) (APIKey, error)
	RequestRecoveryWithOutbox(context.Context, string, string, OutboxEvent, time.Time) (bool, error)
}

// DeliveryStore 在 delivery owner 内保证：先读取密文，claim 成功后才解密并删除。
type DeliveryStore interface {
	Consume(context.Context, APIKey, func() (bool, error)) ([]byte, error)
}

// UnavailableDeliveryStore 在 Batch C 接入 Redis delivery 前保持 fail-closed。
type UnavailableDeliveryStore struct{}

func (UnavailableDeliveryStore) Consume(context.Context, APIKey, func() (bool, error)) ([]byte, error) {
	return nil, ErrDeliveryUnavailable
}

type OutboxEvent struct {
	ID              string
	Type            string
	ContractVersion string
	APIKeyID        string
	OperationID     string
	CreatedAt       time.Time
}

type Activation struct {
	APIKeyID          string
	OperationID       string
	KeyPrefix         string
	KeySuffix         string
	KeyHashSecure     string
	KeyHashLookup     string
	HMACVersion       string
	NewAPITokenID     string
	NewAPITokenName   string
	DeliveryExpiresAt time.Time
	UpdatedAt         time.Time
}

type Operation struct {
	APIKey          APIKey          `json:"api_key"`
	OperationStatus OperationStatus `json:"operation_status"`
}

type LookupEntry struct {
	APIKeyID string `json:"api_key_id"`
	UserID   string `json:"user_id"`
	Status   Status `json:"status"`
}

// GatewaySnapshot 是网关鉴权缓存的最小权威投影，不包含 API Key 明文或 bcrypt 哈希。
type GatewaySnapshot struct {
	APIKeyID    string
	UserID      string
	LookupHash  string
	HMACVersion string
	Status      Status
}

type GatewaySnapshotSource interface {
	ListGatewaySnapshots(context.Context, string, int) ([]GatewaySnapshot, error)
}

type GatewayStore interface {
	ReplaceAll(context.Context, []GatewaySnapshot) error
}

// GatewayReconciler 在 ready 门关闭期间重建所有鉴权条目，避免遗留条目被继续放行。
type GatewayReconciler struct {
	Source   GatewaySnapshotSource
	Store    GatewayStore
	PageSize int
}

func (r GatewayReconciler) RunOnce(ctx context.Context) (int, error) {
	if r.Source == nil || r.Store == nil {
		return 0, errors.New("gateway reconciliation source and store are required")
	}
	limit := r.PageSize
	if limit <= 0 {
		limit = 500
	}
	all := make([]GatewaySnapshot, 0, limit)
	after := ""
	for {
		snapshots, err := r.Source.ListGatewaySnapshots(ctx, after, limit)
		if err != nil {
			return len(all), err
		}
		all = append(all, snapshots...)
		if len(snapshots) < limit {
			break
		}
		after = snapshots[len(snapshots)-1].APIKeyID
		select {
		case <-ctx.Done():
			return len(all), ctx.Err()
		default:
		}
	}
	if err := r.Store.ReplaceAll(ctx, all); err != nil {
		return len(all), err
	}
	return len(all), nil
}
