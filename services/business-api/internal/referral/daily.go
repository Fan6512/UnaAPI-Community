package referral

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"
)

type BusinessDate string

const businessLocationName = "Asia/Shanghai"

func BusinessDateFromTime(at time.Time) BusinessDate {
	loc, _ := time.LoadLocation(businessLocationName)
	return BusinessDate(at.In(loc).Format("2006-01-02"))
}
func (d BusinessDate) Valid() bool {
	loc, _ := time.LoadLocation(businessLocationName)
	_, err := time.ParseInLocation("2006-01-02", string(d), loc)
	return err == nil
}
func BusinessDateBounds(d BusinessDate) (time.Time, time.Time, error) {
	if !d.Valid() {
		return time.Time{}, time.Time{}, ErrInvalidArgument
	}
	loc, err := time.LoadLocation(businessLocationName)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	s, err := time.ParseInLocation("2006-01-02", string(d), loc)
	return s, s.AddDate(0, 0, 1), err
}

type DailySettlementStatus string

const (
	DailyPending         DailySettlementStatus = "pending"
	DailyApplying        DailySettlementStatus = "applying"
	DailySettled         DailySettlementStatus = "settled"
	DailyRetryableFailed DailySettlementStatus = "retryable_failed"
	DailyManualReview    DailySettlementStatus = "manual_review"
)

type DailyBasis struct {
	InvitedUserID string
	Basis         Amount
}
type DailySettlement struct {
	ID, InvitedUserID                    string
	Date                                 BusinessDate
	InviterUserID                        string
	InviterRole                          Role
	RuleVersion                          string
	RateBPS                              int
	Basis, Target, Applied, PendingDelta Amount
	PendingTransactionNo                 string
	Status                               DailySettlementStatus
	LastError                            string
	UpdatedAt                            time.Time
}
type DailyRiskRecord struct {
	UserID, SettlementID, OriginalTransactionID, RiskCode string
	Amount                                                Amount
	Status                                                string
	CreatedAt                                             time.Time
	ResolvedAt                                            *time.Time
	OperatorNote                                          string
}
type DailySnapshot struct {
	Link Link
	Rule Rule
}

const (
	DailyErrorNegativeBasis          = "negative_basis"
	DailyErrorTargetBelowApplied     = "target_below_applied"
	DailyErrorCommitRecoveryMismatch = "commit_recovery_mismatch"
	DailyErrorStorageRetryable       = "storage_retryable"
)

// DailyRepository 是唯一仍可写入日结资金效果的 owner。实现必须在自己的
// 原子边界内重读真实消费基数和冻结快照。
type DailyRepository interface {
	EligibleBasis(context.Context, time.Time, time.Time) ([]DailyBasis, error)
	SettleDailyAtomic(context.Context, BusinessDate, string, time.Time) error
}
type DailySettlementService struct {
	repo DailyRepository
	now  func() time.Time
}

func NewDailySettlementService(repo DailyRepository) (*DailySettlementService, error) {
	if repo == nil {
		return nil, errors.New("daily repository is required")
	}
	return &DailySettlementService{repo: repo, now: time.Now}, nil
}
func (s *DailySettlementService) SettleBusinessDate(ctx context.Context, date BusinessDate) error {
	start, end, err := BusinessDateBounds(date)
	if err != nil {
		return err
	}
	bases, err := s.repo.EligibleBasis(ctx, start, end)
	if err != nil {
		return err
	}
	grouped := map[string]struct{}{}
	for _, b := range bases {
		if b.InvitedUserID != "" {
			grouped[b.InvitedUserID] = struct{}{}
		}
	}
	users := make([]string, 0, len(grouped))
	for uid := range grouped {
		users = append(users, uid)
	}
	sort.Strings(users)
	var failures []error
	for _, uid := range users {
		if err := s.repo.SettleDailyAtomic(ctx, date, uid, s.now().UTC()); err != nil {
			failures = append(failures, fmt.Errorf("daily %s/%s: %w", date, uid, err))
		}
	}
	return errors.Join(failures...)
}
func rateForSnapshot(s DailySnapshot) int {
	if s.Link.InviterRoleSnapshot == RoleAgent {
		return s.Rule.AgentRebateRateBPS
	}
	return s.Rule.UserRebateRateBPS
}
