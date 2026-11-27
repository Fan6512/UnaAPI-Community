package wallet

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func mustAmount(t *testing.T, raw string) Amount {
	t.Helper()
	value, err := ParseAmount(raw)
	if err != nil {
		t.Fatalf("parse amount %s: %v", raw, err)
	}
	return value
}

func mutationFor(kind TransactionType, amount Amount) Mutation {
	return Mutation{
		WriteCommand:  WriteCommand{UserID: "0123456789abcdef0123456789abcdef", TransactionNo: "ledger:test:1", Type: kind, Amount: amount, FundingSource: FundingSourcePayment, RelatedOrderID: stringPtr("payment-order")},
		TransactionID: "11111111111111111111111111111111",
		OutboxEventID: "22222222222222222222222222222222",
		CreatedAt:     time.Date(2026, 7, 12, 1, 2, 3, 0, time.UTC),
	}
}

func TestApplyTransitionCoversDualBalanceStateMachine(t *testing.T) {
	userID := "0123456789abcdef0123456789abcdef"
	current := Wallet{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", UserID: userID, Version: 1}
	steps := []struct {
		kind        TransactionType
		amount      string
		from        BalanceScope
		wantBalance string
		wantFrozen  string
		wantLedger  string
		wantScope   BalanceScope
	}{
		{TransactionRecharge, "10", "", "10.0000", "0.0000", "10.0000", ScopeAvailable},
		{TransactionFreeze, "4", "", "6.0000", "4.0000", "-4.0000", ScopeTransfer},
		{TransactionConsume, "3", ScopeFrozen, "6.0000", "1.0000", "-3.0000", ScopeFrozen},
		{TransactionFreezeRefund, "1", "", "7.0000", "0.0000", "1.0000", ScopeTransfer},
		{TransactionConsume, "2", ScopeAvailable, "5.0000", "0.0000", "-2.0000", ScopeAvailable},
		{TransactionAdjust, "1", "", "6.0000", "0.0000", "1.0000", ScopeAvailable},
	}
	for index, step := range steps {
		mutation := mutationFor(step.kind, mustAmount(t, step.amount))
		mutation.TransactionNo = fmt.Sprintf("ledger:test:%d", index)
		mutation.ConsumeFrom = step.from
		if step.kind == TransactionConsume {
			businessDate := time.Date(2026, 9, 9, 0, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
			mutation.RebateBusinessDate = &businessDate
		}
		if step.kind == TransactionFreezeRefund {
			mutation.Sources = SourceAmounts{Recharge: mustAmount(t, step.amount)}
		}
		next, transaction, err := ApplyTransition(current, mutation)
		if err != nil {
			t.Fatalf("step %d failed: %v", index, err)
		}
		if next.Balance.String() != step.wantBalance || next.FreezeBalance.String() != step.wantFrozen {
			t.Fatalf("step %d wallet = %s/%s", index, next.Balance, next.FreezeBalance)
		}
		if transaction.Amount.String() != step.wantLedger || transaction.BalanceScope != step.wantScope || transaction.BalanceAfter != next.Balance || transaction.FreezeBalanceAfter != next.FreezeBalance {
			t.Fatalf("step %d transaction = %+v", index, transaction)
		}
		if next.Version != current.Version+1 {
			t.Fatalf("step %d version did not advance", index)
		}
		current = next
	}
}

func TestApplyTransitionRejectsInvalidFundsAndEnforcesSmallOverdraftPolicy(t *testing.T) {
	current := Wallet{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", UserID: "0123456789abcdef0123456789abcdef", Balance: mustAmount(t, "10"), FreezeBalance: mustAmount(t, "2"), Version: 1}
	freeze := mutationFor(TransactionFreeze, mustAmount(t, "10.0001"))
	if _, _, err := ApplyTransition(current, freeze); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("expected freeze balance rejection, got %v", err)
	}
	frozenConsume := mutationFor(TransactionConsume, mustAmount(t, "2.0001"))
	frozenConsume.ConsumeFrom = ScopeFrozen
	if _, _, err := ApplyTransition(current, frozenConsume); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("expected frozen balance rejection, got %v", err)
	}
	allowed := mutationFor(TransactionConsume, mustAmount(t, "10.4999"))
	allowed.AllowOverdraft = true
	if _, _, err := ApplyTransition(current, allowed); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("expected overdraft rejection, got %v", err)
	}
	denied := mutationFor(TransactionConsume, mustAmount(t, "10.5000"))
	denied.AllowOverdraft = true
	if _, _, err := ApplyTransition(current, denied); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("expected five-percent boundary rejection, got %v", err)
	}
}

