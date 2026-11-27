package wallet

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
	ErrNotFound                 = errors.New("wallet not found")
	ErrValidation               = errors.New("validation failed")
	ErrInvalidCursor            = errors.New("invalid cursor")
	ErrInsufficientBalance      = errors.New("insufficient wallet balance")
	ErrInsufficientFrozenAmount = errors.New("insufficient frozen balance")
	ErrInsufficientPromoBalance = errors.New("insufficient promo balance")
	ErrIdempotencyConflict      = errors.New("transaction number already used by another mutation")
	ErrConcurrentUpdate         = errors.New("wallet was updated concurrently")
	ErrAmountOverflow           = errors.New("wallet amount exceeds DECIMAL(12,4)")
	ErrInvalidFundingSource     = errors.New("funding source is not allowed")
)

const MaxAmount Amount = 999999999999 // 99,999,999.9999 yuan in ten-thousandths.

// Amount stores ten-thousandths of one yuan and matches DECIMAL(12,4).
type Amount int64

func ParseAmount(value string) (Amount, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, ErrValidation
	}
	sign := int64(1)
	if value[0] == '-' {
		sign = -1
		value = value[1:]
	} else if value[0] == '+' {
		value = value[1:]
	}
	parts := strings.Split(value, ".")
	if len(parts) > 2 || parts[0] == "" {
		return 0, ErrValidation
	}
	for _, digit := range parts[0] {
		if digit < '0' || digit > '9' {
			return 0, ErrValidation
		}
	}
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || whole > 99999999 {
		return 0, ErrValidation
	}
	fraction := ""
	if len(parts) == 2 {
		fraction = parts[1]
	}
	if len(fraction) > 4 {
		return 0, ErrValidation
	}
	for _, digit := range fraction {
		if digit < '0' || digit > '9' {
			return 0, ErrValidation
		}
	}
	for len(fraction) < 4 {
		fraction += "0"
	}
	frac := int64(0)
	if fraction != "" {
		frac, err = strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return 0, ErrValidation
		}
	}
	amount := Amount(sign * (whole*10000 + frac))
	if amount > MaxAmount || amount < -MaxAmount {
		return 0, ErrValidation
	}
	return amount, nil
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
func (a Amount) MarshalJSON() ([]byte, error) { return json.Marshal(a.String()) }
func (a *Amount) UnmarshalJSON(raw []byte) error {
	var value string
	if err:=json.Unmarshal(raw,&value);err!=nil{return err}
	parsed,err:=ParseAmount(value);if err!=nil{return err};*a=parsed;return nil
}

type TransactionType string

const (
	TransactionRecharge      TransactionType = "recharge"
	TransactionConsume       TransactionType = "consume"
	TransactionFreeze        TransactionType = "freeze"
	TransactionUnfreeze      TransactionType = "unfreeze"
	TransactionFreezeRefund  TransactionType = "freeze_refund"
	TransactionRefund        TransactionType = "refund"
	TransactionAdjust        TransactionType = "adjust"
	TransactionPromoCredit   TransactionType = "promo_credit"
	TransactionPromoConvert  TransactionType = "promo_convert"
	TransactionRebateReverse TransactionType = "rebate_reverse"
	TransactionOutflow      TransactionType = "outflow"
)

// FundingSource 是钱包资金归因的固定枚举；未知来源不得被当作合格入金。
type FundingSource string

const (
	FundingSourcePayment          FundingSource = "payment"
	FundingSourceRedemptionCode   FundingSource = "redemption_code"
	FundingSourceAdminRemediation FundingSource = "admin_remediation"
	FundingSourcePromoConversion  FundingSource = "promo_conversion"
	FundingSourceAdminAdjustment  FundingSource = "admin_adjustment"
	FundingSourceRefund           FundingSource = "refund"
	FundingSourceOther            FundingSource = "other"
)

type BalanceScope string

const (
	ScopeAvailable BalanceScope = "available"
	ScopeFrozen    BalanceScope = "frozen"
	ScopeTransfer  BalanceScope = "transfer"
)

type Wallet struct {
	ID                    string    `json:"id"`
	UserID                string    `json:"-"`
	Balance               Amount    `json:"balance"`
	FreezeBalance         Amount    `json:"freeze_balance"`
	PromoBalance          Amount    `json:"promo_balance"`
	RebateEligibleBalance Amount    `json:"-"`
	RechargeFrozenBalance Amount `json:"-"`
	PromoFrozenBalance Amount `json:"-"`
	Version               uint64    `json:"version"`
	UpdatedAt             time.Time `json:"updated_at"`
}

