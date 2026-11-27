package risk

import (
	"context"
	"sort"
	"sync"
	"time"
)

type observation struct {
	at time.Time
	id uint64
}
type MemoryStore struct {
	mu       sync.Mutex
	rules    []Rule
	counters map[string][]observation
	freezes  map[string]time.Time
	events   []Event
	audits   []AuditLog
	nextID   int64
	sequence uint64
}

func NewMemoryStore() *MemoryStore {
	s := &MemoryStore{counters: map[string][]observation{}, freezes: map[string]time.Time{}, nextID: 1}
	for _, r := range DefaultRules(time.Unix(0, 0).UTC()) {
		r.ID = s.nextID
		s.nextID++
		s.rules = append(s.rules, r)
	}
	return s
}
func DefaultRules(at time.Time) []Rule {
	return []Rule{
		{RuleKey: "register_ip_captcha_1h", Version: 1, Name: "同一 IP 已有账号时要求验证码", Scope: ScopeRegister, Condition: Condition{Dimension: "ip", Stage: "pre", WindowSeconds: 3600, TriggerCount: 1}, Action: ActionCaptcha, Priority: 100, Status: "active", EffectiveAt: at, CreatedAt: at, UpdatedAt: at},
		{RuleKey: "register_ip_block_1h", Version: 1, Name: "同一 IP 1 小时已有 3 个账号时阻止注册", Scope: ScopeRegister, Condition: Condition{Dimension: "ip", Stage: "pre", WindowSeconds: 3600, TriggerCount: 3}, Action: ActionBlock, Priority: 300, Status: "active", EffectiveAt: at, CreatedAt: at, UpdatedAt: at},
		{RuleKey: "register_ip_block_24h", Version: 1, Name: "同一 IP 24 小时已有 5 个账号时阻止注册", Scope: ScopeRegister, Condition: Condition{Dimension: "ip", Stage: "pre", WindowSeconds: 86400, TriggerCount: 5}, Action: ActionBlock, Priority: 310, Status: "active", EffectiveAt: at, CreatedAt: at, UpdatedAt: at},
		{RuleKey: "register_device_captcha_24h", Version: 1, Name: "同一设备已有账号时要求验证码", Scope: ScopeRegister, Condition: Condition{Dimension: "device", Stage: "pre", WindowSeconds: 86400, TriggerCount: 1}, Action: ActionCaptcha, Priority: 110, Status: "active", EffectiveAt: at, CreatedAt: at, UpdatedAt: at},
		{RuleKey: "register_device_review_24h", Version: 1, Name: "同一设备 24 小时已有 3 个账号时转人工审核", Scope: ScopeRegister, Condition: Condition{Dimension: "device", Stage: "pre", WindowSeconds: 86400, TriggerCount: 3}, Action: ActionReview, Priority: 250, Status: "active", EffectiveAt: at, CreatedAt: at, UpdatedAt: at},
		{RuleKey: "register_domain_ip_captcha_1h", Version: 1, Name: "同邮箱域名和 IP 1 小时已有 5 个账号时要求验证码", Scope: ScopeRegister, Condition: Condition{Dimension: "domain_ip", Stage: "pre", WindowSeconds: 3600, TriggerCount: 5}, Action: ActionCaptcha, Priority: 120, Status: "active", EffectiveAt: at, CreatedAt: at, UpdatedAt: at},
		{RuleKey: "register_domain_device_captcha_1h", Version: 1, Name: "同邮箱域名和设备 1 小时已有 5 个账号时要求验证码", Scope: ScopeRegister, Condition: Condition{Dimension: "domain_device", Stage: "pre", WindowSeconds: 3600, TriggerCount: 5}, Action: ActionCaptcha, Priority: 130, Status: "active", EffectiveAt: at, CreatedAt: at, UpdatedAt: at},
		{RuleKey: "login_failure_captcha_15m", Version: 1, Name: "15 分钟登录失败 5 次时要求验证码", Scope: ScopeLogin, Condition: Condition{Dimension: "login_subject", Stage: "post_failure", WindowSeconds: 900, TriggerCount: 5}, Action: ActionCaptcha, Priority: 100, Status: "active", EffectiveAt: at, CreatedAt: at, UpdatedAt: at},
		{RuleKey: "login_failure_freeze_30m", Version: 1, Name: "30 分钟登录失败 10 次时冻结 30 分钟", Scope: ScopeLogin, Condition: Condition{Dimension: "login_subject", Stage: "post_failure", WindowSeconds: 1800, TriggerCount: 10, FreezeSeconds: 1800}, Action: ActionBlock, Priority: 300, Status: "active", EffectiveAt: at, CreatedAt: at, UpdatedAt: at},
	}
}