func TestSameMutationDetectsSemanticIdempotencyConflict(t *testing.T) {
	mutation := mutationFor(TransactionRecharge, mustAmount(t, "1"))
	_, transaction, err := ApplyTransition(Wallet{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", UserID: mutation.UserID, Version: 1}, mutation)
	if err != nil {
		t.Fatal(err)
	}
	if !SameMutation(transaction, mutation) {
		t.Fatal("same mutation must be recognized")
	}
	conflict := mutation
	conflict.Amount = mustAmount(t, "2")
	if SameMutation(transaction, conflict) {
		t.Fatal("same transaction number with a different amount must conflict")
	}
}

func TestMemoryRepositoryConcurrentIdempotencyAndNoLostUpdates(t *testing.T) {
	repo := NewMemoryRepository()
	service, _ := NewService(repo)
	command := WriteCommand{UserID: "0123456789abcdef0123456789abcdef", TransactionNo: "recharge:shared", Type: TransactionRecharge, Amount: mustAmount(t, "1")}
	var wg sync.WaitGroup
	errorsCh := make(chan error, 100)
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := service.Apply(context.Background(), command)
			errorsCh <- err
		}()
	}
	wg.Wait()
	close(errorsCh)
	for err := range errorsCh {
		if err != nil {
			t.Fatalf("idempotent write failed: %v", err)
		}
	}
	value, _ := service.Get(context.Background(), command.UserID)
	if value.Balance.String() != "1.0000" || value.Version != 2 {
		t.Fatalf("shared idempotency key applied more than once: %+v", value)
	}

	wg = sync.WaitGroup{}
	errorsCh = make(chan error, 100)
	for index := range 100 {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, err := service.Apply(context.Background(), WriteCommand{UserID: command.UserID, TransactionNo: fmt.Sprintf("recharge:%03d", index), Type: TransactionRecharge, Amount: mustAmount(t, "0.0100")})
			errorsCh <- err
		}(index)
	}
	wg.Wait()
	close(errorsCh)
	for err := range errorsCh {
		if err != nil {
			t.Fatalf("unique write failed: %v", err)
		}
	}
	value, _ = service.Get(context.Background(), command.UserID)
	if value.Balance.String() != "2.0000" || value.Version != 102 {
		t.Fatalf("concurrent writes lost updates: %+v", value)
	}
}