type Transaction struct {
	ID                         string          `json:"id"`
	UserID                     string          `json:"-"`
	WalletID                   string          `json:"-"`
	Type                       TransactionType `json:"type"`
	BalanceScope               BalanceScope    `json:"balance_scope"`
	Amount                     Amount          `json:"amount"`
	BalanceAfter               Amount          `json:"balance_after"`
	FreezeBalanceAfter         Amount          `json:"freeze_balance_after"`
	PromoBalanceAfter          Amount          `json:"promo_balance_after"`
	RebateEligibleBalanceAfter Amount          `json:"-"`
	FundingSource              FundingSource   `json:"funding_source,omitempty"`
	RebateEligibleDelta        Amount          `json:"rebate_eligible_delta"`
	RebateBasisDelta           Amount          `json:"rebate_basis_delta"`
	RebateBusinessDate         *time.Time      `json:"rebate_business_date,omitempty"`
	TransactionNo              string          `json:"transaction_no"`
	RelatedOrderID             *string         `json:"related_order_id,omitempty"`
	RelatedLogID               *string         `json:"related_log_id,omitempty"`
	RelatedTransactionID       *string         `json:"related_transaction_id,omitempty"`
	CreatedAt                  time.Time       `json:"created_at"`
	Sources SourceAmounts `json:"sources"`
	RequestedSources SourceAmounts `json:"-"`
}

type AdminMutationContext struct {
	ActorUserID     string
	ActorRole       string
	Reason          string
	RequestID       string
	IP              string
	PreventNegative bool
}

type WriteCommand struct {
	UserID               string
	TransactionNo        string
	Type                 TransactionType
	Amount               Amount
	ConsumeFrom          BalanceScope
	AllowOverdraft       bool
	RelatedOrderID       *string
	RelatedLogID         *string
	RelatedTransactionID *string
	FundingSource        FundingSource
	RebateBusinessDate   *time.Time
	RebateEligibleDelta  Amount
	RebateBasisDelta     Amount
	Admin                *AdminMutationContext
	Sources SourceAmounts
}

type Mutation struct {
	WriteCommand
	TransactionID string
	OutboxEventID string
	CreatedAt     time.Time
}

type ApplyResult struct {
	Wallet      Wallet      `json:"wallet"`
	Transaction Transaction `json:"transaction"`
	Idempotent  bool        `json:"idempotent"`
}

type Cursor struct {
	CreatedAt time.Time
	ID        string
}

type Repository interface {
	GetByUser(context.Context, string) (Wallet, error)
	ListTransactions(context.Context, string, int, *Cursor) ([]Transaction, error)
	ApplyMutation(context.Context, Mutation) (ApplyResult, error)
}

