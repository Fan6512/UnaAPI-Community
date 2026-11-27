package referral

import (
	"context"
	"strings"
	"time"
)

func (s *Service) AdminRules(ctx context.Context, status string, page LedgerPage) ([]Rule, error) {
	page, err := normalizeLedgerPage(page)
	if err != nil {
		return nil, err
	}
	if status != "" && status != string(RuleStatusDraft) && status != string(RuleStatusActive) && status != string(RuleStatusRetired) {
		return nil, ErrInvalidArgument
	}
	r, ok := s.repo.(RuleAdminRepository)
	if !ok {
		return nil, ErrInvalidArgument
	}
	return r.ListRules(ctx, status, page)
}
func (s *Service) CreateRule(ctx context.Context, rule Rule, actor string) (Rule, error) {
	if rule.Version == "" || rule.Status != RuleStatusDraft || rule.UserRebateRateBPS < 0 || rule.UserRebateRateBPS > 10000 || rule.AgentRebateRateBPS < 0 || rule.AgentRebateRateBPS > 10000 || rule.PromoMaxDiscountBPS < 0 || rule.PromoMaxDiscountBPS > 10000 {
		return Rule{}, ErrInvalidArgument
	}
	r, ok := s.repo.(RuleAdminRepository)
	if !ok {
		return Rule{}, ErrInvalidArgument
	}
	return r.CreateRule(ctx, rule, actor)
}
func (s *Service) PublishRule(ctx context.Context, version, actor string, at time.Time) (Rule, error) {
	r, ok := s.repo.(RuleAdminRepository)
	if !ok {
		return Rule{}, ErrInvalidArgument
	}
	return r.PublishRule(ctx, strings.TrimSpace(version), strings.TrimSpace(actor), at.UTC())
}
func (s *Service) RetireRule(ctx context.Context, version, actor string, at time.Time) (Rule, error) {
	r, ok := s.repo.(RuleAdminRepository)
	if !ok {
		return Rule{}, ErrInvalidArgument
	}
	return r.RetireRule(ctx, strings.TrimSpace(version), strings.TrimSpace(actor), at.UTC())
}

func (s *Service) AdminRiskEvents(ctx context.Context, filter RiskEventFilter) ([]ReferralRiskEvent, error) {
	page, err := normalizeLedgerPage(filter.LedgerPage)
	if err != nil {
		return nil, err
	}
	filter.LedgerPage = page
	r, ok := s.repo.(RiskAdminRepository)
	if !ok {
		return nil, ErrInvalidArgument
	}
	return r.ListRiskEvents(ctx, filter)
}
func (s *Service) ResolveRiskEvent(ctx context.Context, id, action, actor, reason string, at time.Time) (ReferralRiskEvent, error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(actor) == "" || strings.TrimSpace(reason) == "" {
		return ReferralRiskEvent{}, ErrInvalidArgument
	}
	r, ok := s.repo.(RiskAdminRepository)
	if !ok {
		return ReferralRiskEvent{}, ErrInvalidArgument
	}
	return r.ResolveRiskEvent(ctx, strings.TrimSpace(id), strings.TrimSpace(action), strings.TrimSpace(actor), strings.TrimSpace(reason), at.UTC())
}

// DetectRisk 将命中的风控证据以幂等事件落库，并同步把业务对象置为人工复核状态。
func (s *Service) DetectRisk(ctx context.Context, in RiskDetectionInput) (ReferralRiskEvent, error) {
	if in.TargetType != "withdrawal" || strings.TrimSpace(in.TargetID) == "" || strings.TrimSpace(in.RuleVersion) == "" || strings.TrimSpace(in.Reason) == "" {
		return ReferralRiskEvent{}, ErrInvalidArgument
	}
	if in.At.IsZero() {
		in.At = s.now().UTC()
	}
	r, ok := s.repo.(RiskDetectionRepository)
	if !ok {
		return ReferralRiskEvent{}, ErrInvalidArgument
	}
	e, err := r.CreateReferralRiskEvent(ctx, in)
	if err != nil {
		return ReferralRiskEvent{}, err
	}
	switch in.TargetType {
	case "withdrawal":
		err = r.MarkWithdrawalRisk(ctx, in.TargetID, e.ID, "review_required")
	}
	if err != nil {
		return ReferralRiskEvent{}, err
	}
	return e, nil
}

// EvaluateRiskSignals 只使用脱敏指纹和金额/次数快照，不接触明文收款资料。
func EvaluateRiskSignals(in RiskSignalInput) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(v string) {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	for _, v := range in.KnownPayeeAccountHashes {
		if v != "" && v == in.PayeeAccountHash {
			add("same_payee_account")
		}
	}
	for _, v := range in.KnownRegistrationIPs {
		if v != "" && v == in.RegistrationIPHash {
			add("same_registration_ip")
		}
	}
	for _, v := range in.KnownRegistrationDevices {
		if v != "" && v == in.RegistrationDeviceHash {
			add("same_registration_device")
		}
	}
	if in.WithdrawalCount >= 5 {
		add("high_frequency_withdrawal")
	}
	if in.SplitCount >= 3 {
		add("split_withdrawal")
	}
	if in.RefundWithinSeconds > 0 && in.RefundWithinSeconds <= 900 {
		add("rapid_refund")
	}
	if in.NoRealConsumption {
		add("no_real_consumption")
	}
	return out
}

func (s *Service) DetectRiskSignals(ctx context.Context, in RiskSignalInput) ([]ReferralRiskEvent, error) {
	reasons := EvaluateRiskSignals(in)
	events := make([]ReferralRiskEvent, 0, len(reasons))
	for _, reason := range reasons {
		e, err := s.DetectRisk(ctx, RiskDetectionInput{TargetType: in.TargetType, TargetID: in.TargetID, RuleVersion: in.RuleVersion, Reason: reason, At: in.At})
		if err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, nil
}

// normalizeLedgerPage 限制只读分页开销，避免明细接口被用作全表导出。
func normalizeLedgerPage(page LedgerPage) (LedgerPage, error) {
	if page.Limit == 0 {
		page.Limit = 20
	}
	if page.Limit < 1 || page.Limit > 100 || page.Offset < 0 {
		return LedgerPage{}, ErrInvalidArgument
	}
	return page, nil
}

func (s *Service) CommissionLedger(ctx context.Context, userID string, page LedgerPage) ([]CommissionLedgerEntry, error) {
	page, err := normalizeLedgerPage(page)
	if err != nil {
		return nil, err
	}
	profile, err := s.repo.ProfileByUserID(ctx, strings.TrimSpace(userID))
	if err != nil {
		return nil, err
	}
	if profile.Role != RoleAgent {
		return nil, ErrForbidden
	}
	return s.repo.ListCommissionLedger(ctx, userID, page)
}

func (s *Service) AdminWithdrawals(ctx context.Context, filter AdminWithdrawalFilter) ([]WithdrawalRequest, error) {
	page, err := normalizeLedgerPage(filter.LedgerPage)
	if err != nil {
		return nil, err
	}
	filter.LedgerPage = page
	switch WithdrawalStatus(filter.Status) {
	case "", WithdrawalStatusPendingReview, WithdrawalStatusApproved, WithdrawalStatusRejected, WithdrawalStatusPaid:
	default:
		return nil, ErrInvalidArgument
	}
	return s.repo.ListWithdrawalsAdmin(ctx, filter)
}

func (s *Service) ListWithdrawalsByUser(ctx context.Context, userID string) ([]WithdrawalRequest, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, ErrInvalidArgument
	}
	return s.repo.ListWithdrawalsByUser(ctx, userID)
}
