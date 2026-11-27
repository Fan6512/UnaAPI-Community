package auth

import (
	"context"
	"sync"
	"time"
)

type MemoryWeChatStateRepository struct {
	mu     sync.Mutex
	values map[string]wechatState
}
type wechatState struct {
	returnPath string
	expiresAt  time.Time
}

func NewMemoryWeChatStateRepository() *MemoryWeChatStateRepository {
	return &MemoryWeChatStateRepository{values: map[string]wechatState{}}
}
func (s *MemoryWeChatStateRepository) SaveWeChatState(_ context.Context, key, path string, expiry time.Time) error {
	if key == "" || path == "" || !expiry.After(time.Now()) {
		return ErrOAuthState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = wechatState{returnPath: path, expiresAt: expiry}
	return nil
}
func (s *MemoryWeChatStateRepository) ConsumeWeChatState(_ context.Context, key string, now time.Time) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[key]
	delete(s.values, key)
	if !ok || !v.expiresAt.After(now) {
		return "", ErrNotFound
	}
	return v.returnPath, nil
}

var _ WeChatStateRepository = (*MemoryWeChatStateRepository)(nil)
