package referral

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type MemoryStore struct {
	commissionEntries        []CommissionLedgerEntry
	mu                       sync.RWMutex
	dailyMu                  sync.Mutex
	wallets                  *wallet.MemoryRepository
	profiles                 map[string]Profile
	codes                    map[string]string
	links                    map[string]Link
	rules                    []Rule
	commission               map[string]CommissionAccount
	withdrawals              map[string]WithdrawalRequest
	inviteCnt                map[string]int
	audits                   []string
	riskEvents               []ReferralRiskEvent
	registrationFingerprints map[string][2]string
	payeeHashes              map[string]string
	dailySettlements         map[string]DailySettlement
	dailyRisks               []DailyRiskRecord
	beforeDailyPublish       func() error
}

// RecordDailyRisk keeps manual-review facts available to focused memory tests.
func (s *MemoryStore) RecordDailyRisk(_ context.Context, record DailyRiskRecord) error {
	if record.UserID == "" || record.SettlementID == "" || record.RiskCode == "" || record.Amount < 0 {
		return ErrInvalidArgument
	}
	if record.Status == "" {
		record.Status = "review_required"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.dailyRisks {
		if existing.SettlementID == record.SettlementID && existing.RiskCode == record.RiskCode && existing.OriginalTransactionID == record.OriginalTransactionID {
			return nil
		}
	}
	s.dailyRisks = append(s.dailyRisks, record)
	return nil
}

func (s *MemoryStore) ListDailyRisks(_ context.Context) []DailyRiskRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]DailyRiskRecord, len(s.dailyRisks))
	copy(out, s.dailyRisks)
	return out
}

func NewMemoryStore(walletRepositories ...*wallet.MemoryRepository) *MemoryStore {
	walletRepository := wallet.NewMemoryRepository()
	if len(walletRepositories) > 0 && walletRepositories[0] != nil {
		walletRepository = walletRepositories[0]
	}
	return &MemoryStore{
		wallets:  walletRepository,
		profiles: make(map[string]Profile),
		codes:    make(map[string]string),
		links:    make(map[string]Link),
		rules: []Rule{{
			ID: "memory-default-referral-rule", Version: "ref-20260805-001", UserRebateRateBPS: 1000, AgentRebateRateBPS: 1000,
			PromoMaxDiscountBPS: 10000, DefaultPayoutMethod: PayoutMethodAlipayManual, Status: RuleStatusActive, EffectiveFrom: time.Date(2026, 8, 5, 0, 0, 0, 0, time.UTC),
			CreatedAt: time.Date(2026, 8, 5, 0, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 8, 5, 0, 0, 0, 0, time.UTC),
		}},
		commission:               make(map[string]CommissionAccount),
		withdrawals:              make(map[string]WithdrawalRequest),
		inviteCnt:                make(map[string]int),
		audits:                   make([]string, 0),
		registrationFingerprints: make(map[string][2]string),
		payeeHashes:              make(map[string]string),
		dailySettlements:         make(map[string]DailySettlement),
	}
}

func dailySettlementKey(date BusinessDate, uid string) string { return string(date) + "\x00" + uid }

func (s *MemoryStore) EligibleBasis(ctx context.Context, start, end time.Time) ([]DailyBasis, error) {
	walletTotals := s.wallets.EligibleRebateBasis(ctx, start, end)
	totals := make(map[string]Amount, len(walletTotals))
	for userID, basis := range walletTotals {
		totals[userID] = Amount(basis)
	}
	s.mu.RLock()
	for _, settlement := range s.dailySettlements {
		if settlement.Date == BusinessDateFromTime(start) {
			if _, ok := totals[settlement.InvitedUserID]; !ok {
				totals[settlement.InvitedUserID] = 0
			}
		}
	}
	s.mu.RUnlock()
	out := make([]DailyBasis, 0, len(totals))
	for uid, basis := range totals {
		out = append(out, DailyBasis{InvitedUserID: uid, Basis: basis})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].InvitedUserID < out[j].InvitedUserID })
	return out, nil
}

