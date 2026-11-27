package apikey

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeDeliveryStore struct {
	mu      sync.Mutex
	secrets map[string][]byte
	err     error
	keep    bool
}

func (s *fakeDeliveryStore) Consume(_ context.Context, key APIKey, claim func() (bool, error)) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	secret, ok := s.secrets[key.ID]
	if !ok {
		return nil, ErrDeliveryNotFound
	}
	won, err := claim()
	if err != nil {
		return nil, err
	}
	if !won {
		return nil, ErrConflict
	}
	if !s.keep {
		delete(s.secrets, key.ID)
	}
	return append([]byte(nil), secret...), nil
}

func newTestService(t *testing.T, repo Repository, delivery DeliveryStore) *Service {
	t.Helper()
	service, err := NewService(repo, delivery)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestCreateQueuesProvisionWithoutSecretMaterial(t *testing.T) {
	repo := NewMemoryRepository()
	service := newTestService(t, repo, &fakeDeliveryStore{secrets: make(map[string][]byte)})
	operation, err := service.Create(context.Background(), "user-a", "生产环境")
	if err != nil {
		t.Fatal(err)
	}
	key := operation.APIKey
	if key.ID == "" || key.ProvisionOperationID == "" || operation.OperationStatus != OperationPending {
		t.Fatalf("unexpected operation: %+v", operation)
	}
	if key.Status != StatusPending || key.DeliveryStatus != DeliveryNotReady {
		t.Fatalf("unexpected pending state: %+v", key)
	}
	if key.KeyPrefix != "" || key.KeySuffix != "" || key.KeyHashSecure != "" || key.KeyHashLookup != "" || key.NewAPITokenID != "" {
		t.Fatalf("pending API Key contains secret or upstream material: %+v", key)
	}
	if !repo.HasOutboxEvent(key.ID, EventProvisionRequested) {
		t.Fatal("provision outbox event missing")
	}
}

func TestGetAndListAreOwnerScoped(t *testing.T) {
	repo := NewMemoryRepository()
	service := newTestService(t, repo, &fakeDeliveryStore{secrets: make(map[string][]byte)})
	created, err := service.Create(context.Background(), "user-a", "default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Get(context.Background(), "user-b", created.APIKey.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ownership bypass: %v", err)
	}
	operation, err := service.Get(context.Background(), "user-a", created.APIKey.ID)
	if err != nil || operation.OperationStatus != OperationPending {
		t.Fatalf("owner status failed: %v %+v", err, operation)
	}
	keys, err := service.List(context.Background(), "user-a")
	if err != nil || len(keys) != 1 || keys[0].ID != created.APIKey.ID {
		t.Fatalf("owner list failed: %v %+v", err, keys)
	}
}

func TestConsumeHasSingleWinnerAndNeverReopens(t *testing.T) {
	now := time.Date(2026, 7, 14, 1, 0, 0, 0, time.UTC)
	repo := NewMemoryRepository()
	key := activateMemoryKey(t, repo, now)
	// 模拟 Redis 删除失败：envelope 仍在，但 MySQL consumed 状态绝不能重开。
	delivery := &fakeDeliveryStore{secrets: map[string][]byte{key.ID: []byte("sk-una-once")}, keep: true}
	service := newTestService(t, repo, delivery)
	service.now = func() time.Time { return now }

	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			secret, err := service.Consume(context.Background(), key.UserID, key.ID)
			if err == nil && string(secret) != "sk-una-once" {
				err = errors.New("unexpected secret")
			}
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	winners := 0
	conflicts := 0
	for err := range results {
		switch {
		case err == nil:
			winners++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			t.Fatalf("unexpected consume error: %v", err)
		}
	}
	if winners != 1 || conflicts != 1 {
		t.Fatalf("want one winner and one conflict, got winners=%d conflicts=%d", winners, conflicts)
	}
	stored, err := repo.GetByIDAndUserID(context.Background(), key.ID, key.UserID)
	if err != nil || stored.DeliveryStatus != DeliveryConsumed {
		t.Fatalf("delivery reopened after consume: %v %+v", err, stored)
	}
}

