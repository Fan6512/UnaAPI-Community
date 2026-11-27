package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

type fakeRepository struct {
	wallet Wallet
	items  []Transaction
	userID string
	limit  int
	cursor *Cursor
}

func (f *fakeRepository) GetByUser(_ context.Context, userID string) (Wallet, error) {
	f.userID = userID
	return f.wallet, nil
}
func (f *fakeRepository) ListTransactions(_ context.Context, userID string, limit int, cursor *Cursor) ([]Transaction, error) {
	f.userID = userID
	f.limit = limit
	f.cursor = cursor
	return f.items, nil
}
func (f *fakeRepository) ApplyMutation(_ context.Context, mutation Mutation) (ApplyResult, error) {
	return ApplyResult{Wallet: f.wallet, Transaction: Transaction{TransactionNo: mutation.TransactionNo}}, nil
}
func TestAmountUsesFourDecimalYuanWithoutFloat(t *testing.T) {
	tests := map[string]string{"0": "0.0000", "12.3": "12.3000", "-0.0042": "-0.0042"}
	for raw, want := range tests {
		value, err := ParseAmount(raw)
		if err != nil || value.String() != want {
			t.Fatalf("%s => %s %v", raw, value.String(), err)
		}
		encoded, _ := json.Marshal(value)
		if string(encoded) != "\""+want+"\"" {
			t.Fatalf("amount JSON must be a string: %s", encoded)
		}
	}
	if _, err := ParseAmount("1.00001"); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected precision rejection, got %v", err)
	}
}
func TestTransactionPaginationUsesStableCursorAndUserOwnership(t *testing.T) {
	at := time.Date(2026, 7, 12, 1, 2, 3, 0, time.UTC)
	repo := &fakeRepository{items: []Transaction{{ID: "c", CreatedAt: at}, {ID: "b", CreatedAt: at}, {ID: "a", CreatedAt: at}}}
	service, _ := NewService(repo)
	page, err := service.ListTransactions(context.Background(), "user-a", "", 2)
	if err != nil || len(page.Transactions) != 2 || page.NextCursor == "" {
		t.Fatalf("unexpected page: %+v %v", page, err)
	}
	if repo.userID != "user-a" || repo.limit != 3 {
		t.Fatalf("repository scope mismatch: %s %d", repo.userID, repo.limit)
	}
	repo.items = nil
	_, err = service.ListTransactions(context.Background(), "user-a", page.NextCursor, 2)
	if err != nil || repo.cursor == nil || repo.cursor.ID != "b" {
		t.Fatalf("cursor was not restored: %+v %v", repo.cursor, err)
	}
}
func TestTransactionPaginationRejectsInvalidInput(t *testing.T) {
	service, _ := NewService(&fakeRepository{})
	if _, err := service.ListTransactions(context.Background(), "user-a", "bad", 20); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("expected invalid cursor, got %v", err)
	}
	if _, err := service.ListTransactions(context.Background(), "user-a", "", 101); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected limit validation, got %v", err)
	}
}

func TestEligibleReplayUsesSavedResultAndRejectsChangedBusinessDate(t *testing.T) {
	s, _ := NewService(NewMemoryRepository())
	ctx := context.Background()
	credit := WriteCommand{UserID: "u", TransactionNo: "payment:replay", Amount: 700000, FundingSource: FundingSourcePayment, RelatedOrderID: stringPtr("payment-order")}
	first, err := s.CreditEligible(ctx, credit)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := s.CreditEligible(ctx, credit)
	if err != nil || !replay.Idempotent || replay.Transaction.ID != first.Transaction.ID {
		t.Fatalf("credit replay=%+v err=%v", replay, err)
	}
	date := time.Date(2026, 9, 9, 0, 0, 0, 0, time.UTC)
	command := WriteCommand{UserID: "u", TransactionNo: "bill:replay", Amount: 500000, RebateBusinessDate: &date}
	consumed, err := s.Consume(ctx, command)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreditIneligible(ctx, WriteCommand{UserID: "u", TransactionNo: "later", Amount: 100000, FundingSource: FundingSourceRedemptionCode}); err != nil {
		t.Fatal(err)
	}
	replay, err = s.Consume(ctx, command)
	if err != nil || !replay.Idempotent || replay.Transaction.ID != consumed.Transaction.ID || replay.Transaction.RebateBasisDelta != 500000 {
		t.Fatalf("consume replay=%+v err=%v", replay, err)
	}
	next := date.AddDate(0, 0, 1)
	command.RebateBusinessDate = &next
	if _, err := s.Consume(ctx, command); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed business date err=%v", err)
	}
	command.RebateBusinessDate = &date
	command.Amount++
	if _, err := s.Consume(ctx, command); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed amount err=%v", err)
	}
	credit.RelatedOrderID = stringPtr("different-payment-order")
	if _, err := s.CreditEligible(ctx, credit); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed source err=%v", err)
	}
}

func TestNonEligibleMutationsNeverCreatePositiveRebateBasis(t *testing.T) {
	ctx := context.Background()
	s, _ := NewService(NewMemoryRepository())
	if _, err := s.CreditIneligible(ctx, WriteCommand{UserID: "u", TransactionNo: "seed", Amount: 10000, FundingSource: FundingSourceOther}); err != nil {
		t.Fatal(err)
	}
	adjusted, err := s.Apply(ctx, WriteCommand{UserID: "u", TransactionNo: "adjust", Type: TransactionAdjust, Amount: 1000, Admin: &AdminMutationContext{ActorUserID: "admin", ActorRole: "admin", Reason: "普通调账"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreditPromo(ctx, WriteCommand{UserID: "u", TransactionNo: "promo", Amount: 2000}); err != nil {
		t.Fatal(err)
	}
	_, err = s.ConvertPromo(ctx, WriteCommand{UserID: "u", TransactionNo: "convert", Amount: 2000})
	if !errors.Is(err, ErrInvalidFundingSource) {
		t.Fatalf("promo conversion err=%v", err)
	}
	date := time.Date(2026, 9, 9, 0, 0, 0, 0, time.UTC)
	consumed, err := s.Consume(ctx, WriteCommand{UserID: "u", TransactionNo: "bill:ineligible", Amount: 1000, RebateBusinessDate: &date})
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range []ApplyResult{adjusted, consumed} {
		if result.Transaction.RebateBasisDelta > 0 || result.Transaction.RebateEligibleDelta != 0 || result.Wallet.RebateEligibleBalance != 0 {
			t.Fatalf("ineligible mutation=%+v", result)
		}
	}
}
