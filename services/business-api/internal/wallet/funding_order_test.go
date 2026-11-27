package wallet

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestConsumeUsesActivityRechargeThenRebateAndOnlyRechargeBuildsBasis(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()
	service, err := NewService(repo)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := service.CreditEligible(ctx, WriteCommand{
		UserID: "funding-order-user", TransactionNo: "recharge:order", Amount: 100000,
		FundingSource: FundingSourcePayment, RelatedOrderID: stringPtr("payment-order"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreditIneligible(ctx, WriteCommand{
		UserID: "funding-order-user", TransactionNo: "promo:activity", Amount: 50000,
		FundingSource: FundingSourceOther,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreditPromo(ctx, WriteCommand{
		UserID: "funding-order-user", TransactionNo: "rebate:credit", Amount: 30000,
	}); err != nil {
		t.Fatal(err)
	}

	businessDate := time.Date(2026, 9, 11, 0, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
	consume := func(no string, amount Amount) ApplyResult {
		t.Helper()
		result, consumeErr := service.Consume(ctx, WriteCommand{
			UserID: "funding-order-user", TransactionNo: no, Amount: amount,
			RebateBusinessDate: &businessDate,
		})
		if consumeErr != nil {
			t.Fatal(consumeErr)
		}
		return result
	}

	// Activity is exhausted before recharge or rebate is touched. Only the
	// recharge portion contributes to the daily rebate basis.
	first := consume("consume:recharge-and-activity", 120000)
	if first.Transaction.Sources != (SourceAmounts{Recharge: 70000, Activity: 50000}) {
		t.Fatalf("first sources=%+v", first.Transaction.Sources)
	}
	if first.Transaction.RebateBasisDelta != 70000 || first.Transaction.RebateEligibleDelta != -70000 {
		t.Fatalf("first attribution=%+v", first.Transaction)
	}

	// The remaining recharge is consumed before rebate, and contributes the
	// remaining eligible basis.
	second := consume("consume:activity-and-rebate", 40000)
	if second.Transaction.Sources != (SourceAmounts{Recharge: 30000, Rebate: 10000}) {
		t.Fatalf("second sources=%+v", second.Transaction.Sources)
	}
	if second.Transaction.RebateBasisDelta != 30000 || second.Transaction.RebateEligibleDelta != -30000 {
		t.Fatalf("second attribution=%+v", second.Transaction)
	}

	// Rebate is the final pool. Spending it must never create a new rebate
	// basis, even though the transaction remains associated with a business day.
	third := consume("consume:rebate", 20000)
	if third.Transaction.Sources != (SourceAmounts{Rebate: 20000}) {
		t.Fatalf("third sources=%+v", third.Transaction.Sources)
	}
	if third.Transaction.RebateBasisDelta != 0 || third.Transaction.RebateEligibleDelta != 0 {
		t.Fatalf("third attribution=%+v", third.Transaction)
	}

	state, err := service.Get(ctx, "funding-order-user")
	if err != nil {
		t.Fatal(err)
	}
	if state.Balance != 0 || state.PromoBalance != 0 || state.RebateEligibleBalance != 0 {
		t.Fatalf("funding pools not exhausted: %+v", state)
	}
}

func TestDirectConsumeCannotOverrideActivityFirstOrderWithExplicitSources(t *testing.T) {
	ctx := context.Background()
	service, err := NewService(NewMemoryRepository())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreditEligible(ctx, WriteCommand{UserID: "explicit-order-user", TransactionNo: "recharge", Amount: 100000, FundingSource: FundingSourcePayment, RelatedOrderID: stringPtr("payment-order")}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreditIneligible(ctx, WriteCommand{UserID: "explicit-order-user", TransactionNo: "activity", Amount: 50000, FundingSource: FundingSourceOther}); err != nil {
		t.Fatal(err)
	}

	result, err := service.Consume(ctx, WriteCommand{
		UserID: "explicit-order-user", TransactionNo: "consume:forged-source", Amount: 10000,
		Sources: SourceAmounts{Recharge: 10000},
	})
	if err != nil {
		if !errors.Is(err, ErrValidation) {
			t.Fatalf("explicit-source rejection err=%v", err)
		}
		return
	}
	if result.Transaction.Sources != (SourceAmounts{Activity: 10000}) {
		t.Fatalf("explicit source bypassed activity-first order: %+v", result.Transaction.Sources)
	}
	state, err := service.Get(ctx, "explicit-order-user")
	if err != nil {
		t.Fatal(err)
	}
	if state.Balance != 140000 || state.RebateEligibleBalance != 100000 {
		t.Fatalf("wallet after explicit-source consume=%+v", state)
	}
}

func TestFrozenConsumeCannotReallocateAwayFromOriginalReservedSources(t *testing.T) {
	ctx := context.Background()
	service, err := NewService(NewMemoryRepository())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreditEligible(ctx, WriteCommand{UserID: "frozen-source-user", TransactionNo: "recharge", Amount: 100000, FundingSource: FundingSourcePayment, RelatedOrderID: stringPtr("payment-order")}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreditIneligible(ctx, WriteCommand{UserID: "frozen-source-user", TransactionNo: "activity", Amount: 50000, FundingSource: FundingSourceOther}); err != nil {
		t.Fatal(err)
	}
	freeze, err := service.Apply(ctx, WriteCommand{UserID: "frozen-source-user", TransactionNo: "freeze", Type: TransactionFreeze, Amount: 70000})
	if err != nil {
		t.Fatal(err)
	}
	if freeze.Transaction.Sources != (SourceAmounts{Recharge: 20000, Activity: 50000}) {
		t.Fatalf("freeze sources=%+v", freeze.Transaction.Sources)
	}

	date := time.Date(2026, 9, 11, 0, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
	result, err := service.Apply(ctx, WriteCommand{
		UserID: "frozen-source-user", TransactionNo: "consume:frozen-forged-source", Type: TransactionConsume,
		ConsumeFrom: ScopeFrozen, Amount: 30000, RebateBusinessDate: &date,
		// This attempts to reallocate a frozen activity+recharge reservation
		// to recharge-only. The original reservation must remain authoritative.
		Sources: SourceAmounts{Recharge: 30000},
	})
	if err != nil {
		if !errors.Is(err, ErrValidation) {
			t.Fatalf("frozen explicit-source rejection err=%v", err)
		}
		return
	}
	if result.Transaction.Sources != (SourceAmounts{Activity: 30000}) {
		t.Fatalf("frozen consume reallocated sources: %+v", result.Transaction.Sources)
	}
}
