package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

var (
	ErrSourceContract       = errors.New("billing log source contract violated")
	ErrSourceDrift          = errors.New("billing log source row drifted")
	ErrHistoryWindow        = errors.New("billing source coverage exceeds automatic query window")
	ErrUnattributed         = errors.New("billing log cannot be attributed")
	ErrAliasMissing         = errors.New("billing model alias missing")
	ErrChannelMissing       = errors.New("billing channel mapping missing")
	ErrPricingMissing       = errors.New("billing pricing snapshot missing")
	ErrCapabilitiesMissing  = errors.New("billing capabilities missing")
	ErrImageContractUnknown = errors.New("image billing contract unknown")
)

const DefaultSource = "newapi"

type HoldReason string

const (
	HoldUnattributed         HoldReason = "unattributed"
	HoldAliasMissing         HoldReason = "alias_missing"
	HoldChannelMissing       HoldReason = "channel_missing"
	HoldPricingMissing       HoldReason = "pricing_missing"
	HoldCapabilitiesMissing  HoldReason = "capabilities_missing"
	HoldMalformed            HoldReason = "malformed"
	HoldImageContractPending HoldReason = "image_contract_pending"
)

type Cursor struct {
	CreatedAt time.Time `json:"created_at"`
	ID        string    `json:"id"`
}

func (c Cursor) Valid() bool {
	return !c.CreatedAt.IsZero() && c.ID != "" && len(c.ID) <= 64
}

func CompareCursor(left, right Cursor) int {
	if left.CreatedAt.Before(right.CreatedAt) {
		return -1
	}
	if left.CreatedAt.After(right.CreatedAt) {
		return 1
	}
	return strings.Compare(left.ID, right.ID)
}

type State struct {
	Source      string
	Watermark   *Cursor
	Overlap     time.Duration
	LastSuccess *time.Time
	LastSweep   *time.Time
}

type RawRow struct {
	IdentityRequired     bool                          `json:"identity_required,omitempty"`
	RequestPriceIdentity *billing.RequestPriceIdentity `json:"request_price_identity,omitempty"`
	ExecutionIdentity    *billing.ExecutionIdentity    `json:"execution_identity,omitempty"`
	ID                   string                        `json:"id"`
	CreatedAt            time.Time                     `json:"created_at"`
	TokenID              string                        `json:"token_id"`
	UpstreamModel        string                        `json:"upstream_model"`
	ChannelID            *uint64                       `json:"channel_id,omitempty"`
	ChannelName          string                        `json:"channel_name,omitempty"`
	RequestPath          string                        `json:"request_path,omitempty"`
	IsStream             bool                          `json:"is_stream"`
	PromptTokens         *int64                        `json:"prompt_tokens,omitempty"`
	CachedPromptTokens   *int64                        `json:"cached_prompt_tokens,omitempty"`
	CompletionTokens     *int64                        `json:"completion_tokens,omitempty"`
	ImageCount           *int64                        `json:"image_count,omitempty"`
	ImageFacts           *billing.ImageFacts           `json:"image_facts,omitempty"`
	RequestID            string                        `json:"request_id,omitempty"`
	PublicModel          string                        `json:"public_model,omitempty"`
	Quota                string                        `json:"quota,omitempty"`
	LatencyMS            int64                         `json:"latency_ms"`
	Status               billing.RequestStatus         `json:"status"`
	ErrorCode            string                        `json:"error_code,omitempty"`
}

type ParsedRow struct {
	Raw         RawRow
	RequestType billing.RequestType
	Quota       *billing.Quota
}

type Attribution struct {
	UserID   string
	APIKeyID string
}

type CatalogSnapshot struct {
	Model       string
	Provider    string
	ChannelName string
	ChannelID   *uint64
	CostRatio   billing.Ratio
	Pricing     billing.ModelPricing
}

type Hold struct {
	ID              string
	NewAPILogID     string
	Reason          HoldReason
	RedactedPayload json.RawMessage
	AttemptCount    uint32
	NextRetryAt     *time.Time
}

type PageRequest struct {
	Start time.Time
	End   time.Time
	After *Cursor
	Limit int
}

type Page struct {
	Rows       []RawRow
	NextCursor *Cursor
	HasMore    bool
	// HistoryKnown distinguishes a proven empty source from an older source contract.
	HistoryKnown bool
	HistoryStart *Cursor
}

type Source interface {
	ListBillingLogs(context.Context, PageRequest) (Page, error)
}

type Resolver interface {
	ResolveAttribution(context.Context, string) (Attribution, error)
	ResolveCatalog(context.Context, string, *uint64) (CatalogSnapshot, error)
}

type ImageBindingResolver interface {
	ResolveImageBinding(context.Context, string) (billing.ImageRequestBinding, error)
}

type FixedImageResolver interface {
	ResolveFixedImage(context.Context, RawRow) (billing.FixedImageSnapshot, error)
}
type StoredLogResolver interface {
	ResolveStoredRequestLog(context.Context, RawRow) (billing.RequestLog, bool, error)
}

type PricedRequestResolver interface {
	ResolvePricedRequest(context.Context, ParsedRow, Attribution) (billing.RequestLog, error)
}

type Repository interface {
	Resolver
	RecordSourceFailure(context.Context, string, *RawRow, time.Time) error
	LoadState(context.Context, string, time.Duration) (State, error)
	SaveState(context.Context, State, time.Time, bool) error
	StoreResolved(context.Context, billing.RequestLog, time.Time) (bool, error)
	StoreHold(context.Context, RawRow, HoldReason, json.RawMessage, time.Time) (bool, error)
	ListRetryableHolds(context.Context, time.Time, int) ([]Hold, error)
	MarkHoldRetry(context.Context, string, HoldReason, time.Time, uint32, time.Duration) error
}

func HoldReasonFor(err error) (HoldReason, bool) {
	switch {
	case errors.Is(err, ErrImageContractUnknown):
		return HoldImageContractPending, true
	case errors.Is(err, ErrUnattributed):
		return HoldUnattributed, true
	case errors.Is(err, ErrAliasMissing):
		return HoldAliasMissing, true
	case errors.Is(err, ErrChannelMissing):
		return HoldChannelMissing, true
	case errors.Is(err, ErrPricingMissing):
		return HoldPricingMissing, true
	case errors.Is(err, ErrCapabilitiesMissing):
		return HoldCapabilitiesMissing, true
	default:
		return "", false
	}
}

func ValidateConfig(source string, overlap time.Duration, pageSize, holdMaxRetry int) error {
	if strings.TrimSpace(source) == "" || len(source) > 64 {
		return fmt.Errorf("%w: ingest source 无效", billing.ErrValidation)
	}
	if overlap < time.Second || overlap > 24*time.Hour || pageSize < 1 || pageSize > 1000 || holdMaxRetry < 1 || holdMaxRetry > 1000 {
		return fmt.Errorf("%w: ingest overlap/page/retry 配置无效", billing.ErrValidation)
	}
	return nil
}
