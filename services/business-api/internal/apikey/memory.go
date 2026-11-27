package apikey

import (
	"context"
	"sync"
	"time"
)

type MemoryRepository struct {
	mu     sync.RWMutex
	keys   map[string]APIKey
	events map[string]OutboxEvent
}

func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{keys: make(map[string]APIKey), events: make(map[string]OutboxEvent)}
}

func (r *MemoryRepository) CreatePendingWithOutbox(_ context.Context, key APIKey, event OutboxEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if key.ID == "" || key.UserID == "" || key.Name == "" || key.ProvisionOperationID == "" || key.Status != StatusPending || key.DeliveryStatus != DeliveryNotReady || key.CreatedAt.IsZero() || key.UpdatedAt.IsZero() || key.KeyPrefix != "" || key.KeySuffix != "" || key.KeyHashSecure != "" || key.KeyHashLookup != "" || key.HMACVersion != "" || key.NewAPITokenID != "" || key.DeliveryExpiresAt != nil || key.DeliveryConsumedAt != nil || event.ID == "" || event.Type != EventProvisionRequested || event.ContractVersion != ProvisionContractVersion || event.APIKeyID != key.ID || event.OperationID != key.ProvisionOperationID || event.CreatedAt.IsZero() {
		return ErrValidation
	}
	if _, exists := r.keys[key.ID]; exists {
		return ErrConflict
	}
	if _, exists := r.events[event.ID]; exists {
		return ErrConflict
	}
	// 同一锁内写 aggregate 与 outbox，保持开发内存模式的事务语义。
	r.keys[key.ID] = key
	r.events[event.ID] = event
	return nil
}

func (r *MemoryRepository) ListByUser(_ context.Context, userID string) ([]APIKey, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]APIKey, 0)
	for _, key := range r.keys {
		if key.UserID == userID {
			out = append(out, key)
		}
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].CreatedAt.After(out[i].CreatedAt) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out, nil
}

func (r *MemoryRepository) GetByIDAndUserID(_ context.Context, keyID, userID string) (APIKey, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	key, ok := r.keys[keyID]
	if !ok || key.UserID != userID {
		return APIKey{}, ErrNotFound
	}
	return key, nil
}

func (r *MemoryRepository) GetOperationByIDAndUserID(ctx context.Context, keyID, userID string) (Operation, error) {
	key, err := r.GetByIDAndUserID(ctx, keyID, userID)
	if err != nil {
		return Operation{}, err
	}
	status := OperationFailed
	switch key.Status {
	case StatusPending:
		status = OperationPending
	case StatusActive:
		status = OperationActive
	case StatusRevocationPending:
		status = OperationRevocationPending
	case StatusRevoked:
		status = OperationRevoked
	}
	return Operation{APIKey: key, OperationStatus: status}, nil
}

func (r *MemoryRepository) MarkDeliveryReadyAndActive(_ context.Context, activation Activation) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if activation.APIKeyID == "" || activation.OperationID == "" || activation.KeyPrefix == "" || activation.KeySuffix == "" || activation.KeyHashSecure == "" || activation.KeyHashLookup == "" || activation.HMACVersion == "" || activation.NewAPITokenID == "" || activation.DeliveryExpiresAt.IsZero() || activation.UpdatedAt.IsZero() {
		return ErrValidation
	}
	key, ok := r.keys[activation.APIKeyID]
	if !ok {
		return ErrNotFound
	}
	if key.Status != StatusPending || key.DeliveryStatus != DeliveryNotReady || key.ProvisionOperationID != activation.OperationID || activation.DeliveryExpiresAt.IsZero() {
		return ErrConflict
	}
	key.KeyPrefix = activation.KeyPrefix
	key.KeySuffix = activation.KeySuffix
	key.KeyHashSecure = activation.KeyHashSecure
	key.KeyHashLookup = activation.KeyHashLookup
	key.HMACVersion = activation.HMACVersion
	key.NewAPITokenID = activation.NewAPITokenID
	key.NewAPITokenName = activation.NewAPITokenName
	key.Status = StatusActive
	key.DeliveryStatus = DeliveryReady
	key.DeliveryExpiresAt = &activation.DeliveryExpiresAt
	key.UpdatedAt = activation.UpdatedAt
	r.keys[key.ID] = key
	return nil
}

func (r *MemoryRepository) CompareAndConsumeDelivery(_ context.Context, userID, keyID string, at time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if userID == "" || keyID == "" || at.IsZero() {
		return false, ErrValidation
	}
	key, ok := r.keys[keyID]
	if !ok || key.UserID != userID {
		return false, ErrNotFound
	}
	if key.Status != StatusActive || key.DeliveryStatus != DeliveryReady || key.DeliveryExpiresAt == nil || !key.DeliveryExpiresAt.After(at) {
		return false, nil
	}
	key.DeliveryStatus = DeliveryConsumed
	key.DeliveryConsumedAt = &at
	key.UpdatedAt = at
	r.keys[keyID] = key
	return true, nil
}

func (r *MemoryRepository) RequestRevocationWithOutbox(_ context.Context, userID, keyID string, event OutboxEvent, at time.Time) (APIKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if userID == "" || keyID == "" || event.ID == "" || event.Type != EventRevokeRequested || event.ContractVersion != RevokeContractVersion || event.APIKeyID != keyID || event.OperationID != "" || event.CreatedAt.IsZero() || at.IsZero() {
		return APIKey{}, ErrValidation
	}
	key, ok := r.keys[keyID]
	if !ok || key.UserID != userID {
		return APIKey{}, ErrNotFound
	}
	if key.Status == StatusRevoked {
		return key, nil
	}
	if key.Status != StatusPending && key.Status != StatusActive && key.Status != StatusRevocationPending {
		return APIKey{}, ErrConflict
	}
	if _, err := r.ensureEvent(event); err != nil {
		return APIKey{}, err
	}
	key.Status = StatusRevocationPending
	key.DeliveryStatus = DeliveryExpired
	key.UpdatedAt = at
	r.keys[keyID] = key
	return key, nil
}

func (r *MemoryRepository) RequestRecoveryWithOutbox(_ context.Context, userID, keyID string, event OutboxEvent, at time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if userID == "" || keyID == "" || event.ID == "" || event.Type != EventRecoveryRequested || event.ContractVersion != ProvisionContractVersion || event.APIKeyID != keyID || event.OperationID == "" || event.CreatedAt.IsZero() || at.IsZero() {
		return false, ErrValidation
	}
	key, ok := r.keys[keyID]
	if !ok || key.UserID != userID {
		return false, ErrNotFound
	}
	if event.OperationID != key.ProvisionOperationID || key.Status != StatusActive || key.DeliveryStatus != DeliveryReady || key.DeliveryExpiresAt == nil || !key.DeliveryExpiresAt.After(at) {
		return false, ErrConflict
	}
	return r.ensureEvent(event)
}

func (r *MemoryRepository) ensureEvent(event OutboxEvent) (bool, error) {
	for _, existing := range r.events {
		if existing.APIKeyID == event.APIKeyID && existing.Type == event.Type {
			return false, nil
		}
	}
	if _, exists := r.events[event.ID]; exists {
		return false, ErrConflict
	}
	r.events[event.ID] = event
	return true, nil
}

func (r *MemoryRepository) HasOutboxEvent(keyID, eventType string) bool {
	return r.OutboxEventCount(keyID, eventType) > 0
}

func (r *MemoryRepository) OutboxEventCount(keyID, eventType string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	count := 0
	for _, event := range r.events {
		if event.APIKeyID == keyID && event.Type == eventType {
			count++
		}
	}
	return count
}
