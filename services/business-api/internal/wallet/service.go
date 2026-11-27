package wallet

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type Service struct {
	repo  Repository
	now   func() time.Time
	newID func() (string, error)
}

func NewService(repo Repository) (*Service, error) {
	if repo == nil {
		return nil, fmt.Errorf("wallet repository is required")
	}
	return &Service{repo: repo, now: time.Now, newID: randomID}, nil
}
func (s *Service) Get(ctx context.Context, userID string) (Wallet, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return Wallet{}, ErrValidation
	}
	return s.repo.GetByUser(ctx, userID)
}

func (s *Service) Apply(ctx context.Context, command WriteCommand) (ApplyResult, error) {
	transactionID, err := s.newID()
	if err != nil {
		return ApplyResult{}, fmt.Errorf("generate transaction id: %w", err)
	}
	outboxEventID, err := s.newID()
	if err != nil {
		return ApplyResult{}, fmt.Errorf("generate wallet outbox id: %w", err)
	}
	mutation, err := NormalizeMutation(Mutation{
		WriteCommand: command, TransactionID: transactionID, OutboxEventID: outboxEventID, CreatedAt: s.now().UTC(),
	})
	if err != nil {
		return ApplyResult{}, err
	}
	return s.repo.ApplyMutation(ctx, mutation)
}

// CreditEligible 记录白名单来源入金，同时增加普通余额和合格来源余额。
func (s *Service) CreditEligible(ctx context.Context, command WriteCommand) (ApplyResult, error) {
	if !isEligibleFundingSource(command.FundingSource) {
		return ApplyResult{}, ErrInvalidFundingSource
	}
	command.Type = TransactionRecharge
	return s.Apply(ctx, command)
}

// CreditIneligible 记录不产生返利基数的普通余额入账。
func (s *Service) CreditIneligible(ctx context.Context, command WriteCommand) (ApplyResult, error) {
	if command.FundingSource == "" || isEligibleFundingSource(command.FundingSource) {
		return ApplyResult{}, ErrInvalidFundingSource
	}
	command.Type = TransactionRecharge
	return s.Apply(ctx, command)
}

// Consume 以合格来源优先扣减普通余额，并固化本次返利基数。
func (s *Service) Consume(ctx context.Context, command WriteCommand) (ApplyResult, error) {
	command.Type = TransactionConsume
	command.ConsumeFrom = ScopeAvailable
	command.AllowOverdraft = false
	return s.Apply(ctx, command)
}

// CreditPromo 由 Referral 日结发放推广余额。
func (s *Service) CreditPromo(ctx context.Context, command WriteCommand) (ApplyResult, error) {
	command.Type = TransactionPromoCredit
	if command.FundingSource == "" {
		command.FundingSource = FundingSourceOther
	}
	return s.Apply(ctx, command)
}

// ConvertPromo is a retired compatibility guard. Conversion stays disabled and
// every call is rejected so directly spendable rebate provenance is preserved.
func (s *Service) ConvertPromo(ctx context.Context, command WriteCommand) (ApplyResult, error) {
	command.Type = TransactionPromoConvert
	command.FundingSource = FundingSourcePromoConversion
	return s.Apply(ctx, command)
}

// RefundFromOriginal is retired. External refunds must reserve order funds via
// payment.OutflowService; this old entry point must never mint new activity.
func (s *Service) RefundFromOriginal(ctx context.Context, command WriteCommand) (ApplyResult, error) {
	return ApplyResult{}, ErrInvalidFundingSource
}

type Page struct {
	Transactions []Transaction `json:"transactions"`
	NextCursor   string        `json:"next_cursor,omitempty"`
}

func (s *Service) ListTransactions(ctx context.Context, userID, cursor string, limit int) (Page, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return Page{}, ErrValidation
	}
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		return Page{}, ErrValidation
	}
	decoded, err := decodeCursor(cursor)
	if err != nil {
		return Page{}, err
	}
	items, err := s.repo.ListTransactions(ctx, userID, limit+1, decoded)
	if err != nil {
		return Page{}, err
	}
	page := Page{Transactions: items}
	if len(items) > limit {
		page.Transactions = items[:limit]
		last := page.Transactions[len(page.Transactions)-1]
		page.NextCursor = encodeCursor(Cursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	return page, nil
}

type cursorPayload struct {
	CreatedAt string `json:"created_at"`
	ID        string `json:"id"`
}

func encodeCursor(c Cursor) string {
	raw, _ := json.Marshal(cursorPayload{CreatedAt: c.CreatedAt.UTC().Format(time.RFC3339Nano), ID: c.ID})
	return base64.RawURLEncoding.EncodeToString(raw)
}
func decodeCursor(value string) (*Cursor, error) {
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
	var p cursorPayload
	if json.Unmarshal(raw, &p) != nil || strings.TrimSpace(p.ID) == "" || len(p.ID) > 64 {
		return nil, ErrInvalidCursor
	}
	at, err := time.Parse(time.RFC3339Nano, p.CreatedAt)
	if err != nil {
		return nil, ErrInvalidCursor
	}
	return &Cursor{CreatedAt: at.UTC(), ID: p.ID}, nil
}

func randomID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}