func (s *MemoryStore) ListDailySettlements(_ context.Context, inviterUserID string, limit int, cursor *DailySettlementCursor) ([]DailySettlement, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]DailySettlement, 0)
	for _, item := range s.dailySettlements {
		if item.InviterUserID != inviterUserID {
			continue
		}
		if cursor != nil && (item.Date > cursor.BusinessDate || (item.Date == cursor.BusinessDate && item.ID >= cursor.ID)) {
			continue
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Date == items[j].Date {
			return items[i].ID > items[j].ID
		}
		return items[i].Date > items[j].Date
	})
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func (s *MemoryStore) snapshotLocked(uid string, at time.Time) (DailySnapshot, error) {
	link, ok := s.links[uid]
	if !ok || link.Status != LinkStatusActive || link.BoundAt.After(at) {
		return DailySnapshot{}, ErrNotFound
	}
	var rule Rule
	for _, r := range s.rules {
		if r.Status == RuleStatusActive && !r.EffectiveFrom.After(at) && (rule.Version == "" || r.EffectiveFrom.After(rule.EffectiveFrom)) {
			rule = r
		}
	}
	if rule.Version == "" {
		return DailySnapshot{}, ErrNotFound
	}
	return DailySnapshot{Link: link, Rule: rule}, nil
}

func (s *MemoryStore) SettleDailyAtomic(ctx context.Context, date BusinessDate, uid string, at time.Time) error {
	start, end, err := BusinessDateBounds(date)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.dailyMu.Lock()
	defer s.dailyMu.Unlock()

	key := dailySettlementKey(date, uid)
	s.mu.RLock()
	item, exists := s.dailySettlements[key]
	var snapshot DailySnapshot
	if exists {
		snapshot = DailySnapshot{Link: Link{InvitedUserID: uid, InviterUserID: item.InviterUserID, InviterRoleSnapshot: item.InviterRole}, Rule: Rule{Version: item.RuleVersion, UserRebateRateBPS: item.RateBPS, AgentRebateRateBPS: item.RateBPS}}
	} else {
		snapshot, err = s.snapshotLocked(uid, end.Add(-time.Nanosecond))
	}
	s.mu.RUnlock()
	if err == ErrNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	if !exists {
		settlementID, idErr := randomHex(16)
		if idErr != nil {
			return idErr
		}
		item = DailySettlement{ID: settlementID, InvitedUserID: uid, Date: date, InviterUserID: snapshot.Link.InviterUserID, InviterRole: snapshot.Link.InviterRoleSnapshot, RuleVersion: snapshot.Rule.Version, RateBPS: rateForSnapshot(snapshot), Status: DailyPending, UpdatedAt: at.UTC()}
	}

	next := item
	var reviewCode string
	err = s.wallets.WithMutationTx(ctx, item.InviterUserID, func(walletTx *wallet.MemoryMutationTx) error {
		basis := Amount(walletTx.RebateBasis(uid, start, end))
		next.Basis = basis
		next.UpdatedAt = at.UTC()
		if basis < 0 {
			next.Status = DailyManualReview
			next.PendingDelta = 0
			next.PendingTransactionNo = ""
			next.LastError = DailyErrorNegativeBasis
			reviewCode = DailyErrorNegativeBasis
			walletTx.OnPublish(func() { s.publishDailySettlement(key, next, reviewCode, at) })
			return nil
		}
		target := RebateAmountFromBasis(basis, next.RateBPS)
		next.Target = target
		if target < next.Applied {
			next.Status = DailyManualReview
			next.PendingDelta = 0
			next.PendingTransactionNo = ""
			next.LastError = DailyErrorTargetBelowApplied
			reviewCode = DailyErrorTargetBelowApplied
			walletTx.OnPublish(func() { s.publishDailySettlement(key, next, reviewCode, at) })
			return nil
		}
		delta := target - next.Applied
		if delta == 0 {
			next.Status = DailySettled
			next.PendingDelta = 0
			next.PendingTransactionNo = ""
			next.LastError = ""
			walletTx.OnPublish(func() { s.publishDailySettlement(key, next, "", at) })
			return nil
		}
		transactionNo := fmt.Sprintf("referral:credit:%s:%s", next.ID, target.String())
		transactionID, idErr := randomHex(16)
		if idErr != nil {
			return idErr
		}
		outboxID, idErr := randomHex(16)
		if idErr != nil {
			return idErr
		}
		result, applyErr := walletTx.ApplyMutation(wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: next.InviterUserID, TransactionNo: transactionNo, Type: wallet.TransactionPromoCredit, Amount: wallet.Amount(delta), FundingSource: wallet.FundingSourceOther}, TransactionID: transactionID, OutboxEventID: outboxID, CreatedAt: at.UTC()})
		if applyErr != nil {
			return applyErr
		}
		if result.Transaction.UserID != next.InviterUserID || result.Transaction.Amount != wallet.Amount(delta) {
			return fmt.Errorf("%s", DailyErrorCommitRecoveryMismatch)
		}
		if s.beforeDailyPublish != nil {
			if publishErr := s.beforeDailyPublish(); publishErr != nil {
				return publishErr
			}
		}
		next.Applied = target
		next.PendingDelta = 0
		next.PendingTransactionNo = ""
		next.Status = DailySettled
		next.LastError = ""
		walletTx.OnPublish(func() { s.publishDailySettlement(key, next, "", at) })
		return nil
	})
	if err != nil {
		return err
	}
	if reviewCode != "" {
		return fmt.Errorf("daily manual review: %s", reviewCode)
	}
	return nil
}

