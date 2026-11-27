package billing

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

func newSettlementFixture(t *testing.T) (*Settlement, *Memory, *wallet.Service) {
	t.Helper()
	logs := NewMemory()
	walletService, err := wallet.NewService(wallet.NewMemoryRepository())
	if err != nil {
		t.Fatal(err)
	}
	settlement, err := NewSettlement(logs, walletService)
	if err != nil {
		t.Fatal(err)
	}
	return settlement, logs, walletService
}

func fund(t *testing.T, service *wallet.Service, userID, transactionNo string, amount wallet.Amount) {
	t.Helper()
	if _, err := service.CreditIneligible(context.Background(), wallet.WriteCommand{
		UserID: userID, TransactionNo: transactionNo, Amount: amount, FundingSource: wallet.FundingSourceOther,
	}); err != nil {
		t.Fatal(err)
	}
}

func balance(t *testing.T, service *wallet.Service, userID string) wallet.Amount {
	t.Helper()
	value, err := service.Get(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return value.Balance
}

func TestCostToWalletAmountRoundsHalfUpToTenThousandths(t *testing.T) {
	cases := []struct {
		cost Price
		want wallet.Amount
	}{
		{0, 0},
		{40, 0},          // 0.000040 yuan rounds down to zero
		{50, 1},          // exactly half rounds up
		{120, 1},         // 0.000120 -> 0.0001
		{100_000, 1_000}, // 0.100000 -> 0.1000
	}
	for _, tc := range cases {
		got, err := CostToWalletAmount(tc.cost)
		if err != nil || got != tc.want {
			t.Errorf("cost %d: got %d want %d err %v", tc.cost, got, tc.want, err)
		}
	}
	if _, err := CostToWalletAmount(-1); !errors.Is(err, ErrValidation) {
		t.Fatalf("negative cost must fail: %v", err)
	}
}

func TestSettleChargesWalletOnceAndMarksBilled(t *testing.T) {
	settlement, logs, walletService := newSettlementFixture(t)
	ctx := context.Background()
	fund(t, walletService, "user-a", "seed-1", 10_000) // 1.0000 yuan

	log := validLog("newapi-settle-1")
	log.Cost = 100_000 // 0.10 yuan
	stored, _, err := logs.InsertIdempotent(ctx, log)
	if err != nil {
		t.Fatal(err)
	}
	result, err := settlement.Settle(ctx, stored)
	if err != nil {
		t.Fatal(err)
	}
	if result.Charged != 1_000 || result.WalletIdempotent || result.AlreadyBilled {
		t.Fatalf("unexpected result: %+v", result)
	}
	if got := balance(t, walletService, "user-a"); got != 9_000 {
		t.Fatalf("wallet must be charged once: balance %s", got)
	}

	// A retry with a stale unbilled view must converge without a second
	// charge: the wallet replays the same transaction_no and the billed CAS
	// reports convergence.
	retried, err := settlement.Settle(ctx, stored)
	if err != nil {
		t.Fatal(err)
	}
	if !retried.WalletIdempotent || !retried.AlreadyBilled {
		t.Fatalf("retry must be an idempotent replay: %+v", retried)
	}
	if got := balance(t, walletService, "user-a"); got != 9_000 {
		t.Fatalf("retry double-charged the wallet: balance %s", got)
	}
}

func TestSettleZeroCostBillsWithoutWalletCharge(t *testing.T) {
	settlement, logs, walletService := newSettlementFixture(t)
	ctx := context.Background()
	log := validLog("newapi-settle-zero")
	log.Cost = 40 // rounds to zero wallet units
	stored, _, err := logs.InsertIdempotent(ctx, log)
	if err != nil {
		t.Fatal(err)
	}
	result, err := settlement.Settle(ctx, stored)
	if err != nil {
		t.Fatal(err)
	}
	if result.Charged != 0 {
		t.Fatalf("expected zero charge: %+v", result)
	}
	if got := balance(t, walletService, "user-a"); got != 0 {
		t.Fatalf("zero-cost settle must not touch the wallet: %s", got)
	}
	unbilled, err := logs.ListUnbilled(ctx, 10)
	if err != nil || len(unbilled) != 0 {
		t.Fatalf("zero-cost log must still be billed: %d %v", len(unbilled), err)
	}
}

func TestSettleUnbilledDrainsOldestFirstAndSkipsStuckAccounts(t *testing.T) {
	settlement, logs, walletService := newSettlementFixture(t)
	ctx := context.Background()
	fund(t, walletService, "user-a", "seed-1", 10_000) // 1.0000 yuan
	// user-b has no balance: their log must be skipped, not block the queue.

	poor := validLog("newapi-queue-poor")
	poor.UserID = "user-b"
	poor.Cost = 50_000_000
	rich1 := validLog("newapi-queue-1")
	rich1.Cost = 100_000
	rich2 := validLog("newapi-queue-2")
	rich2.Cost = 200_000
	for _, log := range []RequestLog{poor, rich1, rich2} {
		if _, _, err := logs.InsertIdempotent(ctx, log); err != nil {
			t.Fatal(err)
		}
	}
	settled, skipped, err := settlement.SettleUnbilled(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if settled != 1 || skipped != 1 {
		t.Fatalf("expected one head per user, got %d/%d", settled, skipped)
	}
	// 下一轮才可处理同用户后续事实。
	settled, _, err = settlement.SettleUnbilled(ctx, 10)
	if err != nil || settled != 1 {
		t.Fatalf("next head: settled=%d err=%v", settled, err)
	}
	if got := balance(t, walletService, "user-a"); got != 7_000 {
		t.Fatalf("expected 0.7000 remaining, got %s", got)
	}
	unbilled, err := logs.ListUnbilled(ctx, 10)
	if err != nil || len(unbilled) != 1 || unbilled[0].UserID != "user-b" {
		t.Fatalf("only the stuck log may remain unbilled: %+v %v", unbilled, err)
	}
}

func TestSettleRejectsUnstoredOrForeignLogs(t *testing.T) {
	settlement, _, _ := newSettlementFixture(t)
	unstored := validLog("newapi-unstored")
	if _, err := settlement.Settle(context.Background(), unstored); !errors.Is(err, ErrValidation) {
		t.Fatalf("settle without stored id must fail: %v", err)
	}
	billed := validLog("newapi-billed")
	billed.ID = "stored-id"
	billed.IsBilled = true
	result, err := settlement.Settle(context.Background(), billed)
	if err != nil || !result.AlreadyBilled {
		t.Fatalf("billed log must short-circuit: %+v %v", result, err)
	}
}

// 失败发生在钱包提交之后，用持久化交易重放覆盖崩溃窗口。
type failMarkBilled struct {
	RequestLogRepository
	fail bool
}

func (r *failMarkBilled) MarkBilled(ctx context.Context, id string, at time.Time) error {
	if r.fail {
		r.fail = false
		return errors.New("mark billed unavailable")
	}
	return r.RequestLogRepository.MarkBilled(ctx, id, at)
}

func TestSettlePreservesEligibleBasisAfterMarkFailureAndBalanceChange(t *testing.T) {
	s, logs, w := newSettlementFixture(t)
	ctx := context.Background()
	eligibleOrder := "eligible-order"
	if _, err := w.CreditEligible(ctx, wallet.WriteCommand{UserID: "user-a", TransactionNo: "eligible", Amount: 700000, FundingSource: wallet.FundingSourcePayment, RelatedOrderID: &eligibleOrder}); err != nil {
		t.Fatal(err)
	}
	fund(t, w, "user-a", "other", 300000)
	log := validLog("basis-replay")
	log.Cost = 80000000
	log.CreatedAt = time.Date(2026, 9, 9, 16, 0, 0, 0, time.UTC)
	stored, _, err := logs.InsertIdempotent(ctx, log)
	if err != nil {
		t.Fatal(err)
	}
	s.logs = &failMarkBilled{RequestLogRepository: logs, fail: true}
	if _, err := s.Settle(ctx, stored); err == nil {
		t.Fatal("expected MarkBilled failure")
	}
	state, err := w.Get(ctx, "user-a")
	if err != nil || state.Balance != 200000 || state.RebateEligibleBalance != 200000 {
		t.Fatalf("state=%+v err=%v", state, err)
	}
	laterOrder := "later-order"
	if _, err := w.CreditEligible(ctx, wallet.WriteCommand{UserID: "user-a", TransactionNo: "later", Amount: 100000, FundingSource: wallet.FundingSourcePayment, RelatedOrderID: &laterOrder}); err != nil {
		t.Fatal(err)
	}
	result, err := s.Settle(ctx, stored)
	if err != nil || !result.WalletIdempotent || result.RebateBasisDelta != 500000 || result.Transaction.RebateEligibleDelta != -500000 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if result.Transaction.RebateBusinessDate == nil || result.Transaction.RebateBusinessDate.Format("2006-01-02") != "2026-09-10" {
		t.Fatalf("date=%v", result.Transaction.RebateBusinessDate)
	}
	if result.Transaction.TransactionNo != "bill:basis-replay" || result.Transaction.BalanceAfter != 200000 {
		t.Fatalf("transaction=%+v", result.Transaction)
	}
	state, _ = w.Get(ctx, "user-a")
	if state.Balance != 300000 || state.RebateEligibleBalance != 300000 {
		t.Fatalf("replay changed wallet: %+v", state)
	}
}

func TestSettleBusinessDateAndIneligibleFunds(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   time.Time
		day  string
	}{
		{"before", time.Date(2026, 12, 31, 15, 59, 59, 0, time.UTC), "2026-12-31"},
		{"after", time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC), "2027-01-01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, eligible := range []bool{false, true} {
				s, logs, w := newSettlementFixture(t)
				ctx := context.Background()
				if eligible {
					orderID := "seed-order"
					if _, err := w.CreditEligible(ctx, wallet.WriteCommand{UserID: "user-a", TransactionNo: "seed", Amount: 10000, FundingSource: wallet.FundingSourcePayment, RelatedOrderID: &orderID}); err != nil {
						t.Fatal(err)
					}
				} else {
					fund(t, w, "user-a", "seed", 10000)
				}
				log := validLog("date-" + tc.name)
				log.Cost = 100000
				log.CreatedAt = tc.at
				stored, _, err := logs.InsertIdempotent(ctx, log)
				if err != nil {
					t.Fatal(err)
				}
				s.now = func() time.Time { return time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC) }
				result, err := s.Settle(ctx, stored)
				if err != nil {
					t.Fatal(err)
				}
				want := wallet.Amount(0)
				if eligible {
					want = 1000
				}
				if result.RebateBasisDelta != want || result.Charged != 1000 || result.Transaction.RebateBusinessDate == nil || result.Transaction.RebateBusinessDate.Format("2006-01-02") != tc.day {
					t.Fatalf("result=%+v", result)
				}
			}
		})
	}
}

