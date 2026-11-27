package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var (
	ErrPricingRevisionConflict    = errors.New("model pricing revision conflict")
	ErrPricingIdempotencyConflict = errors.New("model pricing idempotency conflict")
	ErrAdminPricingForbidden      = errors.New("admin pricing write forbidden")
	ErrChannelVersionConflict     = errors.New("upstream channel version conflict")
	ErrPublicationUnavailable     = errors.New("model publication verifier is unavailable")
	ErrOnboardingRoutingConflict  = errors.New("onboarding channel routing conflict")
)

// PricingRevisionConflictError carries the server's current revision so a
// client can refresh its optimistic-lock token without an extra read.
type PricingRevisionConflictError struct {
	CurrentRevision uint64
}

func (e *PricingRevisionConflictError) Error() string { return ErrPricingRevisionConflict.Error() }
func (e *PricingRevisionConflictError) Unwrap() error { return ErrPricingRevisionConflict }

// ServingConvergenceError 表示模型意图已提交，但镜像仍由 outbox 收敛。
// HTTP 层应将其呈现为 202，而不是把已落库的紧急操作误报成 5xx。
type ServingConvergenceError struct {
	Model   string
	Pending int
}

func (e *ServingConvergenceError) Error() string {
	return fmt.Sprintf("serving mirror convergence timeout: model=%s pending=%d", e.Model, e.Pending)
}

// ServingMappingResult 是一次模型下架/恢复命令对单条镜像映射的结果。
// error_code 只使用稳定脱敏码，不透传 outbox 或上游原始错误。
type ServingMappingResult struct {
	MappingID       string  `json:"mapping_id"`
	NewAPIChannelID *uint64 `json:"newapi_channel_id"`
	Pushed          bool    `json:"pushed"`
	ErrorCode       string  `json:"error_code,omitempty"`
}

type ServingResult struct {
	State      string                 `json:"state"`
	Mappings   []ServingMappingResult `json:"mappings"`
	Converging bool                   `json:"converging"`
}

// VersionedModelPricing 组合当前价格与乐观锁修订号，不改变现有公开目录 DTO。
type VersionedModelPricing struct {
	PriceSwitchState       string
	EffectiveRevision      uint64
	PriceSwitchOperationID string
	Pricing                ModelPricing
	Revision               uint64
	ServingResult          *ServingResult `json:",omitempty"`
}

