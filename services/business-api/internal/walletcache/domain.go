package walletcache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

const EventTypeBalanceChanged = "wallet.balance.changed"

var (
	ErrInvalidSnapshot = errors.New("invalid wallet balance snapshot")
	ErrVersionConflict = errors.New("wallet cache version conflict")
)

type Snapshot struct {
	UserID        string `json:"user_id"`
	WalletID      string `json:"wallet_id"`
	TransactionID string `json:"transaction_id,omitempty"`
	TransactionNo string `json:"transaction_no,omitempty"`
	Balance       string `json:"balance"`
	FreezeBalance string `json:"freeze_balance"`
	Version       uint64 `json:"version"`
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

// LockedSource keeps the authoritative row locked until apply returns.
type LockedSource interface {
	WithWalletSnapshot(context.Context, string, func(context.Context, Snapshot) error) error
}

type AuthoritativeStore struct {
	Source LockedSource
	Cache  Store
}

func (s AuthoritativeStore) Apply(ctx context.Context, hint Snapshot, eventID string) (Outcome, error) {
	if s.Source == nil || s.Cache == nil {
		return 0, errors.New("authoritative wallet source and cache are required")
	}
	if err := Validate(hint); err != nil {
		return 0, err
	}
	var outcome Outcome
	err := s.Source.WithWalletSnapshot(ctx, hint.UserID, func(lockedCtx context.Context, current Snapshot) error {
		if err := Validate(current); err != nil {
			return err
		}
		if current.UserID != hint.UserID || current.WalletID != hint.WalletID || current.Version < hint.Version {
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
		return 0, fmt.Errorf("apply authoritative wallet snapshot: %w", err)
	}
	return outcome, nil
}

type Consumer struct{ Store Store }

func (c Consumer) Handle(ctx context.Context, event outbox.Event) error {
	if c.Store == nil {
		return errors.New("wallet cache store is required")
	}
	if event.EventType != EventTypeBalanceChanged {
		return fmt.Errorf("%w: %s", outbox.ErrUnknownEventType, event.EventType)
	}
	var snapshot Snapshot
	if err := json.Unmarshal(event.Payload, &snapshot); err != nil {
		return fmt.Errorf("decode wallet balance event: %w", err)
	}
	if err := Validate(snapshot); err != nil {
		return err
	}
	_, err := c.Store.Apply(ctx, snapshot, event.ID)
	return err
}

func Validate(snapshot Snapshot) error {
	snapshot.UserID = strings.TrimSpace(snapshot.UserID)
	snapshot.WalletID = strings.TrimSpace(snapshot.WalletID)
	if snapshot.UserID == "" || len(snapshot.UserID) > 32 || snapshot.WalletID == "" || len(snapshot.WalletID) > 32 || snapshot.Version == 0 {
		return ErrInvalidSnapshot
	}
	balance, err := wallet.ParseAmount(snapshot.Balance)
	if err != nil {
		return ErrInvalidSnapshot
	}
	frozen, err := wallet.ParseAmount(snapshot.FreezeBalance)
	if err != nil || frozen < 0 || balance > wallet.MaxAmount || balance < -wallet.MaxAmount {
		return ErrInvalidSnapshot
	}
	if balance.String() != snapshot.Balance || frozen.String() != snapshot.FreezeBalance {
		return ErrInvalidSnapshot
	}
	return nil
}

type Source interface {
	ListWalletSnapshots(context.Context, string, int) ([]Snapshot, error)
}

type Reconciler struct {
	Source   Source
	Store    Store
	PageSize int
}

func (r Reconciler) RunOnce(ctx context.Context) (int, error) {
	if r.Source == nil || r.Store == nil {
		return 0, errors.New("wallet reconciliation source and store are required")
	}
	limit := r.PageSize
	if limit <= 0 {
		limit = 500
	}
	after := ""
	total := 0
	for {
		snapshots, err := r.Source.ListWalletSnapshots(ctx, after, limit)
		if err != nil {
			return total, fmt.Errorf("list wallet snapshots: %w", err)
		}
		for _, snapshot := range snapshots {
			if err := Validate(snapshot); err != nil {
				return total, err
			}
			if _, err := r.Store.Apply(ctx, snapshot, "reconcile"); err != nil {
				return total, fmt.Errorf("reconcile wallet %s: %w", snapshot.WalletID, err)
			}
			total++
			after = snapshot.WalletID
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

func RunLoop(ctx context.Context, interval time.Duration, run func(context.Context) error) error {
	if interval <= 0 {
		return errors.New("interval must be positive")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := run(ctx); err != nil {
				return err
			}
		}
	}
}