func TestConsumeMissingDeliveryRequestsRecoveryWithoutConsuming(t *testing.T) {
	now := time.Date(2026, 7, 14, 1, 0, 0, 0, time.UTC)
	repo := NewMemoryRepository()
	key := activateMemoryKey(t, repo, now)
	service := newTestService(t, repo, &fakeDeliveryStore{secrets: make(map[string][]byte)})
	service.now = func() time.Time { return now }
	for range 2 {
		if _, err := service.Consume(context.Background(), key.UserID, key.ID); !errors.Is(err, ErrSecretRecoveryPending) {
			t.Fatalf("unexpected recovery result: %v", err)
		}
	}
	stored, err := repo.GetByIDAndUserID(context.Background(), key.ID, key.UserID)
	if err != nil || stored.DeliveryStatus != DeliveryReady {
		t.Fatalf("missing delivery was consumed: %v %+v", err, stored)
	}
	if !repo.HasOutboxEvent(key.ID, EventRecoveryRequested) {
		t.Fatal("recovery outbox event missing")
	}
	if count := repo.OutboxEventCount(key.ID, EventRecoveryRequested); count != 1 {
		t.Fatalf("want one merged recovery event, got %d", count)
	}
}

func TestConsumeRejectsExpiredAndUnavailableDelivery(t *testing.T) {
	now := time.Date(2026, 7, 14, 1, 0, 0, 0, time.UTC)
	repo := NewMemoryRepository()
	key := activateMemoryKey(t, repo, now.Add(-20*time.Minute))
	service := newTestService(t, repo, UnavailableDeliveryStore{})
	service.now = func() time.Time { return now }
	if _, err := service.Consume(context.Background(), key.UserID, key.ID); !errors.Is(err, ErrSecretExpired) {
		t.Fatalf("expired delivery result: %v", err)
	}

	repo = NewMemoryRepository()
	key = activateMemoryKey(t, repo, now)
	service = newTestService(t, repo, UnavailableDeliveryStore{})
	service.now = func() time.Time { return now }
	if _, err := service.Consume(context.Background(), key.UserID, key.ID); !errors.Is(err, ErrDeliveryUnavailable) {
		t.Fatalf("unavailable delivery result: %v", err)
	}
}

func TestConsumePendingKeyIsConflictNotExpired(t *testing.T) {
	repo := NewMemoryRepository()
	service := newTestService(t, repo, UnavailableDeliveryStore{})
	created, err := service.Create(context.Background(), "user-a", "default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Consume(context.Background(), "user-a", created.APIKey.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("pending consume result: %v", err)
	}
}

func TestRevokeQueuesOneIdempotentOutboxEvent(t *testing.T) {
	repo := NewMemoryRepository()
	service := newTestService(t, repo, UnavailableDeliveryStore{})
	created, err := service.Create(context.Background(), "user-a", "default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Revoke(context.Background(), "user-b", created.APIKey.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ownership bypass: %v", err)
	}
	for range 2 {
		operation, err := service.Revoke(context.Background(), "user-a", created.APIKey.ID)
		if err != nil {
			t.Fatal(err)
		}
		if operation.APIKey.Status != StatusRevocationPending || operation.OperationStatus != OperationRevocationPending {
			t.Fatalf("unexpected revocation: %+v", operation)
		}
	}
	if count := repo.OutboxEventCount(created.APIKey.ID, EventRevokeRequested); count != 1 {
		t.Fatalf("want one revoke event, got %d", count)
	}
}

func activateMemoryKey(t *testing.T, repo *MemoryRepository, now time.Time) APIKey {
	t.Helper()
	key := APIKey{ID: "key-1", UserID: "user-a", Name: "default", ProvisionOperationID: "operation-1", Status: StatusPending, DeliveryStatus: DeliveryNotReady, CreatedAt: now, UpdatedAt: now}
	event := OutboxEvent{ID: "event-1", Type: EventProvisionRequested, ContractVersion: ProvisionContractVersion, APIKeyID: key.ID, OperationID: key.ProvisionOperationID, CreatedAt: now}
	if err := repo.CreatePendingWithOutbox(context.Background(), key, event); err != nil {
		t.Fatal(err)
	}
	expiresAt := now.Add(15 * time.Minute)
	if err := repo.MarkDeliveryReadyAndActive(context.Background(), Activation{APIKeyID: key.ID, OperationID: key.ProvisionOperationID, KeyPrefix: "sk-una-test", KeySuffix: "12345678", KeyHashSecure: "secure", KeyHashLookup: "lookup", HMACVersion: "v1", NewAPITokenID: "remote-1", NewAPITokenName: "default", DeliveryExpiresAt: expiresAt, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	key, err := repo.GetByIDAndUserID(context.Background(), key.ID, key.UserID)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