func (s *MemoryStore) publishDailySettlement(key string, next DailySettlement, reviewCode string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dailySettlements[key] = next
	if reviewCode == "" {
		return
	}
	for _, risk := range s.dailyRisks {
		if risk.SettlementID == next.ID && risk.RiskCode == reviewCode {
			return
		}
	}
	s.dailyRisks = append(s.dailyRisks, DailyRiskRecord{UserID: next.InviterUserID, SettlementID: next.ID, RiskCode: reviewCode, Amount: next.Applied, Status: "review_required", CreatedAt: at.UTC()})
	s.riskEvents = append(s.riskEvents, ReferralRiskEvent{ID: "daily:" + next.ID + ":" + reviewCode, TargetType: "daily_settlement", TargetID: next.ID, RuleVersion: next.RuleVersion, Reason: reviewCode, Status: RiskEventReviewRequired, CreatedAt: at.UTC()})
}

func (s *MemoryStore) SetRegistrationFingerprints(_ context.Context, invitedUserID, ipHash, deviceHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.profiles[invitedUserID]; !ok {
		return ErrNotFound
	}
	s.registrationFingerprints[invitedUserID] = [2]string{ipHash, deviceHash}
	return nil
}

func (s *MemoryStore) ExistingPayeeAccountHashes(_ context.Context, hash string, limit int) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []string{}
	for _, v := range s.payeeHashes {
		if v == hash {
			out = append(out, v)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (s *MemoryStore) CreateReferralRiskEvent(ctx context.Context, in RiskDetectionInput) (ReferralRiskEvent, error) {
	if in.TargetType == "" || in.TargetID == "" || in.RuleVersion == "" || in.Reason == "" {
		return ReferralRiskEvent{}, ErrInvalidArgument
	}
	s.mu.RLock()
	withdrawal, ok := s.withdrawals[in.TargetID]
	s.mu.RUnlock()
	if in.TargetType != "withdrawal" || !ok {
		return ReferralRiskEvent{}, ErrNotFound
	}
	var created ReferralRiskEvent
	err := s.wallets.WithMutationTx(ctx, withdrawal.UserID, func(_ *wallet.MemoryMutationTx) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		current, exists := s.withdrawals[in.TargetID]
		if !exists || current.UserID != withdrawal.UserID {
			return ErrInvalidStatus
		}
		for _, event := range s.riskEvents {
			if event.TargetType == in.TargetType && event.TargetID == in.TargetID && event.Reason == in.Reason {
				created = event
				return nil
			}
		}
		id := in.TargetType + ":" + in.TargetID + ":" + in.Reason
		created = ReferralRiskEvent{ID: id, TargetType: in.TargetType, TargetID: in.TargetID, RuleVersion: in.RuleVersion, Reason: in.Reason, Status: RiskEventReviewRequired, CreatedAt: in.At.UTC()}
		s.riskEvents = append(s.riskEvents, created)
		s.withdrawals[in.TargetID] = current
		return nil
	})
	return created, err
}
func (s *MemoryStore) MarkWithdrawalRisk(_ context.Context, withdrawalID, eventID, status string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.withdrawals[withdrawalID]
	if !ok {
		return ErrNotFound
	}
	if status != "review_required" && status != "held" && status != "rejected" {
		return ErrInvalidArgument
	}
	for _, event := range s.riskEvents {
		if event.ID == eventID && event.TargetID == withdrawalID && string(event.Status) == status {
			_ = v
			return nil
		}
	}
	return ErrInvalidStatus
}

func (s *MemoryStore) EnsureProfile(_ context.Context, profile Profile) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if profile.UserID == "" || profile.ReferralCode == "" {
		return Profile{}, ErrInvalidArgument
	}
	if existing, ok := s.profiles[profile.UserID]; ok {
		return existing, nil
	}
	if _, ok := s.codes[profile.ReferralCode]; ok {
		return Profile{}, ErrReferralCodeExists
	}
	if profile.Role == "" {
		profile.Role = RoleUser
	}
	if profile.AgentStatus == "" {
		profile.AgentStatus = AgentStatusNone
	}
	if profile.CreatedAt.IsZero() {
		profile.CreatedAt = time.Now().UTC()
	}
	if profile.UpdatedAt.IsZero() {
		profile.UpdatedAt = profile.CreatedAt
	}
	s.profiles[profile.UserID] = profile
	s.codes[profile.ReferralCode] = profile.UserID
	return profile, nil
}

