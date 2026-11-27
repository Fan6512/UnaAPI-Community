package auth

import (
	"context"
	"sync"
	"time"
)

type MemoryIdentityRepository struct {
	mu     sync.Mutex
	values map[string]string
}

func NewMemoryIdentityRepository() *MemoryIdentityRepository {
	return &MemoryIdentityRepository{values: map[string]string{}}
}
func (r *MemoryIdentityRepository) ByProviderSubject(_ context.Context, provider, subject string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.values[provider+"\x00"+subject]
	if !ok {
		return "", ErrNotFound
	}
	return id, nil
}
func (r *MemoryIdentityRepository) Bind(_ context.Context, provider, subject, userID string, _ time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := provider + "\x00" + subject
	if id, ok := r.values[key]; ok && id != userID {
		return ErrIdentityConflict
	}
	r.values[key] = userID
	return nil
}
