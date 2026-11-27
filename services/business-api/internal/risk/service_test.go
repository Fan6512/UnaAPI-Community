package risk

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func newTestService(t *testing.T, enforce bool) (*Service, *MemoryStore) {
	t.Helper()
	store := NewMemoryStore()
	service, err := NewService(store, store, store, Config{HMACSecret: []byte("0123456789abcdef0123456789abcdef"), EnforceCaptcha: enforce})
	if err != nil {
		t.Fatal(err)
	}
	service.now = func() time.Time { return time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC) }
	return service, store
}

func TestRegistrationThresholdSemanticsAndHashedDimensions(t *testing.T) {
	service, store := newTestService(t, false)
	ctx := context.Background()
	req := RequestContext{RequestID: "req-1", IP: "203.0.113.8", UserAgent: "Sensitive Browser", DeviceID: "raw-device-id"}
	if d, err := service.BeforeRegister(ctx, req, "a@example.com"); err != nil || d.Action != ActionAllow {
		t.Fatalf("first preflight = %#v, %v", d, err)
	}
	if err := service.RecordRegistration(ctx, req, "a@example.com", "u1"); err != nil {
		t.Fatal(err)
	}
	d, err := service.BeforeRegister(ctx, req, "b@example.com")
	if err != nil || d.Action != ActionCaptcha || d.Count != 1 {
		t.Fatalf("second preflight = %#v, %v", d, err)
	}
	for i := 2; i <= 3; i++ {
		if err := service.RecordRegistration(ctx, req, "x@example.com", "u"); err != nil {
			t.Fatal(err)
		}
	}
	d, err = service.BeforeRegister(ctx, req, "d@example.com")
	if !errors.Is(err, ErrBlocked) || d.Action != ActionBlock || d.Count != 3 {
		t.Fatalf("fourth preflight = %#v, %v", d, err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	for key := range store.counters {
		if strings.Contains(key, "raw-device-id") || strings.Contains(key, "203.0.113.8") {
			t.Fatalf("counter key leaked raw dimension: %s", key)
		}
	}
	if len(store.events) == 0 {
		t.Fatal("expected risk event")
	}
	if store.events[len(store.events)-1].UserAgentHash == "" || strings.Contains(store.events[len(store.events)-1].UserAgentHash, "Sensitive") {
		t.Fatal("user agent was not hashed")
	}
}

func TestRegistrationCaptchaCanOnlyBeBypassedByVerifiedContext(t *testing.T) {
	service, _ := newTestService(t, true)
	ctx := context.Background()
	req := RequestContext{IP: "203.0.113.44", UserAgent: "ua", DeviceID: "device"}
	if err := service.RecordRegistration(ctx, req, "first@example.com", "u1"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.BeforeRegister(ctx, req, "second@example.com"); !errors.Is(err, ErrCaptchaRequired) {
		t.Fatalf("expected CAPTCHA, got %v", err)
	}
	req.CaptchaVerified = true
	if decision, err := service.BeforeRegister(ctx, req, "second@example.com"); err != nil || decision.Action != ActionCaptcha {
		t.Fatalf("verified preflight = %#v, %v", decision, err)
	}
}

func TestLoginFailureCaptchaAndFreeze(t *testing.T) {
	service, _ := newTestService(t, true)
	ctx := context.Background()
	req := RequestContext{IP: "198.51.100.3", UserAgent: "ua"}
	for i := 1; i <= 4; i++ {
		d, err := service.RecordLoginFailure(ctx, req, "USER@example.com")
		if err != nil || d.Action != ActionAllow {
			t.Fatalf("failure %d = %#v, %v", i, d, err)
		}
	}
	d, err := service.RecordLoginFailure(ctx, req, "user@example.com")
	if err != nil || d.Action != ActionCaptcha || !d.Enforced || d.Count != 5 {
		t.Fatalf("failure 5 = %#v, %v", d, err)
	}
	if err := service.BeforeLogin(ctx, req, "user@example.com"); !errors.Is(err, ErrCaptchaRequired) {
		t.Fatalf("expected CAPTCHA preflight, got %v", err)
	}
	verified := req
	verified.CaptchaVerified = true
	if err := service.BeforeLogin(ctx, verified, "user@example.com"); err != nil {
		t.Fatalf("verified CAPTCHA did not pass preflight: %v", err)
	}
	for i := 6; i <= 9; i++ {
		if _, err := service.RecordLoginFailure(ctx, req, "user@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	d, err = service.RecordLoginFailure(ctx, req, "user@example.com")
	if err != nil || d.Action != ActionBlock || d.FrozenUntil == nil {
		t.Fatalf("failure 10 = %#v, %v", d, err)
	}
	if err := service.BeforeLogin(ctx, req, "user@example.com"); !errors.Is(err, ErrLoginFrozen) {
		t.Fatalf("expected freeze, got %v", err)
	}
	if err := service.RecordLoginSuccess(ctx, req, "user@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := service.BeforeLogin(ctx, req, "user@example.com"); err != nil {
		t.Fatalf("success did not clear freeze: %v", err)
	}
}

func TestRuleVersionsAreAppendOnly(t *testing.T) {
	store := NewMemoryStore()
	at := time.Now().UTC()
	actor := "admin"
	rule := Rule{RuleKey: "register_ip_block_1h", Name: "new threshold", Scope: ScopeRegister, Condition: Condition{Dimension: "ip", Stage: "pre", WindowSeconds: 3600, TriggerCount: 4}, Action: ActionBlock, Priority: 300, Status: "active", EffectiveAt: at, CreatedAt: at, UpdatedAt: at}
	created, err := store.CreateVersion(context.Background(), rule, AuditLog{ActorUserID: &actor, Action: "risk_rule.version.create", ResourceType: "risk_rule", CreatedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if created.Version != 2 || created.SupersedesRuleID == nil {
		t.Fatalf("unexpected version: %#v", created)
	}
	rules, err := store.ActiveRules(context.Background(), ScopeRegister, at.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rules {
		if r.RuleKey == rule.RuleKey {
			found = true
			if r.Version != 2 || r.Condition.TriggerCount != 4 {
				t.Fatalf("latest rule = %#v", r)
			}
		}
	}
	if !found {
		t.Fatal("versioned rule missing")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.audits) != 1 || store.audits[0].Outcome != AuditSucceeded {
		t.Fatalf("legacy audit defaults were not preserved: %#v", store.audits)
	}
}

func TestDisabledLatestVersionDoesNotReactivateOlderRule(t *testing.T) {
	store := NewMemoryStore()
	at := time.Now().UTC()
	rule := Rule{RuleKey: "register_ip_block_1h", Name: "disable", Scope: ScopeRegister, Condition: Condition{Dimension: "ip", Stage: "pre", WindowSeconds: 3600, TriggerCount: 3}, Action: ActionBlock, Priority: 300, Status: "disabled", EffectiveAt: at, CreatedAt: at, UpdatedAt: at}
	if _, err := store.CreateVersion(context.Background(), rule, AuditLog{Action: "risk_rule.version.create", ResourceType: "risk_rule", CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	rules, err := store.ActiveRules(context.Background(), ScopeRegister, at.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range rules {
		if value.RuleKey == rule.RuleKey {
			t.Fatalf("disabled latest version reactivated older rule: %#v", value)
		}
	}
}

func TestSlidingWindowExcludesExactCutoff(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	now := time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)
	if _, err := store.Observe(ctx, "k", now, time.Hour); err != nil {
		t.Fatal(err)
	}
	count, err := store.Count(ctx, "k", now.Add(time.Hour), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("exact cutoff should be expired, got %d", count)
	}
}

func TestDisposableEmailIsRejectedWithoutStoringRawAddress(t *testing.T) {
	store := NewMemoryStore()
	policy := &DomainSet{domains: map[string]struct{}{"mail.test": {}}}
	service, err := NewService(store, store, store, Config{HMACSecret: []byte("0123456789abcdef0123456789abcdef"), DisposableDomains: policy})
	if err != nil {
		t.Fatal(err)
	}
	service.now = func() time.Time { return time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC) }
	_, err = service.BeforeRegister(context.Background(), RequestContext{RequestID: "req-disposable", IP: "203.0.113.9", UserAgent: "browser"}, "person@mail.test")
	if !errors.Is(err, ErrDisposableEmail) {
		t.Fatalf("expected disposable rejection, got %v", err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.events) != 1 {
		t.Fatalf("events = %d", len(store.events))
	}
	if store.events[0].Status != EventOpen || store.events[0].Version != 1 {
		t.Fatalf("legacy event defaults were not preserved: %#v", store.events[0])
	}
	if detail := store.events[0].Detail; detail["domain_hash"] == "" || strings.Contains(strings.ToLower(detail["domain_hash"].(string)), "mail.test") {
		t.Fatalf("unsafe detail: %#v", detail)
	}
}

func TestRegistrationRecordsDomainDimensionsWithoutRawDomainKeys(t *testing.T) {
	service, store := newTestService(t, false)
	req := RequestContext{IP: "203.0.113.7", DeviceID: "device-domain-test", UserAgent: "browser"}
	if err := service.RecordRegistration(context.Background(), req, "person@Example.COM", "user"); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	foundIP, foundDevice := false, false
	for key := range store.counters {
		if strings.Contains(key, "example.com") {
			t.Fatalf("raw domain leaked in key: %s", key)
		}
		foundIP = foundIP || strings.Contains(key, "domain_ip")
		foundDevice = foundDevice || strings.Contains(key, "domain_device")
	}
	if !foundIP || !foundDevice {
		t.Fatalf("domain counters missing: ip=%v device=%v", foundIP, foundDevice)
	}
}