func (s *MemoryStore) ProfileByUserID(_ context.Context, userID string) (Profile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	profile, ok := s.profiles[userID]
	if !ok {
		return Profile{}, ErrNotFound
	}
	return profile, nil
}

func (s *MemoryStore) ProfileByCode(_ context.Context, referralCode string) (Profile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	userID, ok := s.codes[referralCode]
	if !ok {
		return Profile{}, ErrReferralCodeNotFound
	}
	return s.profiles[userID], nil
}

func (s *MemoryStore) BindLink(_ context.Context, link Link) (Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if link.InvitedUserID == "" || link.InviterUserID == "" || link.ReferralCodeSnapshot == "" {
		return Link{}, ErrInvalidArgument
	}
	if link.InvitedUserID == link.InviterUserID {
		return Link{}, ErrSelfInvite
	}
	if _, ok := s.links[link.InvitedUserID]; ok {
		return Link{}, ErrAlreadyBound
	}
	if link.Status == "" {
		link.Status = LinkStatusActive
	}
	if link.Source == "" {
		link.Source = LinkSourceRegister
	}
	if link.BoundAt.IsZero() {
		link.BoundAt = time.Now().UTC()
	}
	if link.UpdatedAt.IsZero() {
		link.UpdatedAt = link.BoundAt
	}
	s.links[link.InvitedUserID] = link
	s.inviteCnt[link.InviterUserID]++
	return link, nil
}

func (s *MemoryStore) LinkByInvitedUser(_ context.Context, invitedUserID string) (Link, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	link, ok := s.links[invitedUserID]
	if !ok {
		return Link{}, ErrNotFound
	}
	return link, nil
}

func (s *MemoryStore) CountInvitees(_ context.Context, inviterUserID string) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.inviteCnt[inviterUserID], nil
}

func (s *MemoryStore) MarkAgent(_ context.Context, userID, actorUserID, reason string, at time.Time) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	profile, ok := s.profiles[userID]
	if !ok {
		return Profile{}, ErrNotFound
	}
	if profile.Role == RoleAgent && profile.AgentStatus == AgentStatusActive {
		return profile, nil
	}
	actor := actorUserID
	stamp := at.UTC()
	profile.Role = RoleAgent
	profile.AgentStatus = AgentStatusActive
	profile.AgentMarkedBy = &actor
	profile.AgentMarkedAt = &stamp
	profile.AgentPausedReason = nil
	profile.UpdatedAt = stamp
	s.profiles[userID] = profile
	s.audits = append(s.audits, reason)
	return profile, nil
}