func (s *MemoryStore) ActiveRules(_ context.Context, scope Scope, at time.Time) ([]Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	latest := map[string]Rule{}
	for _, r := range s.rules {
		if r.Scope != scope || r.EffectiveAt.After(at) {
			continue
		}
		if old, ok := latest[r.RuleKey]; !ok || r.Version > old.Version {
			latest[r.RuleKey] = r
		}
	}
	out := make([]Rule, 0, len(latest))
	for _, r := range latest {
		if r.Status == "active" {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Priority > out[j].Priority })
	return out, nil
}
func (s *MemoryStore) CreateVersion(_ context.Context, rule Rule, audit AuditLog) (Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest *Rule
	for i := range s.rules {
		if s.rules[i].RuleKey == rule.RuleKey && (latest == nil || s.rules[i].Version > latest.Version) {
			v := s.rules[i]
			latest = &v
		}
	}
	if latest != nil {
		rule.Version = latest.Version + 1
		id := latest.ID
		rule.SupersedesRuleID = &id
	} else {
		rule.Version = 1
	}
	if err := rule.Validate(); err != nil {
		return Rule{}, err
	}
	rule.ID = s.nextID
	s.nextID++
	s.rules = append(s.rules, rule)
	s.audits = append(s.audits, withAuditDefaults(audit))
	return rule, nil
}
func (s *MemoryStore) Observe(_ context.Context, key string, at time.Time, window time.Duration) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(key, at, window)
	s.sequence++
	s.counters[key] = append(s.counters[key], observation{at: at, id: s.sequence})
	return int64(len(s.counters[key])), nil
}
func (s *MemoryStore) Count(_ context.Context, key string, at time.Time, window time.Duration) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(key, at, window)
	return int64(len(s.counters[key])), nil
}
func (s *MemoryStore) prune(key string, at time.Time, window time.Duration) {
	cutoff := at.Add(-window)
	values := s.counters[key]
	n := 0
	for _, v := range values {
		if v.at.After(cutoff) {
			values[n] = v
			n++
		}
	}
	s.counters[key] = values[:n]
}
func (s *MemoryStore) Clear(_ context.Context, keys ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range keys {
		delete(s.counters, k)
	}
	return nil
}
func (s *MemoryStore) Freeze(_ context.Context, key string, until time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.freezes[key] = until
	return nil
}
func (s *MemoryStore) FrozenUntil(_ context.Context, key string, at time.Time) (*time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.freezes[key]
	if !ok || !until.After(at) {
		delete(s.freezes, key)
		return nil, nil
	}
	v := until
	return &v, nil
}
func (s *MemoryStore) ClearFreeze(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.freezes, key)
	return nil
}
func (s *MemoryStore) RecordRiskEvent(_ context.Context, e Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 与 MySQL 默认值保持一致，兼容尚未显式填写管理处置字段的旧调用方。
	if e.Status == "" {
		e.Status = EventOpen
	}
	if e.Version == 0 {
		e.Version = 1
	}
	s.events = append(s.events, e)
	return nil
}
func (s *MemoryStore) RecordAuditLog(_ context.Context, a AuditLog) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audits = append(s.audits, withAuditDefaults(a))
	return nil
}

// withAuditDefaults 让内存仓储与 MySQL 仓储对旧审计调用保持相同语义。
func withAuditDefaults(a AuditLog) AuditLog {
	if a.Outcome == "" {
		a.Outcome = AuditSucceeded
	}
	return a
}
