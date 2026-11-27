package channeladmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

var (
	ErrValidation              = errors.New("channel admin validation failed")
	ErrNotFound                = errors.New("channel admin record not found")
	ErrVersionConflict         = errors.New("channel admin version conflict")
	ErrPricingRevisionConflict = fmt.Errorf("%w: pricing revision changed", ErrVersionConflict)
	ErrIdempotencyConflict     = errors.New("channel admin idempotency conflict")
	ErrForbidden               = errors.New("channel admin write forbidden")
	ErrCredentialMissing       = errors.New("channel credential is missing")
	ErrLegacyReadOnly          = billing.ErrChannelLegacyReadOnly
	ErrAdoptionBlocked         = errors.New("legacy channel identity is unverified")
	ErrRoutingConflict         = billing.ErrOnboardingRoutingConflict
)

type Actor struct {
	UserID    string
	Role      string
	Assurance string
	RequestID string
	IP        string
}

type ImageConfirmation struct {
	Model                     string    `json:"model"`
	ChannelID                 string    `json:"channel_id"`
	ExpectedVersion           uint64    `json:"expected_version"`
	ExpectedPricingRevision   uint64    `json:"expected_pricing_revision"`
	ExpectedChannelVersion    uint64    `json:"expected_channel_version"`
	ExpectedCredentialVersion uint64    `json:"expected_credential_version"`
	ProcurementPrice          string    `json:"procurement_price"`
	PriceSource               string    `json:"price_source"`
	RulesSource               string    `json:"rules_source"`
	CapabilitySource          string    `json:"capability_source"`
	ContractVersion           string    `json:"contract_version"`
	EffectiveFrom             time.Time `json:"effective_from"`
	AllAllowedSizesConfirmed  bool      `json:"all_allowed_sizes_confirmed"`
	Reason                    string    `json:"reason"`
}

// SecretEnvelope 是共享 secretbox 的持久化格式；HTTP DTO 永远不包含该结构。
type SecretEnvelope struct {
	KEKVersion string `json:"kek_version"`
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
}

