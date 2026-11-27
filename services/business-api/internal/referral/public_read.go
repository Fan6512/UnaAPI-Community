package referral

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrInvalidCursor = errors.New("invalid referral cursor")
var errPublicProjection = errors.New("invalid referral public projection")

type PublicProfile struct {
	ReferralCode string      `json:"referral_code"`
	Role         Role        `json:"role"`
	AgentStatus  AgentStatus `json:"agent_status"`
}

type PublicRule struct {
	Version               string       `json:"version"`
	UserRebateRateBPS     int          `json:"user_rebate_rate_bps"`
	AgentRebateRateBPS    int          `json:"agent_rebate_rate_bps"`
	WithdrawMinAmount     Amount       `json:"withdraw_min_amount"`
	DefaultPayoutMethod   PayoutMethod `json:"default_payout_method"`
	ManualReviewThreshold Amount       `json:"manual_review_threshold"`
	EffectiveFrom         time.Time    `json:"effective_from"`
}

// PublicCommissionAccount 仅为现有历史佣金消费者保留，不代表活跃返利余额。
type PublicCommissionAccount struct {
	PendingAmount   Amount `json:"pending_amount"`
	AvailableAmount Amount `json:"available_amount"`
	FrozenAmount    Amount `json:"frozen_amount"`
	PaidAmount      Amount `json:"paid_amount"`
}

type PublicOverview struct {
	Profile                     PublicProfile           `json:"profile"`
	InviteCount                 int                     `json:"invite_count"`
	HistoricalCommissionAccount PublicCommissionAccount `json:"commission_account"`
	CurrentRule                 *PublicRule             `json:"current_rule,omitempty"`
}

func publicOverview(value Overview) (PublicOverview, error) {
	switch value.Profile.Role {
	case RoleUser, RoleAgent:
	default:
		return PublicOverview{}, errPublicProjection
	}
	switch value.Profile.AgentStatus {
	case AgentStatusNone, AgentStatusActive, AgentStatusPaused, AgentStatusRevoked:
	default:
		return PublicOverview{}, errPublicProjection
	}
	account := value.CommissionAccount
	if value.InviteCount < 0 || !publicAmount(account.PendingAmount) || !publicAmount(account.AvailableAmount) || !publicAmount(account.FrozenAmount) || !publicAmount(account.PaidAmount) {
		return PublicOverview{}, errPublicProjection
	}
	result := PublicOverview{
		Profile:     PublicProfile{ReferralCode: value.Profile.ReferralCode, Role: value.Profile.Role, AgentStatus: value.Profile.AgentStatus},
		InviteCount: value.InviteCount,
		HistoricalCommissionAccount: PublicCommissionAccount{
			PendingAmount: value.CommissionAccount.PendingAmount, AvailableAmount: value.CommissionAccount.AvailableAmount,
			FrozenAmount: value.CommissionAccount.FrozenAmount, PaidAmount: value.CommissionAccount.PaidAmount,
		},
	}
	if value.CurrentRule != nil {
		rule := value.CurrentRule
		if rule.UserRebateRateBPS < 0 || rule.UserRebateRateBPS > 10000 || rule.AgentRebateRateBPS < 0 || rule.AgentRebateRateBPS > 10000 || !publicAmount(rule.WithdrawMinAmount) || !publicAmount(rule.ManualReviewThreshold) {
			return PublicOverview{}, errPublicProjection
		}
		switch rule.DefaultPayoutMethod {
		case PayoutMethodAlipayManual, PayoutMethodWechatManual, PayoutMethodBankManual:
		default:
			return PublicOverview{}, errPublicProjection
		}
		result.CurrentRule = &PublicRule{
			Version: value.CurrentRule.Version, UserRebateRateBPS: value.CurrentRule.UserRebateRateBPS,
			AgentRebateRateBPS: value.CurrentRule.AgentRebateRateBPS, WithdrawMinAmount: value.CurrentRule.WithdrawMinAmount,
			DefaultPayoutMethod: value.CurrentRule.DefaultPayoutMethod, ManualReviewThreshold: value.CurrentRule.ManualReviewThreshold,
			EffectiveFrom: value.CurrentRule.EffectiveFrom,
		}
	}
	return result, nil
}

