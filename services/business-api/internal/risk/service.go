package risk

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/idna"
)

type Config struct {
	HMACSecret        []byte
	EnforceCaptcha    bool
	DisposableDomains DisposableDomainPolicy
}

type Service struct {
	rules      RuleRepository
	counters   CounterRepository
	events     EventRepository
	config     Config
	now        func() time.Time
	disposable DisposableDomainPolicy
}

func NewService(rules RuleRepository, counters CounterRepository, events EventRepository, config Config) (*Service, error) {
	if rules == nil || counters == nil || events == nil {
		return nil, errors.New("risk repositories are required")
	}
	if len(config.HMACSecret) < 32 {
		return nil, errors.New("RISK_HMAC_SECRET must contain at least 32 bytes")
	}
	if config.DisposableDomains == nil {
		config.DisposableDomains = EmptyDomainSet()
	}
	return &Service{rules: rules, counters: counters, events: events, config: config, now: time.Now, disposable: config.DisposableDomains}, nil
}

func (s *Service) BeforeRegister(ctx context.Context, req RequestContext, email string) (Decision, error) {
	now := s.now().UTC()
	normalizedIP := normalizeIP(req.IP)
	domain, err := normalizeEmailDomain(email)
	if err != nil {
		return Decision{}, err
	}
	device := s.deviceDimension(req, normalizedIP)
	if s.disposable.IsDisposable(domain) {
		detail := map[string]any{"domain_hash": s.digest("email_domain", domain)}
		_ = s.events.RecordRiskEvent(ctx, Event{RequestID: req.RequestID, EventType: "disposable_email_rejected", RiskLevel: "high", Detail: detail, ActionTaken: string(ActionBlock), IP: normalizedIP, UserAgentHash: s.digest("user_agent", req.UserAgent), CreatedAt: now})
		return Decision{Action: ActionBlock}, ErrDisposableEmail
	}
	dimensions := map[string]string{
		"ip":            s.digest("ip", normalizedIP),
		"device":        device,
		"domain_ip":     s.digest("domain_ip", domain+"\x00"+normalizedIP),
		"domain_device": s.digest("domain_device", domain+"\x00"+device),
	}
	decision, err := s.evaluate(ctx, ScopeRegister, "pre", dimensions, now)
	if err != nil {
		return Decision{}, err
	}
	if decision.Action != ActionAllow {
		_ = s.recordDecision(ctx, req, "registration_preflight", decision, dimensions, now)
	}
	switch decision.Action {
	case ActionBlock, ActionSuspend:
		return decision, ErrBlocked
	case ActionReview:
		return decision, ErrReviewRequired
	case ActionCaptcha:
		if s.config.EnforceCaptcha && !req.CaptchaVerified {
			return decision, ErrCaptchaRequired
		}
	}
	return decision, nil
}

