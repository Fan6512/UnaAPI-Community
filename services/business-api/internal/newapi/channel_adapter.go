package newapi

import (
	"context"
	"encoding/json"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

type ApplyChannelCommand struct {
	MappingID             string
	Model                 string
	DesiredVersion        uint64
	ChannelDesiredVersion uint64
	ChannelID             *uint64
	ChannelName           string
	Provider              string
	AdapterType           string
	BaseURL               string
	Settings              json.RawMessage
	Credential            string
	UpstreamModel         string
	Priority              int64
	Weight                int64
	CostRatio             string
	Enabled               bool
	ExecutionPricing      *billing.ExecutionPricing `json:",omitempty"`
}

type AppliedChannel struct {
	ExecutionGate *billing.ExecutionGateProof
	ChannelID     uint64
}

// ChannelAdapter 独立于 Token Adapter，避免两类 NewAPI 契约互相扩张。
type ChannelAdapter interface {
	ApplyChannel(context.Context, ApplyChannelCommand) (AppliedChannel, error)
}

type DisabledChannelAdapter struct{}

func (DisabledChannelAdapter) ApplyChannel(context.Context, ApplyChannelCommand) (AppliedChannel, error) {
	return AppliedChannel{}, ErrNotConfigured
}
