package billing

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var (
	ErrChannelLegacyReadOnly    = errors.New("legacy channel is read-only until adoption")
	ErrValidation               = errors.New("billing validation failed")
	ErrNotFound                 = errors.New("billing record not found")
	ErrAmountOverflow           = errors.New("billing amount exceeds column precision")
	ErrStateTransition          = errors.New("billing state transition rejected")
	ErrExecutionPricingIdentity = fmt.Errorf("%w: text per_token category requires a new model identity", ErrStateTransition)
	ErrAlreadyBilled            = errors.New("request log is already billed")
	ErrVersionConflict          = errors.New("channel mapping version conflict")
	ErrInvalidCursor            = errors.New("invalid billing cursor")
)

// Price stores millionths of one yuan and matches DECIMAL(*,6) columns.
// Selling prices (DECIMAL(10,6)) are bounded by MaxUnitPrice; per-request
// cost columns (DECIMAL(12,6)) by MaxCost. All arithmetic stays in integers.
type Price int64

const (
	MaxUnitPrice Price = 9_999_999_999   // 9,999.999999 yuan
	MaxCost      Price = 999_999_999_999 // 999,999.999999 yuan
	priceScale         = 1_000_000
	maxTokens          = int64(1) << 31 // fail-closed bound for token counters
)

// Quota mirrors DECIMAL(18,6): the dimensionless NewAPI cost-audit value.
// It never converts into wallet money.
type Quota int64

const MaxQuota Quota = 999_999_999_999_999_999

// Ratio stores ten-thousandths and matches DECIMAL(6,4). Cache-hit ratios
// are bounded to [0,1]; channel cost ratios to (0,99.9999].
type Ratio int64

const (
	ratioScale         = 10_000
	FullPrice    Ratio = ratioScale // cache_hit_ratio 1.0000: no discount
	maxCostRatio Ratio = 999_999
)

func parseFixed(value string, decimals int, maxWhole int64) (int64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, ErrValidation
	}
	sign := int64(1)
	if value[0] == '-' {
		sign = -1
		value = value[1:]
	} else if value[0] == '+' {
		value = value[1:]
	}
	parts := strings.Split(value, ".")
	if len(parts) > 2 || parts[0] == "" {
		return 0, ErrValidation
	}
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || whole > maxWhole {
		return 0, ErrValidation
	}
	fraction := ""
	if len(parts) == 2 {
		fraction = parts[1]
	}
	if len(fraction) > decimals {
		return 0, ErrValidation
	}
	for len(fraction) < decimals {
		fraction += "0"
	}
	frac := int64(0)
	if fraction != "" {
		frac, err = strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return 0, ErrValidation
		}
	}
	scale := int64(1)
	for i := 0; i < decimals; i++ {
		scale *= 10
	}
	return sign * (whole*scale + frac), nil
}

func formatFixed(value int64, decimals int) string {
	sign := ""
	if value < 0 {
		sign = "-"
		value = -value
	}
	scale := int64(1)
	for i := 0; i < decimals; i++ {
		scale *= 10
	}
	return fmt.Sprintf("%s%d.%0*d", sign, value/scale, decimals, value%scale)
}

// ParsePrice reads a DECIMAL(*,6) string bounded by max (MaxUnitPrice or MaxCost).
func ParsePrice(value string, max Price) (Price, error) {
	raw, err := parseFixed(value, 6, int64(max)/priceScale)
	if err != nil {
		return 0, err
	}
	price := Price(raw)
	if price > max || price < -max {
		return 0, ErrValidation
	}
	return price, nil
}

func (p Price) String() string { return formatFixed(int64(p), 6) }

func ParseQuota(value string) (Quota, error) {
	raw, err := parseFixed(value, 6, int64(MaxQuota)/priceScale)
	if err != nil {
		return 0, err
	}
	quota := Quota(raw)
	if quota > MaxQuota || quota < -MaxQuota {
		return 0, ErrValidation
	}
	return quota, nil
}

func (q Quota) String() string { return formatFixed(int64(q), 6) }

func ParseRatio(value string) (Ratio, error) {
	raw, err := parseFixed(value, 4, int64(maxCostRatio)/ratioScale)
	if err != nil {
		return 0, err
	}
	if raw < 0 || raw > int64(maxCostRatio) {
		return 0, ErrValidation
	}
	return Ratio(raw), nil
}

