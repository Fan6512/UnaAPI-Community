package referral

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var (
	ErrNotFound             = errors.New("referral not found")
	ErrInvalidArgument      = errors.New("invalid referral argument")
	ErrReferralCodeExists   = errors.New("referral code already exists")
	ErrReferralCodeNotFound = errors.New("referral code not found")
	ErrAlreadyBound         = errors.New("referral link already exists")
	ErrSelfInvite           = errors.New("self referral is not allowed")
	ErrForbidden            = errors.New("forbidden")
	ErrNoActiveRule         = errors.New("no active referral rule")
	ErrInsufficientBalance  = errors.New("insufficient referral balance")
	ErrInvalidStatus        = errors.New("invalid referral status")
)

type Role string

const (
	RoleUser  Role = "user"
	RoleAgent Role = "agent"
)

type AgentStatus string

const (
	AgentStatusNone    AgentStatus = "none"
	AgentStatusActive  AgentStatus = "active"
	AgentStatusPaused  AgentStatus = "paused"
	AgentStatusRevoked AgentStatus = "revoked"
)

type LinkSource string

const (
	LinkSourceRegister        LinkSource = "register"
	LinkSourceAdminCorrection LinkSource = "admin_correction"
)

type LinkStatus string

const (
	LinkStatusActive LinkStatus = "active"
	LinkStatusVoided LinkStatus = "voided"
)

type RuleStatus string

const (
	RuleStatusDraft   RuleStatus = "draft"
	RuleStatusActive  RuleStatus = "active"
	RuleStatusRetired RuleStatus = "retired"
)

// Amount 使用人民币万分位，和钱包金额精度保持一致但不复用钱包 owner。
type Amount int64

const MaxAmount Amount = 999999999999

func ParseAmount(value string) (Amount, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, ErrInvalidArgument
	}
	sign := int64(1)
	if strings.HasPrefix(value, "-") {
		sign = -1
		value = strings.TrimPrefix(value, "-")
	} else if strings.HasPrefix(value, "+") {
		value = strings.TrimPrefix(value, "+")
	}
	parts := strings.Split(value, ".")
	if len(parts) > 2 || parts[0] == "" {
		return 0, ErrInvalidArgument
	}
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || whole > int64(MaxAmount)/10000 {
		return 0, ErrInvalidArgument
	}
	fraction := ""
	if len(parts) == 2 {
		fraction = parts[1]
	}
	if len(fraction) > 4 {
		return 0, ErrInvalidArgument
	}
	for len(fraction) < 4 {
		fraction += "0"
	}
	frac := int64(0)
	if fraction != "" {
		frac, err = strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return 0, ErrInvalidArgument
		}
	}
	return Amount(sign * (whole*10000 + frac)), nil
}

func (a Amount) String() string {
	value := int64(a)
	sign := ""
	if value < 0 {
		sign = "-"
		value = -value
	}
	return fmt.Sprintf("%s%d.%04d", sign, value/10000, value%10000)
}

func (a Amount) MarshalJSON() ([]byte, error) {
	return json.Marshal(a.String())
}

type PayoutMethod string

const (
	PayoutMethodAlipayManual PayoutMethod = "alipay_manual"
	PayoutMethodWechatManual PayoutMethod = "wechat_manual"
	PayoutMethodBankManual   PayoutMethod = "bank_manual"
)

type Profile struct {
	UserID            string      `json:"user_id"`
	ReferralCode      string      `json:"referral_code"`
	Role              Role        `json:"role"`
	AgentStatus       AgentStatus `json:"agent_status"`
	AgentMarkedBy     *string     `json:"agent_marked_by,omitempty"`
	AgentMarkedAt     *time.Time  `json:"agent_marked_at,omitempty"`
	AgentPausedReason *string     `json:"agent_paused_reason,omitempty"`
	CreatedAt         time.Time   `json:"created_at"`
	UpdatedAt         time.Time   `json:"updated_at"`
}