func (s *MemoryStore) ActiveRule(_ context.Context, at time.Time) (Rule, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	at = at.UTC()
	var selected Rule
	for _, rule := range s.rules {
		if rule.Status != RuleStatusActive || rule.EffectiveFrom.After(at) {
			continue
		}
		if selected.Version == "" || rule.EffectiveFrom.After(selected.EffectiveFrom) {
			selected = rule
		}
	}
	if selected.Version == "" {
		return Rule{}, ErrNotFound
	}
	return selected, nil
}

func (s *MemoryStore) CommissionAccountByUserID(_ context.Context, userID string) (CommissionAccount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	account, ok := s.commission[userID]
	if !ok {
		return CommissionAccount{}, ErrNotFound
	}
	return account, nil
}

func (s *MemoryStore) CreateRule(_ context.Context, rule Rule, _ string) (Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rule.Version == "" || rule.UserRebateRateBPS < 0 || rule.AgentRebateRateBPS < 0 || rule.Status != RuleStatusDraft {
		return Rule{}, ErrInvalidArgument
	}
	for _, existing := range s.rules {
		if existing.Version == rule.Version {
			return Rule{}, ErrInvalidArgument
		}
	}
	if rule.ID == "" {
		rule.ID = "memory-rule-" + rule.Version
	}
	if rule.EffectiveFrom.IsZero() {
		rule.EffectiveFrom = time.Now().UTC()
	}
	if rule.CreatedAt.IsZero() {
		rule.CreatedAt = rule.EffectiveFrom
	}
	rule.UpdatedAt = rule.CreatedAt
	s.rules = append(s.rules, rule)
	return rule, nil
}
func (s *MemoryStore) ListRules(_ context.Context, status string, page LedgerPage) ([]Rule, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Rule, 0)
	for _, r := range s.rules {
		if status == "" || string(r.Status) == status {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EffectiveFrom.After(out[j].EffectiveFrom) })
	start := page.Offset
	if start > len(out) {
		start = len(out)
	}
	end := start + page.Limit
	if end > len(out) {
		end = len(out)
	}
	return out[start:end], nil
}
func (s *MemoryStore) PublishRule(_ context.Context, version, actor string, at time.Time) (Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found *Rule
	for i := range s.rules {
		if s.rules[i].Status == RuleStatusActive {
			s.rules[i].Status = RuleStatusRetired
			s.rules[i].UpdatedAt = at
		}
		if s.rules[i].Version == version {
			found = &s.rules[i]
		}
	}
	if found == nil {
		return Rule{}, ErrNotFound
	}
	if found.Status == RuleStatusRetired && found.Version != version {
		return Rule{}, ErrInvalidStatus
	}
	found.Status = RuleStatusActive
	found.EffectiveFrom = at
	found.UpdatedAt = at
	return *found, nil
}
func (s *MemoryStore) RetireRule(_ context.Context, version, actor string, at time.Time) (Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rules {
		if s.rules[i].Version == version {
			if s.rules[i].Status == RuleStatusActive {
				return Rule{}, ErrInvalidStatus
			}
			s.rules[i].Status = RuleStatusRetired
			s.rules[i].UpdatedAt = at
			return s.rules[i], nil
		}
	}
	return Rule{}, ErrNotFound
}

func (s *MemoryStore) ListProfilesAdmin(_ context.Context, filter ProfileFilter) ([]Profile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Profile, 0)
	for _, p := range s.profiles {
		if filter.Role != "" && string(p.Role) != filter.Role {
			continue
		}
		if filter.AgentStatus != "" && string(p.AgentStatus) != filter.AgentStatus {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UserID < out[j].UserID })
	return sliceProfiles(out, filter.LedgerPage), nil
}
func sliceProfiles(items []Profile, page LedgerPage) []Profile {
	start := page.Offset
	if start >= len(items) {
		return []Profile{}
	}
	end := start + page.Limit
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}
func (s *MemoryStore) ListAuditLogsAdmin(_ context.Context, filter AuditLogFilter) ([]AdminAuditLog, error) {
	return []AdminAuditLog{}, nil
}
func (s *MemoryStore) PauseAgent(_ context.Context, userID, actorID, reason string, at time.Time) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.profiles[userID]
	if !ok {
		return Profile{}, ErrNotFound
	}
	if p.AgentStatus != AgentStatusActive {
		return Profile{}, ErrInvalidStatus
	}
	stamp := at.UTC()
	p.AgentStatus = AgentStatusPaused
	p.AgentPausedReason = &reason
	p.UpdatedAt = stamp
	s.profiles[userID] = p
	s.audits = append(s.audits, "referral.agent.pause:"+userID+":"+reason)
	return p, nil
}
func (s *MemoryStore) ResumeAgent(_ context.Context, userID, actorID, reason string, at time.Time) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.profiles[userID]
	if !ok {
		return Profile{}, ErrNotFound
	}
	if p.AgentStatus == AgentStatusRevoked || p.AgentStatus != AgentStatusPaused {
		return Profile{}, ErrInvalidStatus
	}
	stamp := at.UTC()
	p.AgentStatus = AgentStatusActive
	p.AgentPausedReason = nil
	p.UpdatedAt = stamp
	s.profiles[userID] = p
	s.audits = append(s.audits, "referral.agent.resume:"+userID+":"+reason)
	return p, nil
}

