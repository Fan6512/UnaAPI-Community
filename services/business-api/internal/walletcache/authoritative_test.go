package walletcache

import (
	"context"
	"errors"
	"testing"
)

type lockedFixture struct {
	current Snapshot
	err     error
}

func (f lockedFixture) WithWalletSnapshot(ctx context.Context, _ string, apply func(context.Context, Snapshot) error) error {
	if f.err != nil {
		return f.err
	}
	return apply(ctx, f.current)
}

func TestAuthoritativeStoreIgnoresOldPayloadAndPropagatesFailures(t *testing.T) {
	current := validSnapshot("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 3)
	old := current
	old.Version = 2
	old.Balance = "9.0000"
	cache := &recordingStore{}
	store := AuthoritativeStore{Source: lockedFixture{current: current}, Cache: cache}
	if _, err := store.Apply(context.Background(), old, "old"); err != nil {
		t.Fatal(err)
	}
	if len(cache.items) != 1 || cache.items[0].Version != 3 || cache.items[0].Balance != current.Balance {
		t.Fatal("old payload used as authority")
	}
	for _, tc := range []struct {
		name   string
		source LockedSource
		cache  *recordingStore
		hint   Snapshot
		want   error
	}{
		{"source failed", lockedFixture{err: context.DeadlineExceeded}, &recordingStore{}, old, context.DeadlineExceeded},
		{"cache failed", lockedFixture{current: current}, &recordingStore{err: context.Canceled}, old, context.Canceled},
		{"future event", lockedFixture{current: old}, &recordingStore{}, current, ErrVersionConflict},
		{"cache ahead of authority", lockedFixture{current: current}, &recordingStore{outcomes: []Outcome{OutcomeStale}}, old, ErrVersionConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (AuthoritativeStore{Source: tc.source, Cache: tc.cache}).Apply(context.Background(), tc.hint, "event")
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if tc.name == "source failed" && len(tc.cache.items) != 0 {
				t.Fatal("cache changed after source failure")
			}
		})
	}
}
