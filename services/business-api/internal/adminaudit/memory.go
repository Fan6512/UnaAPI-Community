package adminaudit

import (
	"context"
	"sync"
)

type Memory struct {
	mu      sync.Mutex
	entries []Entry
}

func NewMemory() *Memory { return &Memory{} }
func (m *Memory) Add(value Entry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = append(m.entries, value)
}
func (m *Memory) ListAudit(_ context.Context, q Query) ([]Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]Entry, 0, q.Limit)
	for i := len(m.entries) - 1; i >= 0 && len(items) < q.Limit; i-- {
		v := m.entries[i]
		if q.Actor != "" && v.ActorUserID != q.Actor || q.Action != "" && v.Action != q.Action || q.ResourceType != "" && v.ResourceType != q.ResourceType || q.ResourceID != "" && v.ResourceID != q.ResourceID || q.Outcome != "" && v.Outcome != q.Outcome || q.From != nil && v.CreatedAt.Before(*q.From) || q.To != nil && v.CreatedAt.After(*q.To) {
			continue
		}
		items = append(items, v)
	}
	return items, nil
}
