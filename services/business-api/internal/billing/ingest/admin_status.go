package ingest

import (
	"context"
	"errors"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

type StatusReader interface {
	ReadState(context.Context, string) (State, error)
}

type AdminStatusService struct {
	reader StatusReader
	now    func() time.Time
}

type AdminStatusView struct {
	Source                string     `json:"source"`
	Initialized           bool       `json:"initialized"`
	ObservedAt            time.Time  `json:"observed_at"`
	Watermark             *Cursor    `json:"watermark,omitempty"`
	WatermarkAgeSeconds   *int64     `json:"watermark_age_seconds,omitempty"`
	LastSuccessAt         *time.Time `json:"last_success_at,omitempty"`
	LastSuccessAgeSeconds *int64     `json:"last_success_age_seconds,omitempty"`
	LastSweepAt           *time.Time `json:"last_sweep_at,omitempty"`
}

func NewAdminStatusService(reader StatusReader) (*AdminStatusService, error) {
	if reader == nil {
		return nil, billing.ErrValidation
	}
	return &AdminStatusService{reader: reader, now: time.Now}, nil
}

func (s *AdminStatusService) Status(ctx context.Context) (AdminStatusView, error) {
	now := s.now().UTC()
	view := AdminStatusView{Source: DefaultSource, ObservedAt: now}
	state, err := s.reader.ReadState(ctx, DefaultSource)
	if errors.Is(err, billing.ErrNotFound) {
		return view, nil
	}
	if err != nil {
		return AdminStatusView{}, err
	}
	view.Initialized = true
	view.Watermark = state.Watermark
	view.LastSuccessAt = state.LastSuccess
	view.LastSweepAt = state.LastSweep
	if state.Watermark != nil {
		age := nonNegativeAgeSeconds(now, state.Watermark.CreatedAt)
		view.WatermarkAgeSeconds = &age
	}
	if state.LastSuccess != nil {
		age := nonNegativeAgeSeconds(now, *state.LastSuccess)
		view.LastSuccessAgeSeconds = &age
	}
	return view, nil
}

func nonNegativeAgeSeconds(now, value time.Time) int64 {
	if value.After(now) {
		return 0
	}
	return int64(now.Sub(value) / time.Second)
}