func TestMemoryRepositoryHundredConcurrentWorkersNoDeadlock(t *testing.T) {
	repo := NewMemoryRepository()
	service, err := NewService(repo)
	if err != nil {
		t.Fatal(err)
	}
	const workers = 100
	const writesPerWorker = 1000
	userID := "0123456789abcdef0123456789abcdef"
	errCh := make(chan error, workers)
	done := make(chan struct{})
	for worker := 0; worker < workers; worker++ {
		go func(worker int) {
			for write := 0; write < writesPerWorker; write++ {
				_, applyErr := service.Apply(context.Background(), WriteCommand{
					UserID: userID, TransactionNo: fmt.Sprintf("stress:%03d:%04d", worker, write),
					Type: TransactionRecharge, Amount: Amount(1),
				})
				if applyErr != nil {
					errCh <- applyErr
					return
				}
			}
			errCh <- nil
		}(worker)
	}
	go func() {
		for range workers {
			if err := <-errCh; err != nil {
				t.Errorf("concurrent wallet write failed: %v", err)
			}
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("100 x 1000 wallet writes did not complete within 30 seconds")
	}
	value, err := service.Get(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	wantWrites := workers * writesPerWorker
	if value.Balance != Amount(wantWrites) || value.Version != uint64(wantWrites+1) {
		t.Fatalf("wallet lost updates after stress run: %+v", value)
	}
}

func TestAdminAdjustmentCannotCreateNegativeBalance(t *testing.T) {
	at := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	_, _, err := ApplyTransition(Wallet{ID: "w", UserID: "u", Balance: Amount(10000), Version: 1}, Mutation{WriteCommand: WriteCommand{UserID: "u", TransactionNo: "admin-adjust:negative-boundary", Type: TransactionAdjust, Amount: Amount(-10001), Admin: &AdminMutationContext{ActorUserID: "a", ActorRole: "admin", Reason: "人工扣减", PreventNegative: true}}, TransactionID: "t", OutboxEventID: "o", CreatedAt: at})
	if err != ErrInsufficientBalance {
		t.Fatalf("err=%v", err)
	}
}

func TestEligibleConsumptionUsesIntegerSmallestUnitAndPreservesInvariant(t *testing.T) {
	current := Wallet{ID: "w", UserID: "u", Balance: Amount(1_000_000), RebateEligibleBalance: Amount(700_000), Version: 1}
	m := mutationFor(TransactionConsume, Amount(800_000))
	m.FundingSource = FundingSourceOther
	m.RebateBusinessDate = timePtr(time.Date(2026, 9, 9, 0, 0, 0, 0, time.FixedZone("CST", 8*60*60)))
	next, tx, err := ApplyTransition(current, m)
	if err != nil { t.Fatal(err) }
	if next.Balance != 200_000 || next.RebateEligibleBalance != 200_000 || tx.RebateBasisDelta != 500_000 || tx.RebateEligibleDelta != -500_000 {
		t.Fatalf("unexpected attribution: next=%+v tx=%+v", next, tx)
	}
}

func TestPromoConversionIsDisabledInThreeFundModel(t *testing.T) {
	current := Wallet{ID: "w", UserID: "u", Balance: Amount(100_000), PromoBalance: Amount(50_000), RebateEligibleBalance: Amount(100_000), Version: 1}
	m := mutationFor(TransactionPromoConvert, Amount(30_000))
	m.FundingSource = FundingSourcePromoConversion
	if _, _, err := ApplyTransition(current, m); !errors.Is(err, ErrInvalidFundingSource) {
		t.Fatalf("expected disabled conversion, got %v", err)
	}
}

func TestCreditEligibleRejectsUnknownSourceAndNegativeOrdinaryConsume(t *testing.T) {
	repo := NewMemoryRepository()
	service, err := NewService(repo)
	if err != nil { t.Fatal(err) }
	base := WriteCommand{UserID: "u", TransactionNo: "credit:1", Amount: Amount(100_000), FundingSource: FundingSourcePayment, RelatedOrderID: stringPtr("payment-order")}
	if _, err := service.CreditEligible(context.Background(), base); err != nil { t.Fatal(err) }
	if _, err := service.CreditEligible(context.Background(), WriteCommand{UserID: "u", TransactionNo: "credit:2", Amount: 1, FundingSource: FundingSourceOther}); !errors.Is(err, ErrInvalidFundingSource) { t.Fatalf("err=%v", err) }
	if _, err := service.Consume(context.Background(), WriteCommand{UserID: "u", TransactionNo: "consume:too-much", Amount: Amount(100_001)}); !errors.Is(err, ErrInsufficientBalance) { t.Fatalf("err=%v", err) }
}

func timePtr(value time.Time) *time.Time { return &value }
func stringPtr(value string) *string { return &value }