func (r Ratio) String() string { return formatFixed(int64(r), 4) }

func NewID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate billing id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

type PricingType string

const (
	TypeText       PricingType = "text"
	TypeImage      PricingType = "image"
	TypeVideo      PricingType = "video"
	TypeEmbedding  PricingType = "embedding"
	TypeAudio      PricingType = "audio"
	TypeRerank     PricingType = "rerank"
	TypeModeration PricingType = "moderation"
)

type PricingUnit string

const (
	PerToken   PricingUnit = "per_token"
	PerImage   PricingUnit = "per_image"
	PerSecond  PricingUnit = "per_second"
	PerRequest PricingUnit = "per_request"
)

// V1Status gates model admission. `enabled` may only be set by an explicit
// administrative operation backed by Phase 0 verification evidence; nothing
// promotes a model automatically.
type V1Status string

const (
	V1Candidate    V1Status = "candidate"
	V1Enabled      V1Status = "enabled"
	V1Unsupported  V1Status = "unsupported"
	V1BlockedByPoC V1Status = "blocked_by_poc"
)

type PricingStatus string

const (
	PricingActive     PricingStatus = "active"
	PricingDeprecated PricingStatus = "deprecated"
)

var v1Transitions = map[V1Status][]V1Status{
	V1Candidate:    {V1Enabled, V1Unsupported, V1BlockedByPoC},
	V1Enabled:      {V1Unsupported, V1BlockedByPoC},
	V1Unsupported:  {V1Candidate},
	V1BlockedByPoC: {V1Candidate},
}

// CanTransitionV1 reports whether v1_status may move from `from` to `to`.
// Same-state writes are idempotent. There is no path that re-enables a model
// without passing through candidate (a fresh admission decision).
func CanTransitionV1(from, to V1Status) bool {
	if from == to {
		return true
	}
	for _, allowed := range v1Transitions[from] {
		if allowed == to {
			return true
		}
	}
	return false
}

