package referral

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type atomicDailyRepoStub struct {
	bases     []DailyBasis
	calls     []string
	errByUser map[string]error
}

func (r *atomicDailyRepoStub) EligibleBasis(context.Context, time.Time, time.Time) ([]DailyBasis, error) {
	return r.bases, nil
}

func (r *atomicDailyRepoStub) SettleDailyAtomic(_ context.Context, _ BusinessDate, userID string, _ time.Time) error {
	r.calls = append(r.calls, userID)
	return r.errByUser[userID]
}

func TestBusinessDateUsesShanghaiAcrossMidnightYearAndLeapDay(t *testing.T) {
	cases := []struct {
		at   time.Time
		want BusinessDate
	}{
		{time.Date(2024, 2, 29, 15, 59, 59, 0, time.UTC), "2024-02-29"},
		{time.Date(2024, 2, 29, 16, 0, 0, 0, time.UTC), "2024-03-01"},
		{time.Date(2025, 12, 31, 15, 59, 59, 0, time.UTC), "2025-12-31"},
		{time.Date(2025, 12, 31, 16, 0, 0, 0, time.UTC), "2026-01-01"},
	}
	for _, test := range cases {
		if got := BusinessDateFromTime(test.at); got != test.want {
			t.Fatalf("at=%s got=%s want=%s", test.at, got, test.want)
		}
	}
	start, end, err := BusinessDateBounds("2024-02-29")
	if err != nil || start.UTC() != time.Date(2024, 2, 28, 16, 0, 0, 0, time.UTC) || end.UTC() != time.Date(2024, 2, 29, 16, 0, 0, 0, time.UTC) {
		t.Fatalf("leap bounds start=%s end=%s err=%v", start, end, err)
	}
}

func TestDailySettlementUsesOnlyAtomicRepositoryAndIsolatesUsers(t *testing.T) {
	repo := &atomicDailyRepoStub{
		bases:     []DailyBasis{{InvitedUserID: "b"}, {InvitedUserID: "a"}, {InvitedUserID: "b"}},
		errByUser: map[string]error{"a": errors.New("temporary")},
	}
	service, err := NewDailySettlementService(repo)
	if err != nil {
		t.Fatal(err)
	}
	err = service.SettleBusinessDate(context.Background(), "2026-09-10")
	if err == nil || !strings.Contains(err.Error(), "daily 2026-09-10/a") {
		t.Fatalf("unexpected aggregate error: %v", err)
	}
	if strings.Join(repo.calls, ",") != "a,b" {
		t.Fatalf("atomic calls=%v", repo.calls)
	}
}

func TestMemoryDailySettlementUsesRealWalletBasisForUserAndAgent(t *testing.T) {
	ctx := context.Background()
	date := BusinessDate("2026-09-10")
	start, _, err := BusinessDateBounds(date)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []Role{RoleUser, RoleAgent} {
		wallets := wallet.NewMemoryRepository()
		store := NewMemoryStore(wallets)
		invited := "invited-" + string(role)
		inviter := "inviter-" + string(role)
		store.links[invited] = Link{InvitedUserID: invited, InviterUserID: inviter, InviterRoleSnapshot: role, Status: LinkStatusActive}
		orderID := "order-" + string(role)
		_, err = wallets.ApplyMutation(ctx, wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: invited, TransactionNo: "recharge-" + string(role), Type: wallet.TransactionRecharge, Amount: 700000, FundingSource: wallet.FundingSourcePayment, RelatedOrderID: &orderID}, TransactionID: strings.Repeat("1", 31) + string(role[0]), OutboxEventID: strings.Repeat("2", 31) + string(role[0]), CreatedAt: start.Add(time.Hour)})
		if err != nil {
			t.Fatalf("role=%s recharge: %v", role, err)
		}
		businessDate := start
		_, err = wallets.ApplyMutation(ctx, wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: invited, TransactionNo: "consume-" + string(role), Type: wallet.TransactionConsume, Amount: 700000, RebateBusinessDate: &businessDate}, TransactionID: strings.Repeat("3", 31) + string(role[0]), OutboxEventID: strings.Repeat("4", 31) + string(role[0]), CreatedAt: start.Add(2 * time.Hour)})
		if err != nil {
			t.Fatalf("role=%s consume: %v", role, err)
		}
		service, _ := NewDailySettlementService(store)
		if err = service.SettleBusinessDate(ctx, date); err != nil {
			t.Fatalf("role=%s settle: %v", role, err)
		}
		settlement := store.dailySettlements[dailySettlementKey(date, invited)]
		if settlement.Basis != 700000 || settlement.Target != 70000 || settlement.Applied != 70000 || settlement.Status != DailySettled {
			t.Fatalf("role=%s settlement=%+v", role, settlement)
		}
		account, _ := wallets.GetByUser(ctx, inviter)
		if account.PromoBalance != 70000 {
			t.Fatalf("role=%s wallet=%+v", role, account)
		}
		transactions, listErr := wallets.ListTransactions(ctx, inviter, 10, nil)
		if listErr != nil || len(transactions) != 1 || !wallets.HasPendingOutboxForTransaction(transactions[0].ID) {
			t.Fatalf("role=%s transactions=%+v err=%v", role, transactions, listErr)
		}
		if commission := store.commission[inviter]; commission.AvailableAmount != 0 || commission.FrozenAmount != 0 {
			t.Fatalf("role=%s commission changed: %+v", role, commission)
		}
	}
}

