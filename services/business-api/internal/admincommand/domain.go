package admincommand

import (
	"context"
	"errors"
	"time"
)

var (
	ErrConflict = errors.New("admin command idempotency conflict")
	ErrNotFound = errors.New("admin command receipt not found")
)

// Outcome 描述管理命令回执状态；领域自身已有幂等键时不应重复使用此回执。
type Outcome string

const (
	OutcomeProcessing Outcome = "processing"
	OutcomeSucceeded  Outcome = "succeeded"
	OutcomeFailed     Outcome = "failed"
)

// Receipt 绑定操作者、命令范围、请求哈希和结果，防止相同幂等键承载不同请求。
type Receipt struct {
	ID             string
	ActorUserID    string
	CommandScope   string
	IdempotencyKey string
	RequestHash    string
	ResourceType   string
	ResourceID     string
	Outcome        Outcome
	ResponseJSON   []byte
	ExpiresAt      time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Repository 只服务缺少领域级幂等 owner 的管理命令。
type Repository interface {
	Begin(ctx context.Context, receipt Receipt) (Receipt, error)
	ByKey(ctx context.Context, actorUserID, commandScope, idempotencyKey string) (Receipt, error)
	Complete(ctx context.Context, receiptID string, outcome Outcome, responseJSON []byte, at time.Time) (Receipt, error)
}