type CredentialMetadata struct {
	ChannelID         string    `json:"channel_id"`
	SecretKEKVersion  string    `json:"secret_kek_version"`
	SecretFingerprint string    `json:"secret_fingerprint"`
	Version           uint64    `json:"version"`
	UpdatedBy         *string   `json:"updated_by,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type OutboxSummary struct {
	Status       string     `json:"status"`
	Attempts     int        `json:"attempts"`
	LastEventAt  *time.Time `json:"last_event_at,omitempty"`
	DeadLettered bool       `json:"dead_lettered"`
}

type Channel struct {
	ID              string              `json:"id"`
	Name            string              `json:"name"`
	Provider        string              `json:"provider"`
	AdapterType     string              `json:"adapter_type"`
	BaseURL         string              `json:"base_url"`
	Region          string              `json:"region"`
	Settings        json.RawMessage     `json:"settings"`
	DefaultPriority int                 `json:"default_priority"`
	DefaultWeight   int                 `json:"default_weight"`
	Status          string              `json:"status"`
	DesiredVersion  uint64              `json:"desired_version"`
	SyncedVersion   *uint64             `json:"synced_version,omitempty"`
	CreatedBy       *string             `json:"created_by,omitempty"`
	CreatedAt       time.Time           `json:"created_at"`
	UpdatedAt       time.Time           `json:"updated_at"`
	Credential      *CredentialMetadata `json:"credential,omitempty"`
	MappingCount    int                 `json:"mapping_count"`
	Outbox          OutboxSummary       `json:"outbox"`
}

type ChannelQuery struct {
	Search   string
	Status   string
	Provider string
	Page     int
	PageSize int
}

type ChannelPage struct {
	Items    []Channel `json:"items"`
	Page     int       `json:"page"`
	PageSize int       `json:"page_size"`
	Total    int64     `json:"total"`
}

type ChannelInput struct {
	Name            string          `json:"name"`
	Provider        string          `json:"provider"`
	AdapterType     string          `json:"adapter_type"`
	BaseURL         string          `json:"base_url"`
	Region          string          `json:"region"`
	Settings        json.RawMessage `json:"settings"`
	DefaultPriority int             `json:"default_priority"`
	DefaultWeight   int             `json:"default_weight"`
	Status          string          `json:"status"`
}

type MappingInput struct {
	RequireOnboardingEvidence bool            `json:"require_onboarding_evidence,omitempty"`
	RequireConsistentRouting  bool            `json:"require_consistent_routing,omitempty"`
	ExpectedPricingRevision   uint64          `json:"expected_pricing_revision,omitempty"`
	Model                     string          `json:"model"`
	UpstreamModel             string          `json:"upstream_model"`
	Priority                  int64           `json:"priority"`
	Weight                    int64           `json:"weight"`
	CostRatio                 string          `json:"cost_ratio"`
	Status                    string          `json:"status"`
	VerificationEvidence      json.RawMessage `json:"verification_evidence"`
}

type MappingView struct {
	ModelState           billing.V1Status `json:"model_state,omitempty"`
	Serving              *bool            `json:"serving,omitempty"`
	ID                   string           `json:"id"`
	ChannelID            string           `json:"channel_id"`
	Model                string           `json:"model"`
	ChannelName          string           `json:"channel_name"`
	NewAPIChannelID      *uint64          `json:"mirror_channel_id,omitempty"`
	UpstreamModel        string           `json:"upstream_model"`
	Priority             int64            `json:"priority"`
	Weight               int64            `json:"weight"`
	CostRatio            string           `json:"cost_ratio"`
	Status               string           `json:"status"`
	DesiredVersion       uint64           `json:"desired_version"`
	SyncedVersion        *uint64          `json:"synced_version,omitempty"`
	VerificationEvidence json.RawMessage  `json:"verification_evidence,omitempty"`
	Outbox               OutboxSummary    `json:"outbox"`
	CreatedAt            time.Time        `json:"created_at"`
	UpdatedAt            time.Time        `json:"updated_at"`
}

type ChannelMutation struct {
	Kind                      string
	Channel                   Channel
	ExpectedVersion           uint64
	Envelope                  *SecretEnvelope
	Credential                *CredentialMetadata
	ExpectedCredentialVersion uint64
	Actor                     Actor
	Reason                    string
	IdempotencyKey            string
	RequestHash               string
	At                        time.Time
	Adoption                  *LegacyAdoption
	AdoptionKeyring           secretbox.Keyring
}

// LegacyAdoption is limited to an existing, fully synchronized single mapping.
type LegacyAdoption struct {
	MappingID              string `json:"mapping_id"`
	ExpectedMappingVersion uint64 `json:"expected_mapping_version"`
	RemoteChannelID        uint64 `json:"remote_channel_id"`
}

type MappingMutation struct {
	RequireOnboardingEvidence bool
	RequireConsistentRouting  bool
	ExpectedPricingRevision   uint64
	Create                    bool
	Mapping                   billing.ChannelMapping
	ExpectedVersion           uint64
	Actor                     Actor
	Reason                    string
	IdempotencyKey            string
	RequestHash               string
	At                        time.Time
}

// MirrorProjection 只在 worker 内部使用，事件 payload 仍仅包含 mapping ID/version。
type MirrorProjection struct {
	Mapping  billing.ChannelMapping
	Channel  Channel
	Envelope SecretEnvelope
	Serving  bool
	Pricing  *billing.VersionedModelPricing
	// SharedChannelID is a sibling's identity, never this Mapping's confirmation.
	SharedChannelID *uint64
}

type Repository interface {
	ListChannels(context.Context, ChannelQuery) (ChannelPage, error)
	GetChannel(context.Context, string) (Channel, error)
	GetCredentialEnvelope(context.Context, string) (SecretEnvelope, CredentialMetadata, error)
	ApplyChannelMutation(context.Context, ChannelMutation) (Channel, error)
	ListChannelMappings(context.Context, string) ([]MappingView, error)
	ApplyMappingMutation(context.Context, MappingMutation) (MappingView, error)
}