func publicAmount(value Amount) bool { return value >= 0 && value <= MaxAmount }

type DailySettlementCursor struct {
	BusinessDate BusinessDate
	ID           string
}

type DailySettlementReader interface {
	ListDailySettlements(context.Context, string, int, *DailySettlementCursor) ([]DailySettlement, error)
}

type DailySettlementView struct {
	ID            string                `json:"id"`
	BusinessDate  BusinessDate          `json:"business_date"`
	BasisAmount   Amount                `json:"basis_amount"`
	RateBPS       int                   `json:"rate_bps"`
	TargetAmount  Amount                `json:"target_amount"`
	AppliedAmount Amount                `json:"applied_amount"`
	Status        DailySettlementStatus `json:"status"`
	UpdatedAt     time.Time             `json:"updated_at"`
}

type DailySettlementPage struct {
	Settlements []DailySettlementView `json:"settlements"`
	NextCursor  string                `json:"next_cursor,omitempty"`
}

type dailyCursorPayload struct {
	BusinessDate BusinessDate `json:"business_date"`
	ID           string       `json:"id"`
}

func (s *Service) ListDailySettlements(ctx context.Context, inviterUserID, cursor string, limit int) (DailySettlementPage, error) {
	inviterUserID = strings.TrimSpace(inviterUserID)
	if inviterUserID == "" {
		return DailySettlementPage{}, ErrInvalidArgument
	}
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		return DailySettlementPage{}, ErrInvalidArgument
	}
	decoded, err := decodeDailyCursor(cursor)
	if err != nil {
		return DailySettlementPage{}, err
	}
	reader, ok := s.repo.(DailySettlementReader)
	if !ok {
		return DailySettlementPage{}, errPublicProjection
	}
	items, err := reader.ListDailySettlements(ctx, inviterUserID, limit+1, decoded)
	if err != nil {
		return DailySettlementPage{}, fmt.Errorf("%w: %w", errPublicProjection, err)
	}
	page := DailySettlementPage{Settlements: make([]DailySettlementView, 0, min(limit, len(items)))}
	visible := items
	if len(visible) > limit {
		visible = visible[:limit]
	}
	for _, item := range visible {
		if _, _, err := BusinessDateBounds(item.Date); err != nil {
			return DailySettlementPage{}, errPublicProjection
		}
		if item.RateBPS < 0 || item.RateBPS > 10000 || !publicAmount(item.Basis) || !publicAmount(item.Target) || !publicAmount(item.Applied) {
			return DailySettlementPage{}, errPublicProjection
		}
		switch item.Status {
		case DailyPending, DailyApplying, DailySettled, DailyRetryableFailed, DailyManualReview:
		default:
			return DailySettlementPage{}, errPublicProjection
		}
		page.Settlements = append(page.Settlements, DailySettlementView{
			ID: item.ID, BusinessDate: item.Date, BasisAmount: item.Basis, RateBPS: item.RateBPS,
			TargetAmount: item.Target, AppliedAmount: item.Applied, Status: item.Status, UpdatedAt: item.UpdatedAt,
		})
	}
	if len(items) > limit {
		last := visible[len(visible)-1]
		page.NextCursor = encodeDailyCursor(DailySettlementCursor{BusinessDate: last.Date, ID: last.ID})
	}
	return page, nil
}

func encodeDailyCursor(cursor DailySettlementCursor) string {
	raw, _ := json.Marshal(dailyCursorPayload{BusinessDate: cursor.BusinessDate, ID: cursor.ID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeDailyCursor(value string) (*DailySettlementCursor, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if len(value) > 512 {
		return nil, ErrInvalidCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, ErrInvalidCursor
	}
	var payload dailyCursorPayload
	if json.Unmarshal(raw, &payload) != nil || strings.TrimSpace(payload.ID) == "" || len(payload.ID) > 32 {
		return nil, ErrInvalidCursor
	}
	if _, _, err := BusinessDateBounds(payload.BusinessDate); err != nil {
		return nil, ErrInvalidCursor
	}
	return &DailySettlementCursor{BusinessDate: payload.BusinessDate, ID: payload.ID}, nil
}