type ModelPricing struct {
	SalesPolicy       *SalesPolicy
	ID                string
	Model             string
	DisplayName       string
	Provider          string
	Type              PricingType
	Unit              PricingUnit
	InputPrice        *Price
	OutputPrice       *Price
	UnitPrice         *Price
	CacheHitRatio     Ratio
	CostInputPrice    *Price
	CostOutputPrice   *Price
	CostUnitPrice     *Price
	CostCacheHitRatio *Ratio
	V1Status          V1Status
	Status            PricingStatus
	Serving           bool
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

func validSellingPrice(p *Price) bool { return p == nil || (*p >= 0 && *p <= MaxUnitPrice) }

func validCacheRatio(r Ratio) bool { return r >= 0 && r <= FullPrice }

func (m ModelPricing) Validate() error {
	if m.SalesPolicy != nil && (m.SalesPolicy.Validate() != nil || !(m.Type == TypeText && m.Unit == PerToken || m.Type == TypeImage && m.Unit == PerImage)) {
		return ErrValidation
	}
	if m.Model == "" || len(m.Model) > 100 || m.DisplayName == "" || len(m.DisplayName) > 100 || m.Provider == "" || len(m.Provider) > 50 {
		return fmt.Errorf("%w: model, display_name and provider are required within column bounds", ErrValidation)
	}
	switch m.Type {
	case TypeText, TypeImage, TypeVideo, TypeEmbedding, TypeAudio, TypeRerank, TypeModeration:
	default:
		return fmt.Errorf("%w: unknown pricing type %q", ErrValidation, m.Type)
	}
	switch m.V1Status {
	case V1Candidate, V1Enabled, V1Unsupported, V1BlockedByPoC:
	default:
		return fmt.Errorf("%w: unknown v1_status %q", ErrValidation, m.V1Status)
	}
	switch m.Status {
	case PricingActive, PricingDeprecated:
	default:
		return fmt.Errorf("%w: unknown status %q", ErrValidation, m.Status)
	}
	if !validSellingPrice(m.InputPrice) || !validSellingPrice(m.OutputPrice) || !validSellingPrice(m.UnitPrice) ||
		!validSellingPrice(m.CostInputPrice) || !validSellingPrice(m.CostOutputPrice) || !validSellingPrice(m.CostUnitPrice) {
		return fmt.Errorf("%w: prices must be within [0, %s]", ErrValidation, MaxUnitPrice)
	}
	if !validCacheRatio(m.CacheHitRatio) || (m.CostCacheHitRatio != nil && !validCacheRatio(*m.CostCacheHitRatio)) {
		return fmt.Errorf("%w: cache ratios must be within [0,1]", ErrValidation)
	}
	switch m.Unit {
	case PerToken:
		if m.InputPrice == nil || m.OutputPrice == nil {
			return fmt.Errorf("%w: per_token pricing requires input_price and output_price", ErrValidation)
		}
	case PerImage, PerSecond, PerRequest:
		if m.UnitPrice == nil {
			return fmt.Errorf("%w: %s pricing requires unit_price", ErrValidation, m.Unit)
		}
	default:
		return fmt.Errorf("%w: unknown pricing_unit %q", ErrValidation, m.Unit)
	}
	return nil
}

type ModelCapabilities struct {
	ID                      string
	Model                   string
	SupportsVision          bool
	SupportsFunctionCalling bool
	SupportsJSONMode        bool
	SupportsThinking        bool
	SupportsStreaming       bool
	MaxContext              int64
	APIFormat               string
	UpdatedAt               time.Time
}

func (c ModelCapabilities) Validate() error {
	if c.Model == "" || len(c.Model) > 100 {
		return fmt.Errorf("%w: capabilities model is required within 100 chars", ErrValidation)
	}
	if c.MaxContext <= 0 || c.MaxContext > int64(^uint32(0)) {
		return fmt.Errorf("%w: max_context out of range", ErrValidation)
	}
	if c.APIFormat != "openai" && c.APIFormat != "custom" {
		return fmt.Errorf("%w: unknown api_format %q", ErrValidation, c.APIFormat)
	}
	return nil
}

type MappingStatus string

const (
	MappingActive   MappingStatus = "active"
	MappingDisabled MappingStatus = "disabled"
)

// ChannelMapping is the Business-side channel authority. The NewAPI channel
// config is a mirror: drift is derived from desired_version vs synced_version
// and per-event execution state lives only in outbox_events (ADR-0003).
type ChannelMapping struct {
	ID                   string
	ChannelID            string
	Model                string
	ChannelName          string
	NewAPIChannelID      *uint64
	UpstreamModel        string
	Priority             int64
	Weight               int64
	CostRatio            Ratio
	Status               MappingStatus
	DesiredVersion       uint64
	SyncedVersion        *uint64
	VerificationEvidence json.RawMessage
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

func (m ChannelMapping) Validate() error {
	if m.Model == "" || len(m.Model) > 100 || m.ChannelName == "" || len(m.ChannelName) > 100 || m.UpstreamModel == "" || len(m.UpstreamModel) > 150 {
		return fmt.Errorf("%w: model, channel_name and upstream_model are required within column bounds", ErrValidation)
	}
	if m.Priority < 0 || m.Weight < 1 {
		return fmt.Errorf("%w: priority must be >= 0 and weight >= 1", ErrValidation)
	}
	if m.CostRatio <= 0 || m.CostRatio > maxCostRatio {
		return fmt.Errorf("%w: cost_ratio must be within (0, 99.9999]", ErrValidation)
	}
	if m.Status != MappingActive && m.Status != MappingDisabled {
		return fmt.Errorf("%w: unknown mapping status %q", ErrValidation, m.Status)
	}
	if len(m.VerificationEvidence) > 0 && !json.Valid(m.VerificationEvidence) {
		return fmt.Errorf("%w: verification_evidence must be valid JSON", ErrValidation)
	}
	return m.validateImageEvidence()
}

type RequestType string

const (
	RequestChat               RequestType = "chat"
	RequestImage              RequestType = "image"
	RequestVideo              RequestType = "video"
	RequestEmbedding          RequestType = "embedding"
	RequestAudioSpeech        RequestType = "audio_speech"
	RequestAudioTranscription RequestType = "audio_transcription"
	RequestRerank             RequestType = "rerank"
	RequestModeration         RequestType = "moderation"
	RequestOther              RequestType = "other"
)

type RequestStatus string

const (
	RequestSuccess RequestStatus = "success"
	RequestFailed  RequestStatus = "failed"
	RequestTimeout RequestStatus = "timeout"
)

// RequestLog is one usage fact. NewAPILogID is the idempotency backbone:
// overlapping /api/log pulls insert-or-noop on its unique key. Snapshots are
// the only lawful billing basis; current model_pricing never recomputes
// history. Error fields hold redacted summaries only.
type RequestLog struct {
	RequestPriceSnapshot *RequestPriceSnapshot
	// 仅用于队列读取时携带可定位的解码失败，不持久化或输出，禁止据部分金额结算。
	SettlementError          error `json:"-"`
	ID                       string
	NewAPILogID              string
	UserID                   string
	APIKeyID                 string
	NewAPITokenID            string
	Model                    string
	UpstreamModel            string
	ChannelID                *uint64
	ChannelName              string
	Provider                 string
	RequestType              RequestType
	PromptTokens             *int64
	CachedPromptTokens       *int64
	UncachedPromptTokens     *int64
	CompletionTokens         *int64
	ImageCount               *int64
	ImageBillingSnapshot     *ImageBillingSnapshot
	InputPriceSnapshot       *Price
	CachedInputPriceSnapshot *Price
	OutputPriceSnapshot      *Price
	UnitPriceSnapshot        *Price
	Cost                     Price
	UpstreamCost             *Price
	GrossMargin              *Price
	NewAPIQuota              *Quota
	IsBilled                 bool
	BilledAt                 *time.Time
	LatencyMS                int64
	Status                   RequestStatus
	ErrorCode                string
	ErrorMessage             string
	PromptHash               string
	CreatedAt                time.Time
}

func validTokenCount(v *int64) bool { return v == nil || (*v >= 0 && *v <= maxTokens) }

func (l RequestLog) Validate() error {
	if l.SettlementError != nil {
		return l.SettlementError
	}
	if l.RequestPriceSnapshot != nil {
		if err := l.RequestPriceSnapshot.ValidateLog(l); err != nil {
			return err
		}
	}
	if l.RequestType == RequestImage || l.ImageBillingSnapshot != nil {
		if err := l.ImageBillingSnapshot.ValidateLog(l); err != nil {
			return err
		}
	}
	if l.NewAPILogID == "" || len(l.NewAPILogID) > 64 {
		return fmt.Errorf("%w: newapi_log_id is required within 64 chars", ErrValidation)
	}
	if l.UserID == "" || len(l.UserID) > 32 || l.APIKeyID == "" || len(l.APIKeyID) > 32 {
		return fmt.Errorf("%w: user_id and api_key_id are required within 32 chars", ErrValidation)
	}
	if l.Model == "" || len(l.Model) > 100 || len(l.UpstreamModel) > 100 || len(l.ChannelName) > 100 || len(l.Provider) > 50 || len(l.NewAPITokenID) > 64 {
		return fmt.Errorf("%w: model/channel/provider fields exceed column bounds", ErrValidation)
	}
	switch l.RequestType {
	case RequestChat, RequestImage, RequestVideo, RequestEmbedding, RequestAudioSpeech, RequestAudioTranscription, RequestRerank, RequestModeration, RequestOther:
	default:
		return fmt.Errorf("%w: unknown request_type %q", ErrValidation, l.RequestType)
	}
	switch l.Status {
	case RequestSuccess, RequestFailed, RequestTimeout:
	default:
		return fmt.Errorf("%w: unknown request status %q", ErrValidation, l.Status)
	}
	if !validTokenCount(l.PromptTokens) || !validTokenCount(l.CachedPromptTokens) || !validTokenCount(l.UncachedPromptTokens) || !validTokenCount(l.CompletionTokens) || !validTokenCount(l.ImageCount) {
		return fmt.Errorf("%w: token counters must be within [0, 2^31]", ErrValidation)
	}
	if l.PromptTokens != nil && l.CachedPromptTokens != nil {
		if *l.CachedPromptTokens > *l.PromptTokens {
			return fmt.Errorf("%w: cached_prompt_tokens exceeds prompt_tokens", ErrValidation)
		}
		if l.UncachedPromptTokens != nil && *l.UncachedPromptTokens != *l.PromptTokens-*l.CachedPromptTokens {
			return fmt.Errorf("%w: uncached_prompt_tokens is inconsistent", ErrValidation)
		}
	}
	if !validSellingPrice(l.InputPriceSnapshot) || !validSellingPrice(l.CachedInputPriceSnapshot) || !validSellingPrice(l.OutputPriceSnapshot) || !validSellingPrice(l.UnitPriceSnapshot) {
		return fmt.Errorf("%w: price snapshots must be within [0, %s]", ErrValidation, MaxUnitPrice)
	}
	if l.Cost < 0 || l.Cost > MaxCost {
		return fmt.Errorf("%w: cost must be within [0, %s]", ErrValidation, MaxCost)
	}
	if l.UpstreamCost != nil && (*l.UpstreamCost < 0 || *l.UpstreamCost > MaxCost) {
		return fmt.Errorf("%w: upstream_cost out of range", ErrValidation)
	}
	if l.GrossMargin != nil && (*l.GrossMargin < -MaxCost || *l.GrossMargin > MaxCost) {
		return fmt.Errorf("%w: gross_margin out of range", ErrValidation)
	}
	if l.NewAPIQuota != nil && (*l.NewAPIQuota < -MaxQuota || *l.NewAPIQuota > MaxQuota) {
		return fmt.Errorf("%w: newapi_quota out of range", ErrValidation)
	}
	if l.LatencyMS < 0 || l.LatencyMS > int64(^uint32(0)) {
		return fmt.Errorf("%w: latency_ms out of range", ErrValidation)
	}
	if len(l.ErrorCode) > 64 || len(l.ErrorMessage) > 255 || len(l.PromptHash) > 64 {
		return fmt.Errorf("%w: error/hash fields exceed column bounds", ErrValidation)
	}
	return nil
}

// LogCursor pages ListByUser with the same (created_at, id) stable ordering
// used by wallet transactions.
type LogCursor struct {
	CreatedAt time.Time
	ID        string
}

type PricingRepository interface {
	// UpsertPricing validates the aggregate, enforces CanTransitionV1 against
	// the stored row, and inserts or updates by unique model.
	UpsertPricing(ctx context.Context, pricing ModelPricing) (ModelPricing, error)
	GetPricingByModel(ctx context.Context, model string) (ModelPricing, error)
	// GetEnabledPricing 只返回 active + enabled + serving 且存在 active mapping 的价格。
	GetEnabledPricing(ctx context.Context, model string) (ModelPricing, error)
	// ListEnabledPricing returns models currently visible and routable in the
	// public catalog.
	ListEnabledPricing(ctx context.Context) ([]ModelPricing, error)
}

type CapabilitiesRepository interface {
	UpsertCapabilities(ctx context.Context, capabilities ModelCapabilities) (ModelCapabilities, error)
	GetCapabilitiesByModel(ctx context.Context, model string) (ModelCapabilities, error)
}

type ChannelMappingRepository interface {
	CreateMapping(ctx context.Context, mapping ChannelMapping) (ChannelMapping, error)
	// UpdateMappingDesired rewrites desired fields and bumps desired_version by
	// one, guarded by the caller-observed version (optimistic concurrency).
	UpdateMappingDesired(ctx context.Context, mapping ChannelMapping) (ChannelMapping, error)
	// MarkMappingSynced records a mirror confirmation for exactly the current
	// desired_version; stale confirmations must not overwrite newer intent.
	MarkMappingSynced(ctx context.Context, id string, version uint64) error
	ListMappingsByModel(ctx context.Context, model string) ([]ChannelMapping, error)
}

type RequestLogRepository interface {
	// InsertIdempotent inserts the log or, when newapi_log_id already exists,
	// returns the stored row untouched with inserted=false.
	InsertIdempotent(ctx context.Context, log RequestLog) (stored RequestLog, inserted bool, err error)
	// MarkBilled flips is_billed false->true exactly once (CAS); a second call
	// fails with ErrAlreadyBilled and never reopens the flag.
	MarkBilled(ctx context.Context, id string, billedAt time.Time) error
	ListByUser(ctx context.Context, userID string, limit int, cursor *LogCursor) ([]RequestLog, error)
	// ListUnbilled 按稳定 user_id 轮转，每用户仅取 created_at,id 最早的未结算事实。
	ListUnbilled(ctx context.Context, limit int, afterUser ...string) ([]RequestLog, error)
}