type Link struct {
	ID                   string     `json:"id"`
	InvitedUserID        string     `json:"invited_user_id"`
	InviterUserID        string     `json:"inviter_user_id"`
	InviterRoleSnapshot  Role       `json:"inviter_role_snapshot"`
	ReferralCodeSnapshot string     `json:"referral_code_snapshot"`
	Source               LinkSource `json:"source"`
	Status               LinkStatus `json:"status"`
	BoundAt              time.Time  `json:"bound_at"`
	VoidedBy             *string    `json:"voided_by,omitempty"`
	VoidedAt             *time.Time `json:"voided_at,omitempty"`
	VoidReason           *string    `json:"void_reason,omitempty"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

type Rule struct {
	ID                       string       `json:"id"`
	Version                  string       `json:"version"`
	UserRebateRateBPS        int          `json:"user_rebate_rate_bps"`
	AgentRebateRateBPS       int          `json:"agent_rebate_rate_bps"`
	PromoMaxDiscountBPS      int          `json:"promo_max_discount_bps"`
	WithdrawMinAmount        Amount       `json:"withdraw_min_amount"`
	DefaultPayoutMethod      PayoutMethod `json:"default_payout_method"`
	SettlementDelayDays      int          `json:"settlement_delay_days"`
	DailyWithdrawCountLimit  int          `json:"daily_withdraw_count_limit"`
	DailyWithdrawAmountLimit Amount       `json:"daily_withdraw_amount_limit"`
	ManualReviewThreshold    Amount       `json:"manual_review_threshold"`
	Status                   RuleStatus   `json:"status"`
	EffectiveFrom            time.Time    `json:"effective_from"`
	CreatedAt                time.Time    `json:"created_at"`
	UpdatedAt                time.Time    `json:"updated_at"`
}

type RiskSignalInput struct {
	TargetType               string
	TargetID                 string
	RuleVersion              string
	PayeeAccountHash         string
	KnownPayeeAccountHashes  []string
	RegistrationIPHash       string
	RegistrationDeviceHash   string
	KnownRegistrationIPs     []string
	KnownRegistrationDevices []string
	WithdrawalCount          int
	WithdrawalAmount         Amount
	SplitCount               int
	RefundWithinSeconds      int64
	RechargeAmount           Amount
	ConsumptionAmount        Amount
	NoRealConsumption        bool
	At                       time.Time
}

// LedgerPage 使用稳定的 offset/limit 只读分页，调用方只能读取自己的账本。
type LedgerPage struct {
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

type AdminWithdrawalFilter struct {
	Status string `json:"status,omitempty"`
	LedgerPage
}

type ProfileFilter struct {
	Role        string
	AgentStatus string
	LedgerPage
}
type AdminAuditLog struct {
	ID          string    `json:"id"`
	ActorUserID string    `json:"actor_user_id"`
	Action      string    `json:"action"`
	TargetType  string    `json:"target_type"`
	TargetID    string    `json:"target_id"`
	Reason      string    `json:"reason,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}
type AuditLogFilter struct {
	TargetType, TargetID, Action string
	LedgerPage
}

type RiskEventStatus string

const (
	RiskEventReviewRequired RiskEventStatus = "review_required"
	RiskEventHeld           RiskEventStatus = "held"
	RiskEventReleased       RiskEventStatus = "released"
	RiskEventRejected       RiskEventStatus = "rejected"
)

type ReferralRiskEvent struct {
	ID          string          `json:"id"`
	TargetType  string          `json:"target_type"`
	TargetID    string          `json:"target_id"`
	RuleVersion string          `json:"rule_version"`
	Reason      string          `json:"reason"`
	Status      RiskEventStatus `json:"status"`
	CreatedAt   time.Time       `json:"created_at"`
	ResolvedAt  *time.Time      `json:"resolved_at,omitempty"`
	ResolvedBy  *string         `json:"resolved_by,omitempty"`
}
type RiskDetectionInput struct {
	TargetType  string
	TargetID    string
	RuleVersion string
	Reason      string
	At          time.Time
}
type RiskDetectionRepository interface {
	CreateReferralRiskEvent(ctx context.Context, input RiskDetectionInput) (ReferralRiskEvent, error)
	MarkWithdrawalRisk(ctx context.Context, withdrawalID string, eventID string, status string) error
}
type RegistrationFingerprintRepository interface {
	SetRegistrationFingerprints(ctx context.Context, invitedUserID, ipHash, deviceHash string) error
}
type PayeeFingerprintRepository interface {
	ExistingPayeeAccountHashes(ctx context.Context, hash string, limit int) ([]string, error)
}
type RiskEventFilter struct {
	Status, TargetType string
	LedgerPage
}

type CommissionAccount struct {
	UserID          string    `json:"user_id"`
	PendingAmount   Amount    `json:"pending_amount"`
	AvailableAmount Amount    `json:"available_amount"`
	FrozenAmount    Amount    `json:"frozen_amount"`
	PaidAmount      Amount    `json:"paid_amount"`
	ReversedAmount  Amount    `json:"reversed_amount"`
	Version         uint64    `json:"version"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type CommissionLedgerEntry struct {
	ID               string    `json:"id"`
	UserID           string    `json:"user_id"`
	Type             string    `json:"type"`
	Bucket           string    `json:"bucket"`
	Amount           Amount    `json:"amount"`
	PendingAfter     Amount    `json:"pending_after"`
	AvailableAfter   Amount    `json:"available_after"`
	FrozenAfter      Amount    `json:"frozen_after"`
	PaidAfter        Amount    `json:"paid_after"`
	RelatedRequestID *string   `json:"related_request_id,omitempty"`
	TransactionNo    string    `json:"transaction_no"`
	CreatedAt        time.Time `json:"created_at"`
}

type WithdrawalStatus string

const (
	WithdrawalStatusPendingReview WithdrawalStatus = "pending_review"
	WithdrawalStatusApproved      WithdrawalStatus = "approved"
	WithdrawalStatusRejected      WithdrawalStatus = "rejected"
	WithdrawalStatusPaid          WithdrawalStatus = "paid"
)

type WithdrawalRequest struct {
	ID                         string           `json:"id"`
	UserID                     string           `json:"user_id"`
	Amount                     Amount           `json:"amount"`
	FeeAmount                  Amount           `json:"fee_amount"`
	NetAmount                  Amount           `json:"net_amount"`
	PayoutMethod               PayoutMethod     `json:"payout_method"`
	PayeeDisplayName           string           `json:"payee_display_name"`
	PayeeAccountMasked         string           `json:"payee_account_masked"`
	PayeeEncryptedRef          string           `json:"-"`
	PayeeAccountHash           string           `json:"-"`
	Status                     WithdrawalStatus `json:"status"`
	RuleVersionSnapshot        string           `json:"rule_version_snapshot"`
	MinAmountSnapshot          Amount           `json:"min_amount_snapshot"`
	ReviewBy                   *string          `json:"review_by,omitempty"`
	ReviewAt                   *time.Time       `json:"review_at,omitempty"`
	ReviewReason               *string          `json:"review_reason,omitempty"`
	PaidBy                     *string          `json:"paid_by,omitempty"`
	PaidAt                     *time.Time       `json:"paid_at,omitempty"`
	PaymentProofSummary        *string          `json:"payment_proof_summary,omitempty"`
	CreatedAt                  time.Time        `json:"created_at"`
	UpdatedAt                  time.Time        `json:"updated_at"`
	AuthorizationVersion       string           `json:"-"`
	PersonalInfoConsentVersion string           `json:"-"`
	AgreedAt                   *time.Time       `json:"-"`
	IPHash                     string           `json:"-"`
	UserAgentHash              string           `json:"-"`
	SecondConfirmationRequired bool             `json:"second_confirmation_required,omitempty"`
	SecondConfirmationBy       *string          `json:"second_confirmation_by,omitempty"`
	SecondConfirmationAt       *time.Time       `json:"second_confirmation_at,omitempty"`
}

type Overview struct {
	Profile           Profile           `json:"profile"`
	InviteCount       int               `json:"invite_count"`
	CommissionAccount CommissionAccount `json:"commission_account"`
	CurrentRule       *Rule             `json:"current_rule,omitempty"`
}

type RegistrationTracker interface {
	TrackRegistration(ctx context.Context, userID, referralCode string, at time.Time) error
}

type Repository interface {
	EnsureProfile(ctx context.Context, profile Profile) (Profile, error)
	ProfileByUserID(ctx context.Context, userID string) (Profile, error)
	ProfileByCode(ctx context.Context, referralCode string) (Profile, error)
	BindLink(ctx context.Context, link Link) (Link, error)
	LinkByInvitedUser(ctx context.Context, invitedUserID string) (Link, error)
	CountInvitees(ctx context.Context, inviterUserID string) (int, error)
	MarkAgent(ctx context.Context, userID, actorUserID, reason string, at time.Time) (Profile, error)
	ActiveRule(ctx context.Context, at time.Time) (Rule, error)
	CommissionAccountByUserID(ctx context.Context, userID string) (CommissionAccount, error)
	ListCommissionLedger(ctx context.Context, userID string, page LedgerPage) ([]CommissionLedgerEntry, error)
	ListWithdrawalsAdmin(ctx context.Context, filter AdminWithdrawalFilter) ([]WithdrawalRequest, error)
	ListProfilesAdmin(ctx context.Context, filter ProfileFilter) ([]Profile, error)
	ListAuditLogsAdmin(ctx context.Context, filter AuditLogFilter) ([]AdminAuditLog, error)
	PauseAgent(ctx context.Context, userID, actorUserID, reason string, at time.Time) (Profile, error)
	ResumeAgent(ctx context.Context, userID, actorUserID, reason string, at time.Time) (Profile, error)
	ListWithdrawalsByUser(ctx context.Context, userID string) ([]WithdrawalRequest, error)
}

// RuleAdminRepository 提供后台规则版本管理能力，独立于结算账本接口以保持兼容。
type RuleAdminRepository interface {
	CreateRule(ctx context.Context, rule Rule, actorID string) (Rule, error)
	ListRules(ctx context.Context, status string, page LedgerPage) ([]Rule, error)
	PublishRule(ctx context.Context, version, actorID string, at time.Time) (Rule, error)
	RetireRule(ctx context.Context, version, actorID string, at time.Time) (Rule, error)
}
type RiskAdminRepository interface {
	ListRiskEvents(ctx context.Context, filter RiskEventFilter) ([]ReferralRiskEvent, error)
	ResolveRiskEvent(ctx context.Context, id, action, actor, reason string, at time.Time) (ReferralRiskEvent, error)
}