// ModelPricingRevision 是当前价格的只读历史快照；活跃价格仍由 model_pricing 唯一拥有。
type ModelPricingRevision struct {
	ID             string          `json:"id"`
	Model          string          `json:"model"`
	Revision       uint64          `json:"revision"`
	Snapshot       json.RawMessage `json:"snapshot"`
	ChangedBy      *string         `json:"changed_by,omitempty"`
	Reason         string          `json:"reason"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
}

// AdminPricingQuery 是管理端模型目录的有界分页条件。
type AdminPricingQuery struct {
	Search   string
	Status   PricingStatus
	Page     int
	PageSize int
}

// AdminPricingPage 返回当前活跃 owner 的分页投影，不从历史快照反推当前值。
type AdminPricingPage struct {
	Items    []VersionedModelPricing
	Page     int
	PageSize int
	Total    int64
}

// PricingActor 保存审计所需的管理员身份与可信请求元数据。
type PricingActor struct {
	UserID    string
	Role      string
	Assurance string
	RequestID string
	IP        string
}

// PricingMutation 是模型价格唯一写事务的输入。
type PricingMutation struct {
	Create           bool
	Pricing          ModelPricing
	ExpectedRevision uint64
	Actor            PricingActor
	Reason           string
	IdempotencyKey   string
	RequestHash      string
	At               time.Time
	Serving          *bool

	ImageCandidateMapping *ChannelMapping
	ManualImageContract   *FixedImageContract
}

// PricingRevisionRepository 只暴露历史读取；写入必须经过 AdminPricingRepository 的原子事务。
type PricingRevisionRepository interface {
	PricingRevisions(ctx context.Context, model string, limit int) ([]ModelPricingRevision, error)
}

// AdminPricingRepository 是 model_pricing、revision、audit 与幂等回执的单一事务 owner。
type AdminPricingRepository interface {
	PricingRevisionRepository
	ListAdminPricing(ctx context.Context, query AdminPricingQuery) (AdminPricingPage, error)
	GetAdminPricing(ctx context.Context, model string) (VersionedModelPricing, error)
	ApplyPricingMutation(ctx context.Context, mutation PricingMutation) (VersionedModelPricing, error)
	// ReplayServingMutation 在恢复连通性检查前回放已完成命令，避免同一幂等请求重复访问上游。
	ReplayServingMutation(context.Context, string, bool, string, string) (VersionedModelPricing, bool, error)
}

// ServingRetryRepository 只重新激活原 serving receipt 尚未完成的镜像事件；不改模型状态或 revision。
type ServingRetryRepository interface {
	RetryServingMirror(context.Context, string, string, bool, string) (VersionedModelPricing, error)
}

// ManualAdmissionRepository 复用正式准入事务，避免管理服务复制持久化逻辑。
type ManualAdmissionRepository interface {
	EnableCandidate(context.Context, AdmissionEnableCommand) error
}

type UpstreamModelVerifier interface {
	VerifyUpstreamModel(context.Context, string, string) (string, error)
}

// UpstreamModelConfigurationValidator checks configuration without claiming an upstream call succeeded.
type UpstreamModelConfigurationValidator interface {
	ValidateUpstreamModelConfiguration(context.Context, string, string) (string, error)
}

// ManualAdmissionInput 是管理员在完成 step-up 后提交的人工放行附加信息。
type ManualAdmissionInput struct {
	RequireConsistentRouting bool            `json:"require_consistent_routing,omitempty"`
	UpstreamModel            string          `json:"upstream_model"`
	ChannelID                string          `json:"channel_id"`
	NewAPIChannelID          *uint64         `json:"newapi_channel_id"`
	Priority                 int64           `json:"priority"`
	Weight                   int64           `json:"weight"`
	CostRatio                string          `json:"cost_ratio"`
	VerificationEvidence     json.RawMessage `json:"verification_evidence"`
	SupportsVision           bool            `json:"supports_vision"`
	SupportsFunctionCalling  bool            `json:"supports_function_calling"`
	SupportsJSONMode         bool            `json:"supports_json_mode"`
	SupportsThinking         bool            `json:"supports_thinking"`
	SupportsStreaming        bool            `json:"supports_streaming"`
	MaxContext               int64           `json:"max_context"`
	APIFormat                string          `json:"api_format"`
}

// UpstreamChannel 保存非敏感渠道配置及镜像漂移版本。
type UpstreamChannel struct {
	ID              string
	Name            string
	Provider        string
	AdapterType     string
	BaseURL         string
	Region          string
	Settings        json.RawMessage
	DefaultPriority int
	DefaultWeight   int
	Status          string
	DesiredVersion  uint64
	SyncedVersion   *uint64
	CreatedBy       *string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// ChannelCredentialMetadata 只暴露凭据状态与不可逆指纹，不暴露加密信封内容。
type ChannelCredentialMetadata struct {
	ChannelID         string
	SecretKEKVersion  string
	SecretFingerprint string
	Version           uint64
	UpdatedBy         *string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// ChannelAdminRepository 管理渠道元数据；模型映射继续由 channel_mappings owner 维护。
type ChannelAdminRepository interface {
	CreateChannel(ctx context.Context, channel UpstreamChannel, secretEnvelope []byte, metadata ChannelCredentialMetadata) error
	UpdateChannel(ctx context.Context, channel UpstreamChannel, expectedVersion uint64) (UpstreamChannel, error)
	ReplaceChannelCredential(ctx context.Context, channelID string, expectedVersion uint64, secretEnvelope []byte, metadata ChannelCredentialMetadata) (ChannelCredentialMetadata, error)
	ChannelCredentialMetadata(ctx context.Context, channelID string) (ChannelCredentialMetadata, error)
}