func NormalizeMutation(m Mutation) (Mutation, error) {
	m.RelatedOrderID = cloneOptionalString(m.RelatedOrderID)
	m.RelatedLogID = cloneOptionalString(m.RelatedLogID)
	m.RelatedTransactionID = cloneOptionalString(m.RelatedTransactionID)
	m.RebateBusinessDate = cloneOptionalTime(m.RebateBusinessDate)
	m.UserID = strings.TrimSpace(m.UserID)
	m.TransactionNo = strings.TrimSpace(m.TransactionNo)
	m.TransactionID = strings.TrimSpace(m.TransactionID)
	m.OutboxEventID = strings.TrimSpace(m.OutboxEventID)
	if m.UserID == "" || len(m.UserID) > 32 || m.TransactionID == "" || len(m.TransactionID) > 32 || m.OutboxEventID == "" || len(m.OutboxEventID) > 32 {
		return Mutation{}, ErrValidation
	}
	if m.TransactionNo == "" || len(m.TransactionNo) > 64 || !safeTransactionNo(m.TransactionNo) {
		return Mutation{}, ErrValidation
	}
	if m.CreatedAt.IsZero() {
		return Mutation{}, ErrValidation
	}
	if m.Type==TransactionRefund || m.Type==TransactionPromoConvert {return Mutation{},ErrInvalidFundingSource}
	if m.RebateEligibleDelta!=0 || m.RebateBasisDelta!=0 { return Mutation{},ErrValidation }
	if !m.Sources.Valid() {
		return Mutation{}, ErrValidation
	}
	if m.Sources.Total()!=0 && m.Type!=TransactionFreeze && m.Type!=TransactionUnfreeze && m.Type!=TransactionFreezeRefund && m.Type!=TransactionOutflow && !(m.Type==TransactionConsume && m.ConsumeFrom==ScopeFrozen) {return Mutation{},ErrValidation}
	if !validRelatedID(m.RelatedOrderID) || !validRelatedID(m.RelatedLogID) || !validRelatedID(m.RelatedTransactionID) || m.Amount > MaxAmount || m.Amount < -MaxAmount || m.Amount == 0 {
		return Mutation{}, ErrValidation
	}
	// 入金与消费的归因由钱包计算，调用方不能注入正返利基数。
	if m.RebateBasisDelta > 0 || ((m.Type == TransactionRecharge || m.Type == TransactionConsume || m.Type == TransactionAdjust || m.Type == TransactionPromoConvert || m.Type == TransactionPromoCredit) && (m.RebateBasisDelta != 0 || m.RebateEligibleDelta != 0)) {
		return Mutation{}, ErrValidation
	}
	// 人工补救必须明确来源并携带审计身份；普通 adjust 不改变来源资格。
	if m.FundingSource == FundingSourceAdminRemediation && (m.Type != TransactionRecharge || m.Admin == nil) {
		return Mutation{}, ErrValidation
	}
	if m.Admin != nil {
		admin := *m.Admin
		admin.ActorUserID = strings.TrimSpace(admin.ActorUserID)
		admin.ActorRole = strings.TrimSpace(admin.ActorRole)
		admin.Reason = strings.TrimSpace(admin.Reason)
		if admin.ActorUserID == "" || len(admin.ActorUserID) > 32 || admin.ActorRole != "admin" || len([]rune(admin.Reason)) < 2 || len([]rune(admin.Reason)) > 500 {
			return Mutation{}, ErrValidation
		}
		m.Admin = &admin
	}
	if m.Type == TransactionAdjust {
		if m.ConsumeFrom != "" || m.AllowOverdraft {
			return Mutation{}, ErrValidation
		}
		return m, nil
	}
	if m.Amount < 0 {
		return Mutation{}, ErrValidation
	}
	switch m.Type {
	case TransactionConsume:
		if m.ConsumeFrom == "" {
			m.ConsumeFrom = ScopeAvailable
		}
		if m.ConsumeFrom != ScopeAvailable && m.ConsumeFrom != ScopeFrozen {
			return Mutation{}, ErrValidation
		}
		if m.AllowOverdraft && m.ConsumeFrom != ScopeAvailable {
			return Mutation{}, ErrValidation
		}
	case TransactionRecharge, TransactionRefund:
		if m.ConsumeFrom != "" || m.AllowOverdraft {
			return Mutation{}, ErrValidation
		}
		if m.Type == TransactionRefund && (m.RebateEligibleDelta != 0 || m.RebateBasisDelta != 0 || m.RebateBusinessDate != nil) {
			return Mutation{}, ErrValidation
		}
	case TransactionPromoCredit:
		if m.ConsumeFrom != "" || m.AllowOverdraft || m.FundingSource == "" {
			return Mutation{}, ErrValidation
		}
	case TransactionPromoConvert:
		if m.ConsumeFrom != "" || m.AllowOverdraft || m.FundingSource != FundingSourcePromoConversion {
			return Mutation{}, ErrValidation
		}
	case TransactionRebateReverse:
		if m.ConsumeFrom != "" || m.AllowOverdraft || m.RebateBasisDelta > 0 {
			return Mutation{}, ErrValidation
		}
	case TransactionFreeze, TransactionUnfreeze, TransactionFreezeRefund, TransactionOutflow:
		if m.ConsumeFrom != "" || m.AllowOverdraft {
			return Mutation{}, ErrValidation
		}
	default:
		return Mutation{}, ErrValidation
	}
	if m.FundingSource != "" && !validFundingSource(m.FundingSource) {
		return Mutation{}, ErrValidation
	}
	if m.RebateEligibleDelta > MaxAmount || m.RebateEligibleDelta < -MaxAmount || m.RebateBasisDelta > MaxAmount || m.RebateBasisDelta < -MaxAmount {
		return Mutation{}, ErrValidation
	}
	if m.RebateBasisDelta != 0 && m.RebateBusinessDate == nil {
		return Mutation{}, ErrValidation
	}
	if !m.Sources.Valid() || (m.Sources.Total() != 0 && m.Sources.Total() != m.Amount) { return Mutation{}, ErrValidation }
	return m, nil
}

func ApplyTransition(current Wallet, mutation Mutation) (Wallet, Transaction, error) {
	return applySourceTransition(current, mutation)
}

