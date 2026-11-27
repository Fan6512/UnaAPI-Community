package adminops

import (
	"context"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"sync"
)

type Memory struct {
	mu         sync.RWMutex
	Requests   []billing.RequestLog
	Operations []Operation
}

func NewMemory() *Memory { return &Memory{} }
func (m *Memory) ListAdminRequests(_ context.Context, q RequestQuery) (RequestPage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]billing.RequestLog, 0)
	for _, v := range m.Requests {
		if v.CreatedAt.Before(q.From) || v.CreatedAt.After(q.To) {
			continue
		}
		out = append(out, v)
		if len(out) == q.Limit {
			break
		}
	}
	return RequestPage{Items: out}, nil
}
func (m *Memory) GetAdminRequest(_ context.Context, id string) (billing.RequestLog, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, v := range m.Requests {
		if v.ID == id || v.NewAPILogID == id {
			return v, nil
		}
	}
	return billing.RequestLog{}, ErrNotFound
}
func (m *Memory) ListAdminOperations(_ context.Context, q OperationQuery) ([]Operation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := append([]Operation(nil), m.Operations...)
	if len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}