func TestMemoryDailySettlementPreservesNegativeAndLowerTargetForManualReview(t *testing.T) {
	store := NewMemoryStore()
	date := BusinessDate("2026-09-10")
	key := dailySettlementKey(date, "invited")
	store.dailySettlements[key] = DailySettlement{ID: "daily", InvitedUserID: "invited", Date: date, InviterUserID: "inviter", InviterRole: RoleUser, RuleVersion: "rule", RateBPS: 1000, Target: 100, Applied: 100, Status: DailySettled}
	if err := store.SettleDailyAtomic(context.Background(), date, "invited", time.Now()); err == nil || !strings.Contains(err.Error(), DailyErrorTargetBelowApplied) {
		t.Fatalf("manual review error=%v", err)
	}
	got := store.dailySettlements[key]
	if got.Basis != 0 || got.Target != 0 || got.Applied != 100 || got.PendingDelta != 0 || got.Status != DailyManualReview {
		t.Fatalf("manual review facts=%+v", got)
	}
}

func TestMemoryDailyRiskReleaseRecomputesBeforeReleaseWithoutReentrantLock(t *testing.T) {
	ctx := context.Background()
	date := BusinessDate("2026-09-10")
	start, _, err := BusinessDateBounds(date)
	if err != nil {
		t.Fatal(err)
	}
	wallets := wallet.NewMemoryRepository()
	store := NewMemoryStore(wallets)
	key := dailySettlementKey(date, "invited")
	store.dailySettlements[key] = DailySettlement{ID: "daily", InvitedUserID: "invited", Date: date, InviterUserID: "inviter", InviterRole: RoleUser, RuleVersion: "rule", RateBPS: 1000, Target: 100, Applied: 100, Status: DailyManualReview}
	store.riskEvents = append(store.riskEvents, ReferralRiskEvent{ID: "risk", TargetType: "daily_settlement", TargetID: "daily", RuleVersion: "rule", Reason: DailyErrorNegativeBasis, Status: RiskEventReviewRequired, CreatedAt: start})

	resolved, err := store.ResolveRiskEvent(ctx, "risk", "release", "operator", "recheck", start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := store.dailySettlements[key]
	if resolved.Status != RiskEventReviewRequired || got.Basis != 0 || got.Target != 0 || got.Applied != 100 || got.Status != DailyManualReview || got.LastError != DailyErrorTargetBelowApplied {
		t.Fatalf("unsafe release event=%+v daily=%+v", resolved, got)
	}
	for _, fact := range []string{`"rebate_target":"0.0000"`, `"rebate_applied":"0.0100"`, `"overage":"0.0100"`} {
		if !strings.Contains(resolved.Reason, fact) {
			t.Fatalf("risk reason=%s missing %s", resolved.Reason, fact)
		}
	}

	orderID := "risk-release-order"
	if _, err = wallets.ApplyMutation(ctx, wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: "invited", TransactionNo: "risk-release-recharge", Type: wallet.TransactionRecharge, Amount: 1000, FundingSource: wallet.FundingSourcePayment, RelatedOrderID: &orderID}, TransactionID: strings.Repeat("9", 32), OutboxEventID: strings.Repeat("a", 32), CreatedAt: start}); err != nil {
		t.Fatal(err)
	}
	if _, err = wallets.ApplyMutation(ctx, wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: "invited", TransactionNo: "risk-release-consume", Type: wallet.TransactionConsume, Amount: 1000, RebateBusinessDate: &start}, TransactionID: strings.Repeat("b", 32), OutboxEventID: strings.Repeat("c", 32), CreatedAt: start.Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	resolved, err = store.ResolveRiskEvent(ctx, "risk", "release", "operator", "safe", start.Add(3*time.Hour))
	if err != nil || resolved.Status != RiskEventReleased {
		t.Fatalf("safe release event=%+v err=%v", resolved, err)
	}
	if got = store.dailySettlements[key]; got.Status != DailyManualReview || got.Applied != 100 {
		t.Fatalf("release settled money early: %+v", got)
	}
	if err = store.SettleDailyAtomic(ctx, date, "invited", start.Add(4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got = store.dailySettlements[key]; got.Status != DailySettled || got.Basis != 1000 || got.Target != 100 || got.Applied != 100 {
		t.Fatalf("worker settlement=%+v", got)
	}
}

func TestMemoryDailySettlementRollsBackWalletDailyAndOutboxTogether(t *testing.T) {
	ctx := context.Background()
	date := BusinessDate("2026-09-10")
	start, _, err := BusinessDateBounds(date)
	if err != nil {
		t.Fatal(err)
	}
	wallets := wallet.NewMemoryRepository()
	store := NewMemoryStore(wallets)
	store.links["invited"] = Link{InvitedUserID: "invited", InviterUserID: "inviter", InviterRoleSnapshot: RoleUser, Status: LinkStatusActive, BoundAt: start}
	orderID := "rollback-order"
	if _, err = wallets.ApplyMutation(ctx, wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: "invited", TransactionNo: "rollback-recharge", Type: wallet.TransactionRecharge, Amount: 100000, FundingSource: wallet.FundingSourcePayment, RelatedOrderID: &orderID}, TransactionID: strings.Repeat("5", 32), OutboxEventID: strings.Repeat("6", 32), CreatedAt: start}); err != nil {
		t.Fatal(err)
	}
	if _, err = wallets.ApplyMutation(ctx, wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: "invited", TransactionNo: "rollback-consume", Type: wallet.TransactionConsume, Amount: 100000, RebateBusinessDate: &start}, TransactionID: strings.Repeat("7", 32), OutboxEventID: strings.Repeat("8", 32), CreatedAt: start.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	store.beforeDailyPublish = func() error { return errors.New("injected before daily publish") }
	if err = store.SettleDailyAtomic(ctx, date, "invited", start.Add(2*time.Hour)); err == nil {
		t.Fatal("expected injected failure")
	}
	if _, ok := store.dailySettlements[dailySettlementKey(date, "invited")]; ok {
		t.Fatal("daily fact partially published")
	}
	account, _ := wallets.GetByUser(ctx, "inviter")
	transactions, _ := wallets.ListTransactions(ctx, "inviter", 10, nil)
	if account.PromoBalance != 0 || len(transactions) != 0 {
		t.Fatalf("wallet partially published: account=%+v transactions=%+v", account, transactions)
	}
	store.beforeDailyPublish = nil
	if err = store.SettleDailyAtomic(ctx, date, "invited", start.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	transactions, _ = wallets.ListTransactions(ctx, "inviter", 10, nil)
	if len(transactions) != 1 || !wallets.HasPendingOutboxForTransaction(transactions[0].ID) {
		t.Fatalf("recovery transactions=%+v", transactions)
	}
}