func (s *Service) RecordRegistration(ctx context.Context, req RequestContext, email, userID string) error {
	now := s.now().UTC()
	ip := normalizeIP(req.IP)
	domain, err := normalizeEmailDomain(email)
	if err != nil {
		return err
	}
	device := s.deviceDimension(req, ip)
	dimensions := map[string]string{
		"ip": s.digest("ip", ip), "device": device,
		"domain_ip":     s.digest("domain_ip", domain+"\x00"+ip),
		"domain_device": s.digest("domain_device", domain+"\x00"+device),
	}
	rules, err := s.rules.ActiveRules(ctx, ScopeRegister, now)
	if err != nil {
		return err
	}
	seen := map[string]struct{}{}
	for _, rule := range rules {
		if rule.Condition.Stage != "pre" {
			continue
		}
		value := dimensions[rule.Condition.Dimension]
		if value == "" {
			continue
		}
		key := s.counterKey(ScopeRegister, rule.Condition.Dimension, value, rule.Condition.WindowSeconds)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if _, err := s.counters.Observe(ctx, key, now, time.Duration(rule.Condition.WindowSeconds)*time.Second); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) BeforeLogin(ctx context.Context, req RequestContext, email string) error {
	now := s.now().UTC()
	subject := s.loginSubject(req, email)
	until, err := s.counters.FrozenUntil(ctx, "freeze:"+subject, now)
	if err != nil {
		return err
	}
	if until != nil {
		d := Decision{Action: ActionBlock, FrozenUntil: until}
		_ = s.recordDecision(ctx, req, "login_frozen", d, map[string]string{"login_subject": subject}, now)
		return ErrLoginFrozen
	}

	dimensions := map[string]string{"login_subject": subject}
	rules, err := s.rules.ActiveRules(ctx, ScopeLogin, now)
	if err != nil {
		return err
	}
	counts := map[string]int64{}
	for _, rule := range rules {
		if rule.Condition.Stage != "post_failure" || rule.Condition.Dimension != "login_subject" {
			continue
		}
		key := s.counterKey(ScopeLogin, rule.Condition.Dimension, subject, rule.Condition.WindowSeconds)
		if _, ok := counts[key]; ok {
			continue
		}
		value, err := s.counters.Count(ctx, key, now, time.Duration(rule.Condition.WindowSeconds)*time.Second)
		if err != nil {
			return err
		}
		counts[key] = value
	}
	decision := chooseDecision(rules, "post_failure", dimensions, func(rule Rule) int64 {
		return counts[s.counterKey(ScopeLogin, rule.Condition.Dimension, subject, rule.Condition.WindowSeconds)]
	})
	if decision.Action == ActionBlock || decision.Action == ActionSuspend {
		if decision.Rule != nil && decision.Rule.Condition.FreezeSeconds > 0 {
			freezeUntil := now.Add(time.Duration(decision.Rule.Condition.FreezeSeconds) * time.Second)
			if err := s.counters.Freeze(ctx, "freeze:"+subject, freezeUntil); err != nil {
				return err
			}
			decision.FrozenUntil = &freezeUntil
		}
		_ = s.recordDecision(ctx, req, "login_threshold_preflight", decision, dimensions, now)
		return ErrLoginFrozen
	}
	if decision.Action == ActionCaptcha && s.config.EnforceCaptcha && !req.CaptchaVerified {
		decision.Enforced = true
		_ = s.recordDecision(ctx, req, "login_threshold_preflight", decision, dimensions, now)
		return ErrCaptchaRequired
	}
	return nil
}

func (s *Service) RecordLoginFailure(ctx context.Context, req RequestContext, email string) (Decision, error) {
	now := s.now().UTC()
	subject := s.loginSubject(req, email)
	dimensions := map[string]string{"login_subject": subject}
	rules, err := s.rules.ActiveRules(ctx, ScopeLogin, now)
	if err != nil {
		return Decision{}, err
	}
	counts := map[string]int64{}
	for _, rule := range rules {
		if rule.Condition.Stage != "post_failure" || rule.Condition.Dimension != "login_subject" {
			continue
		}
		key := s.counterKey(ScopeLogin, rule.Condition.Dimension, subject, rule.Condition.WindowSeconds)
		if _, ok := counts[key]; ok {
			continue
		}
		count, err := s.counters.Observe(ctx, key, now, time.Duration(rule.Condition.WindowSeconds)*time.Second)
		if err != nil {
			return Decision{}, err
		}
		counts[key] = count
	}
	decision := chooseDecision(rules, "post_failure", dimensions, func(rule Rule) int64 {
		return counts[s.counterKey(ScopeLogin, rule.Condition.Dimension, subject, rule.Condition.WindowSeconds)]
	})
	if decision.Action == ActionCaptcha {
		decision.Enforced = s.config.EnforceCaptcha
	}
	if decision.Action != ActionAllow {
		if decision.Rule != nil && decision.Rule.Condition.FreezeSeconds > 0 && (decision.Action == ActionBlock || decision.Action == ActionSuspend) {
			until := now.Add(time.Duration(decision.Rule.Condition.FreezeSeconds) * time.Second)
			if err := s.counters.Freeze(ctx, "freeze:"+subject, until); err != nil {
				return Decision{}, err
			}
			decision.FrozenUntil = &until
		}
		_ = s.recordDecision(ctx, req, "login_failure_threshold", decision, dimensions, now)
	}
	return decision, nil
}

func (s *Service) RecordLoginSuccess(ctx context.Context, req RequestContext, email string) error {
	now := s.now().UTC()
	subject := s.loginSubject(req, email)
	rules, err := s.rules.ActiveRules(ctx, ScopeLogin, now)
	if err != nil {
		return err
	}
	keys := []string{"freeze:" + subject}
	for _, rule := range rules {
		if rule.Condition.Stage == "post_failure" && rule.Condition.Dimension == "login_subject" {
			keys = append(keys, s.counterKey(ScopeLogin, rule.Condition.Dimension, subject, rule.Condition.WindowSeconds))
		}
	}
	if err := s.counters.Clear(ctx, keys...); err != nil {
		return err
	}
	return s.counters.ClearFreeze(ctx, "freeze:"+subject)
}

func (s *Service) evaluate(ctx context.Context, scope Scope, stage string, dimensions map[string]string, now time.Time) (Decision, error) {
	rules, err := s.rules.ActiveRules(ctx, scope, now)
	if err != nil {
		return Decision{}, err
	}
	counts := map[string]int64{}
	for _, rule := range rules {
		if rule.Condition.Stage != stage {
			continue
		}
		value := dimensions[rule.Condition.Dimension]
		if value == "" {
			continue
		}
		key := s.counterKey(scope, rule.Condition.Dimension, value, rule.Condition.WindowSeconds)
		if _, ok := counts[key]; !ok {
			count, err := s.counters.Count(ctx, key, now, time.Duration(rule.Condition.WindowSeconds)*time.Second)
			if err != nil {
				return Decision{}, err
			}
			counts[key] = count
		}
	}
	return chooseDecision(rules, stage, dimensions, func(rule Rule) int64 {
		value := dimensions[rule.Condition.Dimension]
		return counts[s.counterKey(scope, rule.Condition.Dimension, value, rule.Condition.WindowSeconds)]
	}), nil
}

func chooseDecision(rules []Rule, stage string, dimensions map[string]string, count func(Rule) int64) Decision {
	matched := make([]Decision, 0)
	for i := range rules {
		r := rules[i]
		if r.Condition.Stage != stage || dimensions[r.Condition.Dimension] == "" {
			continue
		}
		n := count(r)
		if n >= r.Condition.TriggerCount {
			copyRule := r
			matched = append(matched, Decision{Action: r.Action, Rule: &copyRule, Count: n})
		}
	}
	if len(matched) == 0 {
		return Decision{Action: ActionAllow}
	}
	sort.SliceStable(matched, func(i, j int) bool {
		wi, wj := actionWeight(matched[i].Action), actionWeight(matched[j].Action)
		if wi != wj {
			return wi > wj
		}
		return matched[i].Rule.Priority > matched[j].Rule.Priority
	})
	return matched[0]
}

func actionWeight(a Action) int {
	switch a {
	case ActionSuspend:
		return 6
	case ActionBlock:
		return 5
	case ActionReview:
		return 4
	case ActionCaptcha:
		return 3
	case ActionThrottle:
		return 2
	default:
		return 1
	}
}
func (s *Service) counterKey(scope Scope, dimension, value string, window int64) string {
	return fmt.Sprintf("counter:%s:%s:%ds:%s", scope, dimension, window, value)
}
func (s *Service) digest(kind, value string) string {
	h := hmac.New(sha256.New, s.config.HMACSecret)
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(strings.ToLower(value))))
	return hex.EncodeToString(h.Sum(nil))
}
func (s *Service) deviceDimension(req RequestContext, ip string) string {
	if strings.TrimSpace(req.DeviceID) != "" {
		return s.digest("device", req.DeviceID)
	}
	return s.digest("device_fallback", ip+"\x00"+req.UserAgent)
}
func (s *Service) loginSubject(req RequestContext, email string) string {
	address := strings.ToLower(strings.TrimSpace(email))
	if parsed, err := mail.ParseAddress(address); err == nil {
		address = strings.ToLower(parsed.Address)
	}
	return s.digest("login_subject", normalizeIP(req.IP)+"\x00"+address)
}
func normalizeIP(value string) string {
	value = strings.TrimSpace(value)
	if ip := net.ParseIP(value); ip != nil {
		return ip.String()
	}
	return "unknown"
}
func (s *Service) recordDecision(ctx context.Context, req RequestContext, eventType string, d Decision, dimensions map[string]string, at time.Time) error {
	level := "medium"
	if d.Action == ActionBlock || d.Action == ActionSuspend {
		level = "high"
	}
	detail := map[string]any{"count": d.Count, "dimensions": dimensions}
	var ruleID *int64
	if d.Rule != nil {
		id := d.Rule.ID
		ruleID = &id
		detail["rule_key"] = d.Rule.RuleKey
		detail["rule_version"] = d.Rule.Version
	}
	return s.events.RecordRiskEvent(ctx, Event{RequestID: req.RequestID, EventType: eventType, RiskLevel: level, RuleID: ruleID, Detail: detail, ActionTaken: string(d.Action), IP: normalizeIP(req.IP), UserAgentHash: s.digest("user_agent", req.UserAgent), CreatedAt: at})
}

func normalizeEmailDomain(email string) (string, error) {
	parsed, err := mail.ParseAddress(strings.TrimSpace(email))
	if err != nil {
		return "", err
	}
	at := strings.LastIndexByte(parsed.Address, '@')
	if at < 1 || at == len(parsed.Address)-1 {
		return "", errors.New("invalid email domain")
	}
	domain, err := idna.Lookup.ToASCII(strings.ToLower(parsed.Address[at+1:]))
	if err != nil || domain == "" {
		return "", errors.New("invalid email domain")
	}
	return domain, nil
}