func cloneOptionalString(value *string) *string {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func cloneOptionalTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func cloneTransaction(value Transaction) Transaction {
	value.RelatedOrderID = cloneOptionalString(value.RelatedOrderID)
	value.RelatedLogID = cloneOptionalString(value.RelatedLogID)
	value.RelatedTransactionID = cloneOptionalString(value.RelatedTransactionID)
	value.RebateBusinessDate = cloneOptionalTime(value.RebateBusinessDate)
	return value
}


func SameMutation(transaction Transaction, mutation Mutation) bool {
	m, err := NormalizeMutation(mutation)
	if err != nil || transaction.RequestedSources != m.Sources || transaction.UserID != m.UserID || transaction.TransactionNo != m.TransactionNo || transaction.Type != m.Type || transaction.Amount != expectedTransactionAmount(m) || transaction.FundingSource != m.FundingSource || !sameOptionalID(transaction.RelatedOrderID, m.RelatedOrderID) || !sameOptionalID(transaction.RelatedLogID, m.RelatedLogID) || !sameOptionalID(transaction.RelatedTransactionID, m.RelatedTransactionID) {
		return false
	}
	// 比较业务输入，不把首次计算得到的 delta 当成重放命令的输入。
	// DATE 按日期值比较；MySQL 读取的时区可能与调用方不同。
	if !sameBusinessDate(transaction.RebateBusinessDate, m.RebateBusinessDate) {
		return false
	}
	switch m.Type {
	case TransactionConsume, TransactionFreeze, TransactionUnfreeze, TransactionFreezeRefund, TransactionOutflow:
		// 合格消耗快照只在首次事务内计算；重试直接返回原交易。
	case TransactionRecharge:
		expectedEligible := Amount(0)
		if isEligibleFundingSource(m.FundingSource) {
			expectedEligible = m.Amount
		}
		if transaction.RebateEligibleDelta != expectedEligible || transaction.RebateBasisDelta != 0 {
			return false
		}
	default:
		if transaction.RebateEligibleDelta != m.RebateEligibleDelta || transaction.RebateBasisDelta != m.RebateBasisDelta {
			return false
		}
	}
	expectedAmount := expectedTransactionAmount(m)
	expectedScope := ScopeAvailable
	switch m.Type {
	case TransactionConsume:
		expectedAmount = -m.Amount
		expectedScope = m.ConsumeFrom
	case TransactionFreeze:
		expectedAmount = -m.Amount
		expectedScope = ScopeTransfer
	case TransactionUnfreeze, TransactionFreezeRefund:
		expectedScope = ScopeTransfer
	case TransactionAdjust, TransactionRecharge, TransactionRefund:
		expectedScope = ScopeAvailable
	case TransactionPromoCredit, TransactionPromoConvert, TransactionRebateReverse:
		expectedScope = ScopeTransfer
	case TransactionOutflow:
		expectedScope = ScopeFrozen
	}
	return transaction.Amount == expectedAmount && transaction.BalanceScope == expectedScope
}

func sameBusinessDate(left, right *time.Time) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.Format("2006-01-02") == right.Format("2006-01-02")
}

func expectedTransactionAmount(m Mutation) Amount {
	switch m.Type {
	case TransactionConsume, TransactionRebateReverse, TransactionFreeze, TransactionOutflow:
		return -m.Amount
	default:
		return m.Amount
	}
}

func validFundingSource(source FundingSource) bool {
	switch source {
	case FundingSourcePayment, FundingSourceRedemptionCode, FundingSourceAdminRemediation, FundingSourcePromoConversion, FundingSourceAdminAdjustment, FundingSourceRefund, FundingSourceOther:
		return true
	default:
		return false
	}
}
func isEligibleFundingSource(source FundingSource) bool {
	return source == FundingSourcePayment
}

func addAmount(left, right Amount) (Amount, error) {
	result := left + right
	if result > MaxAmount || result < -MaxAmount {
		return 0, ErrAmountOverflow
	}
	return result, nil
}

func allowedSmallOverdraft(balance, debit Amount) bool {
	if balance <= 0 || debit <= balance {
		return false
	}
	shortfall := debit - balance
	return shortfall < 10000 && shortfall*20 < balance
}

func safeTransactionNo(value string) bool {
	for _, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || char == ':' || char == '_' || char == '-' || char == '.' {
			continue
		}
		return false
	}
	return true
}
func validRelatedID(value *string) bool {
	return value == nil || (*value != "" && len(*value) <= 32 && strings.TrimSpace(*value) == *value)
}
func sameOptionalID(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}