func (s *MemoryStore) ListRiskEvents(_ context.Context, filter RiskEventFilter) ([]ReferralRiskEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ReferralRiskEvent, 0)
	for _, e := range s.riskEvents {
		if filter.Status != "" && string(e.Status) != filter.Status {
			continue
		}
		if filter.TargetType != "" && e.TargetType != filter.TargetType {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	start := filter.Offset
	if start >= len(out) {
		return []ReferralRiskEvent{}, nil
	}
	end := start + filter.Limit
	if end > len(out) {
		end = len(out)
	}
	return out[start:end], nil
}
func (s *MemoryStore) ResolveRiskEvent(ctx context.Context, id, action, actor, reason string, at time.Time) (ReferralRiskEvent, error) {
	if reason == "" || (action != "release" && action != "hold" && action != "reject") {
		return ReferralRiskEvent{}, ErrInvalidArgument
	}
	s.mu.RLock()
	var target ReferralRiskEvent
	for _, event := range s.riskEvents {
		if event.ID == id {
			target = event
			break
		}
	}
	if target.ID == "" {
		s.mu.RUnlock()
		return ReferralRiskEvent{}, ErrNotFound
	}
	payeeUserID := ""
	if target.TargetType == "daily_settlement" {
		for _, settlement := range s.dailySettlements {
			if settlement.ID == target.TargetID {
				payeeUserID = settlement.InviterUserID
				break
			}
		}
	} else if target.TargetType == "withdrawal" {
		if withdrawal, ok := s.withdrawals[target.TargetID]; ok {
			payeeUserID = withdrawal.UserID
		}
	}
	s.mu.RUnlock()
	if payeeUserID == "" {
		return ReferralRiskEvent{}, ErrNotFound
	}
	if target.TargetType == "daily_settlement" && action == "release" {
		return s.releaseDailyRiskEvent(ctx, target, payeeUserID, actor, reason, at)
	}
	var resolved ReferralRiskEvent
	err := s.wallets.WithMutationTx(ctx, payeeUserID, func(_ *wallet.MemoryMutationTx) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i := range s.riskEvents {
			current := &s.riskEvents[i]
			if current.ID != id {
				continue
			}
			if current.TargetType != target.TargetType || current.TargetID != target.TargetID || current.Status == RiskEventReleased || current.Status == RiskEventRejected {
				return ErrInvalidStatus
			}
			switch action {
			case "release":
				current.Status = RiskEventReleased
			case "hold":
				current.Status = RiskEventHeld
			case "reject":
				current.Status = RiskEventRejected
			}
			stamp := at.UTC()
			current.ResolvedAt = &stamp
			current.ResolvedBy = &actor
			s.audits = append(s.audits, "referral.risk."+action+":"+id+":"+reason)
			resolved = *current
			return nil
		}
		return ErrNotFound
	})
	return resolved, err
}

