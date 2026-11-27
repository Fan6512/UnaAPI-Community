package taskadmin

import (
	"context"
	"sync"
)

type Memory struct {
	mu     sync.Mutex
	tasks  []Task
	audits []Audit
}

func NewMemory() *Memory { return &Memory{} }
func (m *Memory) Add(value Task) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value.CanRetry = value.Status == "dead_letter"
	m.tasks = append(m.tasks, value)
}
func (m *Memory) ListTasks(_ context.Context, query Query) ([]Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]Task, 0, query.Limit)
	for i := len(m.tasks) - 1; i >= 0 && len(items) < query.Limit; i-- {
		v := m.tasks[i]
		if query.Status != "" && v.Status != query.Status || query.EventType != "" && v.EventType != query.EventType {
			continue
		}
		items = append(items, v)
	}
	return items, nil
}
func (m *Memory) RetryTask(_ context.Context, command RetryCommand) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.tasks {
		if m.tasks[i].ID != command.ID {
			continue
		}
		if m.tasks[i].Status != "dead_letter" {
			return Task{}, ErrConflict
		}
		m.tasks[i].Status = "retry"
		m.tasks[i].Attempts = 0
		m.tasks[i].AvailableAt = command.At
		m.tasks[i].LastError = ""
		m.tasks[i].CanRetry = false
		m.audits = append(m.audits, Audit{Actor: command.Actor, Action: "task.retry", ResourceID: command.ID, Reason: command.Reason, Outcome: "succeeded", At: command.At})
		return m.tasks[i], nil
	}
	return Task{}, ErrNotFound
}
func (m *Memory) RecordTaskAudit(_ context.Context, a Audit) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.audits = append(m.audits, a)
	return nil
}
