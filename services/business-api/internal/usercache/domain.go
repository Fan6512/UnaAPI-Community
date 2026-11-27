package usercache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
)

const EventTypeStatusChanged = "user.status.changed"

var (
	ErrInvalidSnapshot = errors.New("invalid user gateway state snapshot")
	ErrVersionConflict = errors.New("user gateway state cache version conflict")
)

type Snapshot struct {
	UserID             string `json:"user_id"`
	Status             string `json:"status"`
	ProvisioningStatus string `json:"provisioning_status"`
	Version            uint64 `json:"version"`
}

type Outcome int

const (
	OutcomeApplied Outcome = iota + 1
	OutcomeReplay
	OutcomeStale
)

type Store interface {
	Apply(context.Context, Snapshot, string) (Outcome, error)
}

// LockedSource retains the user row lock until apply returns.
type LockedSource interface {
	WithUserSnapshot(context.Context, string, func(context.Context, Snapshot) error) error
}

type AuthoritativeStore struct {
	Source LockedSource
	Cache  Store
}

func (s AuthoritativeStore) Apply(ctx context.Context, hint Snapshot, eventID string) (Outcome, error) {
	if s.Source == nil || s.Cache == nil {
		return 0, errors.New("authoritative user source and cache are required")
	}
	if err := Validate(hint); err != nil {
		return 0, err
	}
	var outcome Outcome
	err := s.Source.WithUserSnapshot(ctx, hint.UserID, func(lockedCtx context.Context, current Snapshot) error {
		if err := Validate(current); err != nil {
			return err
		}
		if current.UserID != hint.UserID || current.Version < hint.Version ||
			current.Version == hint.Version && (current.Status != hint.Status || current.ProvisioningStatus != hint.ProvisioningStatus) {
			return ErrVersionConflict
		}
		var err error
		outcome, err = s.Cache.Apply(lockedCtx, current, eventID)
		if err == nil && outcome == OutcomeStale {
			return ErrVersionConflict
		}
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("apply authoritative user snapshot: %w", err)
	}
	return outcome, nil
}

type Consumer struct{ Store Store }

func (c Consumer) Handle(ctx context.Context, event outbox.Event) error {
	if c.Store == nil {
		return errors.New("user gateway state cache store is required")
	}
	if event.EventType != EventTypeStatusChanged {
		return fmt.Errorf("%w: %s", outbox.ErrUnknownEventType, event.EventType)
	}
	var snapshot Snapshot
	if err := json.Unmarshal(event.Payload, &snapshot); err != nil {
		return fmt.Errorf("decode user status event: %w", err)
	}
	if err := Validate(snapshot); err != nil {
		return err
	}
	_, err := c.Store.Apply(ctx, snapshot, event.ID)
	return err
}

func Validate(snapshot Snapshot) error {
	if strings.TrimSpace(snapshot.UserID) == "" || len(snapshot.UserID) > 32 || snapshot.Version == 0 {
		return ErrInvalidSnapshot
	}
	switch snapshot.Status {
	case "active", "suspended", "closed":
	default:
		return ErrInvalidSnapshot
	}
	switch snapshot.ProvisioningStatus {
	case "token_pending", "ready", "failed":
	default:
		return ErrInvalidSnapshot
	}
	return nil
}

type Source interface {
	ListUserSnapshots(context.Context, string, int) ([]Snapshot, error)
}

type Reconciler struct {
	Source   Source
	Store    Store
	PageSize int
}

func (r Reconciler) RunOnce(ctx context.Context) (int, error) {
	if r.Source == nil || r.Store == nil {
		return 0, errors.New("user reconciliation source and store are required")
	}
	limit := r.PageSize
	if limit <= 0 {
		limit = 500
	}
	after := ""
	total := 0
	for {
		snapshots, err := r.Source.ListUserSnapshots(ctx, after, limit)
		if err != nil {
			return total, fmt.Errorf("list user gateway state snapshots: %w", err)
		}
		for _, snapshot := range snapshots {
			if err := Validate(snapshot); err != nil {
				return total, err
			}
			if _, err := r.Store.Apply(ctx, snapshot, "reconcile"); err != nil {
				return total, fmt.Errorf("reconcile user %s: %w", snapshot.UserID, err)
			}
			total++
			after = snapshot.UserID
		}
		if len(snapshots) < limit {
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		default:
		}
	}
}
