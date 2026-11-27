package channelmirror

import (
	"context"
	"errors"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"time"
)

var ErrRecoveryBlocked = errors.New("channel mirror recovery blocked; retained operation requires review")
var ErrRecoveryPending = errors.New("channel mirror prior operation recovered; current intent requires retry")

type Operation struct {
	ID        string
	ChannelID string
	Command   newapi.ApplyChannelCommand
	Complete  bool
}

func OperationAAD(channelID, operationID string) []byte {
	return []byte("una:channel-mirror:v1:" + channelID + ":" + operationID)
}

type OperationRepository interface {
	PrepareMirrorOperation(context.Context, string, uint64, secretbox.Keyring) (Operation, error)
	ConfirmMirrorOperation(context.Context, Operation, uint64) error
}

// BuildCommand 只在持久化准备阶段使用权威投影，HTTP 重试必须使用已保存的命令。
func BuildCommand(p channeladmin.MirrorProjection, ring secretbox.Keyring) (newapi.ApplyChannelCommand, error) {
	m, c := p.Mapping, p.Channel
	raw, err := ring.Open(secretbox.Sealed{KEKVersion: p.Envelope.KEKVersion, Nonce: p.Envelope.Nonce, Ciphertext: p.Envelope.Ciphertext}, channeladmin.CredentialAAD(c.ID))
	if err != nil {
		return newapi.ApplyChannelCommand{}, channeladmin.ErrCredentialMissing
	}
	defer clear(raw)
	command := newapi.NormalizeChannelCommand(newapi.ApplyChannelCommand{MappingID: m.ID, Model: m.Model, DesiredVersion: m.DesiredVersion, ChannelDesiredVersion: c.DesiredVersion, ChannelName: c.Name, Provider: c.Provider, AdapterType: c.AdapterType, BaseURL: c.BaseURL, Settings: c.Settings, Credential: string(raw), UpstreamModel: m.UpstreamModel, Priority: m.Priority, Weight: m.Weight, CostRatio: m.CostRatio.String(), Enabled: p.Serving && c.Status == "active" && string(m.Status) == "active"})
	if p.Pricing != nil {
		command.Enabled = command.Enabled && p.Pricing.Pricing.Status == billing.PricingActive && p.Pricing.Pricing.V1Status == billing.V1Enabled
	}
	if command.Enabled && p.Pricing != nil && p.Pricing.Pricing.Type == billing.TypeImage {
		contract, err := billing.ParseFixedImageContract(m.VerificationEvidence)
		if err != nil || !m.ImageProtocolRunnable() || contract.EffectiveUntil != nil || contract.EffectiveFrom.After(time.Now().UTC()) || contract.ChannelID != c.ID || contract.Supplier != c.Provider || contract.BaseURL != c.BaseURL || contract.UpstreamModel != m.UpstreamModel || c.Credential == nil || m.HasImageAdapterAttestation() && contract.CredentialFingerprint != c.Credential.SecretFingerprint || contract.Scope == "isolated_mock" && !billing.AllowMockImageContract() {
			command.Enabled = false
		}
	}
	if command.Enabled && p.Pricing != nil && ((p.Pricing.Pricing.Type == billing.TypeText && p.Pricing.Pricing.Unit == billing.PerToken) || (p.Pricing.Pricing.Type == billing.TypeImage && p.Pricing.Pricing.Unit == billing.PerImage)) {
		pricing, err := billing.BuildExecutionPricing(p.Pricing.Pricing, p.Pricing.Revision)
		if err != nil && command.Enabled {
			return newapi.ApplyChannelCommand{}, err
		}
		if err == nil {
			command.ExecutionPricing = &pricing
		}
	}
	return command, nil
}
