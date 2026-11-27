package channelmirror

import (
	"context"
	"encoding/json"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
)

const PriceSwitchEvent = "billing.pricing_switch.advance"

type PriceSwitchAdvancer interface {
	AdvancePriceSwitch(context.Context, string, string) error
}
type PriceSwitchHandler struct{ Repository PriceSwitchAdvancer }

func (h PriceSwitchHandler) Handle(ctx context.Context, event outbox.Event) error {
	var payload struct {
		Receipt string `json:"receipt_id"`
		Model   string `json:"model"`
	}
	if h.Repository == nil || json.Unmarshal(event.Payload, &payload) != nil || payload.Receipt == "" || payload.Model == "" || event.AggregateID != payload.Model {
		return billing.ErrValidation
	}
	return h.Repository.AdvancePriceSwitch(ctx, payload.Receipt, payload.Model)
}
