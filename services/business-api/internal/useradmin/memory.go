package useradmin

import (
	"context"
	"sort"
	"strings"
	"sync"
)

type Memory struct {
	mu     sync.RWMutex
	users  map[string]User
	events map[string][]SecurityEvent
}

func NewMemory() *Memory {
	return &Memory{users: map[string]User{}, events: map[string][]SecurityEvent{}}
}
func (m *Memory) ListUsers(_ context.Context, q Query) (Page, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	all := make([]User, 0)
	for _, v := range m.users {
		if q.Search != "" && !strings.Contains(v.Email, q.Search) && v.ID != q.Search {
			continue
		}
		if q.Status != "" && v.Status != q.Status {
			continue
		}
		if q.Role != "" && v.Role != q.Role {
			continue
		}
		all = append(all, v)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].CreatedAt.After(all[j].CreatedAt) })
	start := (q.Page - 1) * q.PageSize
	if start > len(all) {
		start = len(all)
	}
	end := start + q.PageSize
	if end > len(all) {
		end = len(all)
	}
	return Page{Items: append([]User(nil), all[start:end]...), Page: q.Page, PageSize: q.PageSize, Total: int64(len(all))}, nil
}
func (m *Memory) GetUser(_ context.Context, id string) (User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.users[id]
	if !ok {
		return User{}, ErrNotFound
	}
	return v, nil
}
func (m *Memory) ApplyUserMutation(_ context.Context, v Mutation) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[v.UserID]
	if !ok {
		return User{}, ErrNotFound
	}
	if u.TokenVersion != v.ExpectedTokenVersion {
		return User{}, ErrConflict
	}
	if v.Status != "" {
		u.Status = v.Status
	}
	if v.Role != "" {
		u.Role = v.Role
	}
	u.TokenVersion++
	u.GatewayStateVersion++
	m.users[u.ID] = u
	return u, nil
}
func (m *Memory) ListSecurityEvents(_ context.Context, id string, limit int) ([]SecurityEvent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v := m.events[id]
	if len(v) > limit {
		v = v[:limit]
	}
	return append([]SecurityEvent(nil), v...), nil
}
