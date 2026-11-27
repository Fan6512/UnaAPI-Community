package walletcache

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
)

type recordingStore struct {
	items    []Snapshot
	outcomes []Outcome
	err      error
}

func (s *recordingStore) Apply(_ context.Context, item Snapshot, _ string) (Outcome, error) {
	s.items = append(s.items, item)
	if s.err != nil {
		return 0, s.err
	}
	if len(s.outcomes) > 0 {
		value := s.outcomes[0]
		s.outcomes = s.outcomes[1:]
		return value, nil
	}
	return OutcomeApplied, nil
}

type pageSource struct {
	all   []Snapshot
	calls int
}

func (s *pageSource) ListWalletSnapshots(_ context.Context, after string, limit int) ([]Snapshot, error) {
	s.calls++
	start := 0
	if after != "" {
		for i, item := range s.all {
			if item.WalletID == after {
				start = i + 1
				break
			}
		}
	}
	end := start + limit
	if end > len(s.all) {
		end = len(s.all)
	}
	return append([]Snapshot(nil), s.all[start:end]...), nil
}

func validSnapshot(id string, version uint64) Snapshot {
	return Snapshot{UserID: "0123456789abcdef0123456789abcdef", WalletID: id, Balance: "1.0000", FreezeBalance: "0.0000", Version: version}
}

func TestConsumerValidatesPayload(t *testing.T) {
	store := &recordingStore{}
	payload, _ := json.Marshal(validSnapshot("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 1))
	event := outbox.Event{ID: "event", EventType: EventTypeBalanceChanged, Payload: payload}
	if err := (Consumer{Store: store}).Handle(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if len(store.items) != 1 {
		t.Fatalf("applied %d snapshots", len(store.items))
	}
	event.Payload = json.RawMessage(`{"user_id":"x"}`)
	if err := (Consumer{Store: store}).Handle(context.Background(), event); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("expected invalid snapshot, got %v", err)
	}
}

func TestReconcilerPagesAndRefreshesEveryWallet(t *testing.T) {
	source := &pageSource{all: []Snapshot{validSnapshot("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1", 1), validSnapshot("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa2", 2), validSnapshot("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa3", 3)}}
	store := &recordingStore{outcomes: []Outcome{OutcomeReplay, OutcomeReplay, OutcomeReplay}}
	count, err := (Reconciler{Source: source, Store: store, PageSize: 2}).RunOnce(context.Background())
	if err != nil || count != 3 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	if source.calls != 2 || len(store.items) != 3 {
		t.Fatalf("calls=%d applied=%d", source.calls, len(store.items))
	}
}

func TestDispatcherKeepsCommittedEventUntilCacheRecovers(t *testing.T) {
	at := time.Date(2026, 7, 12, 2, 0, 0, 0, time.UTC)
	payload, _ := json.Marshal(validSnapshot("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 1))
	events := outbox.NewMemoryStore(outbox.MemoryRecord{Event: outbox.Event{ID: "event-1", EventType: EventTypeBalanceChanged, Payload: payload, CreatedAt: at}, Status: "pending", AvailableAt: at})
	cache := &recordingStore{err: errors.New("redis down")}
	dispatcher := &outbox.Dispatcher{Store: events, WorkerID: "worker", Handlers: map[string]outbox.Handler{EventTypeBalanceChanged: Consumer{Store: cache}}, BaseBackoff: time.Second, Now: func() time.Time { return at }}
	if _, err := dispatcher.ProcessOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	record, _ := events.Record("event-1")
	if record.Status != "retry" {
		t.Fatalf("event lost after cache failure: id=%s status=%s attempts=%d", record.ID, record.Status, record.Attempts)
	}
	cache.err = nil
	at = at.Add(time.Second)
	if _, err := dispatcher.ProcessOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	record, _ = events.Record("event-1")
	if record.Status != "completed" || len(cache.items) != 2 {
		t.Fatalf("event did not recover: id=%s status=%s attempts=%d calls=%d", record.ID, record.Status, record.Attempts, len(cache.items))
	}
}