func TestConcurrentSettlementNeverOverdrawsOrDuplicates(t *testing.T) {
	s, logs, w := newSettlementFixture(t)
	ctx := context.Background()
	orderID := "seed-order"
	if _, err := w.CreditEligible(ctx, wallet.WriteCommand{UserID: "user-a", TransactionNo: "seed", Amount: 10000, FundingSource: wallet.FundingSourcePayment, RelatedOrderID: &orderID}); err != nil {
		t.Fatal(err)
	}
	var stored []RequestLog
	for i := 0; i < 2; i++ {
		log := validLog(fmt.Sprintf("concurrent-%d", i))
		log.Cost = 800000
		v, _, err := logs.InsertIdempotent(ctx, log)
		if err != nil {
			t.Fatal(err)
		}
		stored = append(stored, v)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(log RequestLog) {
			defer wg.Done()
			_, err := s.Settle(ctx, log)
			if err != nil && !errors.Is(err, ErrSettlementInsufficientBalance) {
				t.Errorf("settle: %v", err)
			}
		}(stored[i%2])
	}
	wg.Wait()
	state, err := w.Get(ctx, "user-a")
	if err != nil || state.Balance != 2000 || state.RebateEligibleBalance != 2000 {
		t.Fatalf("state=%+v err=%v", state, err)
	}
	page, err := w.ListTransactions(ctx, "user-a", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, tx := range page.Transactions {
		if tx.Type == wallet.TransactionConsume {
			count++
			if tx.RebateBasisDelta != 8000 {
				t.Fatalf("tx=%+v", tx)
			}
		}
	}
	if count != 1 {
		t.Fatalf("consume count=%d", count)
	}
}

func TestSettleConsumesActivityBeforeRebate(t *testing.T) {
	s, logs, w := newSettlementFixture(t)
	ctx := context.Background()
	fund(t, w, "user-a", "seed", 10000)
	if _, err := w.CreditPromo(ctx, wallet.WriteCommand{UserID: "user-a", TransactionNo: "promo", Amount: 100000}); err != nil {
		t.Fatal(err)
	}
	log := validLog("no-overdraft")
	log.Cost = 1000100
	stored, _, err := logs.InsertIdempotent(ctx, log)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.Settle(ctx, stored)
	if err != nil || result.RebateBasisDelta != 0 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	state, _ := w.Get(ctx, "user-a")
	if state.Balance != 0 || state.PromoBalance != 99999 || state.RebateEligibleBalance != 0 {
		t.Fatalf("state=%+v", state)
	}
	pending, err := logs.ListUnbilled(ctx, 10)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending=%v err=%v", pending, err)
	}
}