func TestMemoryDailySettlementFrozenSnapshotLateBasisAndConcurrency(t *testing.T) {
	ctx := context.Background()
	date := BusinessDate("2026-09-10")
	start, _, _ := BusinessDateBounds(date)
	wallets := wallet.NewMemoryRepository()
	store := NewMemoryStore(wallets)
	store.links["invited"] = Link{InvitedUserID: "invited", InviterUserID: "inviter", InviterRoleSnapshot: RoleUser, Status: LinkStatusActive, BoundAt: start}
	creditAndConsume := func(suffix string, amount wallet.Amount) {
		orderID := "late-order-" + suffix
		if _, err := wallets.ApplyMutation(ctx, wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: "invited", TransactionNo: "late-recharge-" + suffix, Type: wallet.TransactionRecharge, Amount: amount, FundingSource: wallet.FundingSourcePayment, RelatedOrderID: &orderID}, TransactionID: strings.Repeat(suffix, 32), OutboxEventID: strings.Repeat(strings.ToUpper(suffix), 32), CreatedAt: start}); err != nil {
			t.Fatal(err)
		}
		if _, err := wallets.ApplyMutation(ctx, wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: "invited", TransactionNo: "late-consume-" + suffix, Type: wallet.TransactionConsume, Amount: amount, RebateBusinessDate: &start}, TransactionID: strings.Repeat(suffix, 31) + "0", OutboxEventID: strings.Repeat(strings.ToUpper(suffix), 31) + "0", CreatedAt: start.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	creditAndConsume("a", 70000)
	if err := store.SettleDailyAtomic(ctx, date, "invited", start.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	delete(store.links, "invited")
	store.rules[0].Status = RuleStatusRetired
	creditAndConsume("b", 30000)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- store.SettleDailyAtomic(ctx, date, "invited", start.Add(3*time.Hour)) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got := store.dailySettlements[dailySettlementKey(date, "invited")]
	account, _ := wallets.GetByUser(ctx, "inviter")
	transactions, _ := wallets.ListTransactions(ctx, "inviter", 10, nil)
	if got.Basis != 100000 || got.Target != 10000 || got.Applied != 10000 || account.PromoBalance != 10000 || len(transactions) != 2 {
		t.Fatalf("late/concurrent daily=%+v wallet=%+v tx=%d", got, account, len(transactions))
	}
}
