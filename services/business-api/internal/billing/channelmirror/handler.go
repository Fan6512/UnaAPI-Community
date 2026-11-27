package channelmirror

import (
	"context"
	"errors"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

const EventTypeRequested = "billing.channel_mirror.requested"

type Requested struct {
	MappingID      string `json:"mapping_id"`
	DesiredVersion uint64 `json:"desired_version"`
}

type Repository = OperationRepository

type Handler struct {
	Repository Repository
	Adapter    newapi.ChannelAdapter
	Keyring    secretbox.Keyring
}

func (h Handler) Handle(ctx context.Context, event outbox.Event) error {
	if h.Repository == nil || h.Adapter == nil || h.Keyring.CurrentVersion() == "" {
		return errors.New("channel mirror dependencies are required")
	}
	request, err := DecodeRequested(event)
	if err != nil {
		return err
	}
	op, err := h.Repository.PrepareMirrorOperation(ctx, request.MappingID, request.DesiredVersion, h.Keyring)
	if err != nil {
		return err
	}
	if op.Complete {
		return nil
	}
	result, err := h.Adapter.ApplyChannel(ctx, op.Command)
	if err != nil {
		return err
	}
	if e := op.Command.ExecutionPricing; e != nil && e.IdentityRequired && !result.ExecutionGate.Matches(e) {
		return newapi.ErrInvalidResponse
	}
	if err = h.Repository.ConfirmMirrorOperation(ctx, op, result.ChannelID); err != nil {
		return err
	}
	// 帮助恢复旧操作不等于完成当前 Mapping 的新意图。
	if op.Command.MappingID != request.MappingID || op.Command.DesiredVersion != request.DesiredVersion {
		return ErrRecoveryPending
	}
	return nil
}
