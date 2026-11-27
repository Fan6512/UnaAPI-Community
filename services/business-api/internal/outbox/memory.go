package outbox

import (
	"context"
	"sort"
	"sync"
	"time"
)

type MemoryRecord struct {
	Event
	Status      string
	AvailableAt time.Time
	LockedAt    time.Time
	// LockedBy 保存本次领取的 ClaimToken，与 MySQL 的 locked_by 列语义一致。
	LockedBy    string
	ProcessedAt time.Time
	LastError   string
}

type MemoryStore struct {
	mu      sync.Mutex
	records map[string]MemoryRecord
	// tokens 允许测试注入 Token 生成器；nil 时使用 crypto/rand。
	tokens func() (string, error)
}

func NewMemoryStore(records ...MemoryRecord) *MemoryStore {
	store := &MemoryStore{records: make(map[string]MemoryRecord, len(records))}
	for _, record := range records {
		store.records[record.ID] = record
	}
	return store
}
func (s *MemoryStore) Claim(_ context.Context, request ClaimRequest) ([]ClaimedEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	candidates := make([]MemoryRecord, 0)
	for _, r := range s.records {
		if !contains(request.EventTypes, r.EventType) || (request.EventID != "" && r.ID != request.EventID) {
			continue
		}
		ready := (r.Status == "pending" || r.Status == "retry") && !r.AvailableAt.After(request.Now)
		stale := r.Status == "processing" && !r.LockedAt.After(request.LockBefore)
		if ready || stale {
			candidates = append(candidates, r)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].ID < candidates[j].ID
		}
		return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
	})
	if request.Limit > 0 && len(candidates) > request.Limit {
		candidates = candidates[:request.Limit]
	}
	// 先生成整批 Token 再落库：任一失败都不能留下部分领取的记录。
	tokens := make([]string, len(candidates))
	for i := range candidates {
		token, err := s.newToken()
		if err != nil {
			return nil, err
		}
		tokens[i] = token
	}
	result := make([]ClaimedEvent, 0, len(candidates))
	for i, candidate := range candidates {
		record := s.records[candidate.ID]
		record.Status = "processing"
		record.LockedAt = request.Now
		record.LockedBy = tokens[i]
		record.Attempts++
		s.records[record.ID] = record
		result = append(result, ClaimedEvent{Event: record.Event, ClaimToken: tokens[i]})
	}
	return result, nil
}
func (s *MemoryStore) Renew(_ context.Context, lease Lease) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[lease.EventID]
	if !ok || !holdsLease(record, lease) {
		return ErrLockLost
	}
	// 与 MySQL 的 GREATEST(?, locked_at + INTERVAL 1 SECOND) 对齐：时间必须实际前进。
	advanced := record.LockedAt.Add(time.Second)
	if lease.Now.After(advanced) {
		advanced = lease.Now
	}
	record.LockedAt = advanced
	s.records[record.ID] = record
	return nil
}
func (s *MemoryStore) Complete(_ context.Context, lease Lease) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[lease.EventID]
	if !ok || !holdsLease(record, lease) {
		return ErrLockLost
	}
	record.Status = "completed"
	record.ProcessedAt = lease.Now
	record.LockedAt = time.Time{}
	record.LockedBy = ""
	record.LastError = ""
	s.records[lease.EventID] = record
	return nil
}
func (s *MemoryStore) Fail(_ context.Context, failure Failure) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[failure.EventID]
	if !ok || !holdsLease(record, failure.Lease) {
		return ErrLockLost
	}
	if failure.DeadLetter {
		record.Status = "dead_letter"
	} else {
		record.Status = "retry"
		record.AvailableAt = failure.AvailableAt
		if failure.PreserveAttempts && record.Attempts > 0 {
			record.Attempts--
		}
	}
	record.LastError = failure.LastError
	record.LockedAt = time.Time{}
	record.LockedBy = ""
	s.records[record.ID] = record
	return nil
}
func (s *MemoryStore) Record(id string) (MemoryRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[id]
	return r, ok
}

// holdsLease 是 MemoryStore 的租约判定：processing + 当前 Token + 未过期，三者缺一不可。
func holdsLease(record MemoryRecord, lease Lease) bool {
	return lease.ClaimToken != "" && record.Status == "processing" && record.LockedBy == lease.ClaimToken && record.LockedAt.After(lease.LockBefore)
}

func (s *MemoryStore) newToken() (string, error) {
	if s.tokens != nil {
		return s.tokens()
	}
	return NewClaimToken()
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