func (s *MemoryStore) releaseDailyRiskEvent(ctx context.Context, target ReferralRiskEvent, payeeUserID, actor, reason string, at time.Time) (ReferralRiskEvent, error) {
	s.dailyMu.Lock()
	defer s.dailyMu.Unlock()
	s.mu.RLock()
	var snapshot DailySettlement
	for _, settlement := range s.dailySettlements {
		if settlement.ID == target.TargetID {
			snapshot = settlement
			break
		}
	}
	s.mu.RUnlock()
	if snapshot.ID == "" || snapshot.InviterUserID != payeeUserID {
		return ReferralRiskEvent{}, ErrNotFound
	}
	start, end, err := BusinessDateBounds(snapshot.Date)
	if err != nil {
		return ReferralRiskEvent{}, err
	}
	var resolved ReferralRiskEvent
	err = s.wallets.WithMutationTx(ctx, payeeUserID, func(walletTx *wallet.MemoryMutationTx) error {
		basis := Amount(walletTx.RebateBasis(snapshot.InvitedUserID, start, end))
		s.mu.Lock()
		defer s.mu.Unlock()
		key := dailySettlementKey(snapshot.Date, snapshot.InvitedUserID)
		current, ok := s.dailySettlements[key]
		if !ok || current.ID != snapshot.ID || current.InviterUserID != payeeUserID {
			return ErrInvalidStatus
		}
		for i := range s.riskEvents {
			event := &s.riskEvents[i]
			if event.ID != target.ID {
				continue
			}
			if event.TargetType != "daily_settlement" || event.TargetID != current.ID || event.Status == RiskEventReleased || event.Status == RiskEventRejected {
				return ErrInvalidStatus
			}
			recomputedTarget := RebateAmountFromBasis(basis, current.RateBPS)
			code := ""
			if basis < 0 {
				code = DailyErrorNegativeBasis
				recomputedTarget = current.Target
			} else if recomputedTarget < current.Applied {
				code = DailyErrorTargetBelowApplied
			}
			if code != "" {
				overage := current.Applied - recomputedTarget
				raw, _ := json.Marshal(map[string]string{"risk_code": code, "basis_total": basis.String(), "rebate_target": recomputedTarget.String(), "rebate_applied": current.Applied.String(), "overage": overage.String(), "source_risk_event_id": event.ID})
				current.Basis = basis
				current.Target = recomputedTarget
				current.PendingDelta = 0
				current.PendingTransactionNo = ""
				current.Status = DailyManualReview
				current.LastError = code
				current.UpdatedAt = at.UTC()
				s.dailySettlements[key] = current
				event.Reason = string(raw)
				event.Status = RiskEventReviewRequired
				event.ResolvedBy = nil
				event.ResolvedAt = nil
			} else {
				event.Status = RiskEventReleased
				event.ResolvedBy = &actor
				stamp := at.UTC()
				event.ResolvedAt = &stamp
			}
			s.audits = append(s.audits, "referral.risk.release:"+target.ID+":"+reason)
			resolved = *event
			return nil
		}
		return ErrNotFound
	})
	return resolved, err
}

func (s *MemoryStore) ListCommissionLedger(_ context.Context, userID string, page LedgerPage) ([]CommissionLedgerEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]CommissionLedgerEntry, 0)
	for _, entry := range s.commissionEntries {
		if entry.UserID == userID {
			items = append(items, entry)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].ID > items[j].ID
		}
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
	return sliceCommissionLedger(items, page), nil
}

func sliceCommissionLedger(items []CommissionLedgerEntry, page LedgerPage) []CommissionLedgerEntry {
	start := page.Offset
	if start >= len(items) {
		return []CommissionLedgerEntry{}
	}
	end := start + page.Limit
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}

func (s *MemoryStore) ListWithdrawalsByUser(_ context.Context, userID string) ([]WithdrawalRequest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]WithdrawalRequest, 0)
	for _, request := range s.withdrawals {
		if request.UserID == userID {
			out = append(out, request)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (s *MemoryStore) ListWithdrawalsAdmin(_ context.Context, filter AdminWithdrawalFilter) ([]WithdrawalRequest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]WithdrawalRequest, 0)
	for _, request := range s.withdrawals {
		if filter.Status == "" || string(request.Status) == filter.Status {
			out = append(out, request)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	start := filter.Offset
	if start >= len(out) {
		return []WithdrawalRequest{}, nil
	}
	end := start + filter.Limit
	if end > len(out) {
		end = len(out)
	}
	return out[start:end], nil
}
