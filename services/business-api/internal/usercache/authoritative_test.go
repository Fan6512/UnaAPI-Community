package usercache

import (
	"context"
	"errors"
	"testing"
)

type lockedFixture struct {
	current Snapshot
	err     error
}

func (f lockedFixture) WithUserSnapshot(ctx context.Context, _ string, apply func(context.Context, Snapshot) error) error {
	if f.err != nil {
		return f.err
	}
	return apply(ctx, f.current)
}

type resultCache struct {
	items   []Snapshot
	outcome Outcome
	err     error
}

func (c *resultCache) Apply(_ context.Context, s Snapshot, _ string) (Outcome, error) {
	c.items = append(c.items, s)
	return c.outcome, c.err
}

func TestAuthoritativeUserRefresh(t *testing.T) {
	current := Snapshot{UserID: "user", Status: "suspended", ProvisioningStatus: "ready", Version: 3}
	old := current
	old.Status, old.Version = "active", 2
	future := current
	future.Version = 4
	conflict := current
	conflict.Status = "active"
	provisionConflict := current
	provisionConflict.ProvisioningStatus = "failed"
	invalid := current
	invalid.Status = "unknown"
	other := current
	other.UserID = "other"
	for _, tc := range []struct {
		name                      string
		hint, authority           Snapshot
		sourceErr, cacheErr, want error
		outcome                   Outcome
		writes                    int
	}{
		{"expired old active", old, current, nil, nil, nil, OutcomeApplied, 1},
		{"duplicate", current, current, nil, nil, nil, OutcomeReplay, 1},
		{"authority failed", old, current, context.DeadlineExceeded, nil, context.DeadlineExceeded, 0, 0},
		{"cache failed", old, current, nil, context.Canceled, context.Canceled, 0, 1},
		{"future event", future, current, nil, nil, ErrVersionConflict, 0, 0},
		{"same version status conflict", conflict, current, nil, nil, ErrVersionConflict, 0, 0},
		{"same version provisioning conflict", provisionConflict, current, nil, nil, ErrVersionConflict, 0, 0},
		{"cache ahead of authority", old, current, nil, nil, ErrVersionConflict, OutcomeStale, 1},
		{"cache content conflict", old, current, nil, ErrVersionConflict, ErrVersionConflict, 0, 1},
		{"invalid authority", old, invalid, nil, nil, ErrInvalidSnapshot, 0, 0},
		{"wrong user", old, other, nil, nil, ErrVersionConflict, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := &resultCache{outcome: tc.outcome, err: tc.cacheErr}
			_, err := (AuthoritativeStore{Source: lockedFixture{current: tc.authority, err: tc.sourceErr}, Cache: cache}).Apply(context.Background(), tc.hint, "event")
			if !errors.Is(err, tc.want) || len(cache.items) != tc.writes {
				t.Fatalf("err=%v writes=%d", err, len(cache.items))
			}
			if len(cache.items) != 0 && cache.items[0] != tc.authority {
				t.Fatal("payload substituted for authority")
			}
		})
	}
}
