package wallet

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestOnlyTrustedPaymentOrderCanCreateEligibleFunds(t *testing.T) {
	ctx := context.Background()
	for _, source := range []FundingSource{FundingSourceRedemptionCode, FundingSourceAdminRemediation, FundingSourceOther} {
		t.Run("ineligible-"+string(source), func(t *testing.T) {
			s, _ := NewService(NewMemoryRepository())
			command := WriteCommand{UserID: "u", TransactionNo: "credit", Amount: 10000, FundingSource: source}
			if _, err := s.CreditEligible(ctx, command); !errors.Is(err, ErrInvalidFundingSource) {
				t.Fatalf("source=%s err=%v", source, err)
			}
		})
	}

	s, _ := NewService(NewMemoryRepository())
	orderID := "payment-order-1"
	command := WriteCommand{UserID: "u", TransactionNo: "payment:credit", Amount: 10000, FundingSource: FundingSourcePayment, RelatedOrderID: &orderID}
	result, err := s.CreditEligible(ctx, command)
	if err != nil || result.Wallet.RebateEligibleBalance != 10000 || result.Transaction.RebateBasisDelta != 0 || result.Transaction.FundingSource != FundingSourcePayment {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	replay, err := s.CreditEligible(ctx, command)
	if err != nil || !replay.Idempotent {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
}

func TestAdministrativeRemediationKeepsItsActualIneligibleSource(t *testing.T) {
	ctx := context.Background()
	s, _ := NewService(NewMemoryRepository())
	result, err := s.CreditIneligible(ctx, WriteCommand{
		UserID: "u", TransactionNo: "remediation:credit", Amount: 10000, FundingSource: FundingSourceAdminRemediation,
		Admin: &AdminMutationContext{ActorUserID: "admin", ActorRole: "admin", Reason: "人工补救", RequestID: "request", IP: "127.0.0.1"},
	})
	if err != nil || result.Wallet.Balance != 10000 || result.Wallet.RebateEligibleBalance != 0 || result.Transaction.FundingSource != FundingSourceAdminRemediation {
		t.Fatalf("remediation source changed: result=%+v err=%v", result, err)
	}
}

func TestCallerCannotInjectPositiveRebateBasis(t *testing.T) {
	s, _ := NewService(NewMemoryRepository())
	ctx := context.Background()
	for _, kind := range []TransactionType{TransactionAdjust, TransactionRecharge, TransactionRefund, TransactionPromoConvert, TransactionPromoCredit, TransactionConsume} {
		_, err := s.Apply(ctx, WriteCommand{UserID: "u", TransactionNo: "forged:" + string(kind), Type: kind, Amount: 10000, RebateBasisDelta: 10000})
		if err == nil {
			t.Fatalf("kind=%s accepted forged basis", kind)
		}
	}
	state, err := s.Get(ctx, "u")
	if err != nil || state.Balance != 0 || state.RebateEligibleBalance != 0 || state.PromoBalance != 0 {
		t.Fatalf("state=%+v err=%v", state, err)
	}
}

func TestTransactionIDAndOrderOwnershipConflictsPreserveOriginalFunding(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()
	service, err := NewService(repo)
	if err != nil {
		t.Fatal(err)
	}
	userA := "transaction-owner-a"
	userB := "transaction-owner-b"
	orderA := "payment-order-owner-a"
	createdAt := testFundingTime()
	first := Mutation{
		WriteCommand: WriteCommand{UserID: userA, TransactionNo: "payment:owner-a", Type: TransactionRecharge, Amount: 10000, FundingSource: FundingSourcePayment, RelatedOrderID: &orderA},
		TransactionID: "shared-transaction-id", OutboxEventID: "outbox-owner-a", CreatedAt: createdAt,
	}
	result, err := repo.ApplyMutation(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	originalFunds, err := repo.GetOrderFunds(ctx, orderA)
	if err != nil {
		t.Fatal(err)
	}

	otherOrder := "payment-order-owner-b"
	sameTransactionOtherNo := first
	sameTransactionOtherNo.TransactionNo = "payment:owner-a-replay-with-other-no"
	sameTransactionOtherNo.RelatedOrderID = &otherOrder
	sameTransactionOtherNo.OutboxEventID = "outbox-owner-b"
	if _, err := repo.ApplyMutation(ctx, sameTransactionOtherNo); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("same transaction ID with another transaction number err=%v", err)
	}
	sameTransactionOtherUser := first
	sameTransactionOtherUser.UserID = userB
	sameTransactionOtherUser.TransactionNo = "payment:owner-b"
	sameTransactionOtherUser.RelatedOrderID = &otherOrder
	sameTransactionOtherUser.OutboxEventID = "outbox-owner-b-user"
	if _, err := repo.ApplyMutation(ctx, sameTransactionOtherUser); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("same transaction ID across users err=%v", err)
	}

	// 订单额度归属也必须跨用户固定；不能让 userB 覆盖 userA 的来源分配。
	crossUserOrder := first
	crossUserOrder.UserID = userB
	crossUserOrder.TransactionNo = "payment:cross-user-existing-order"
	crossUserOrder.TransactionID = "cross-user-order-transaction"
	crossUserOrder.OutboxEventID = "cross-user-order-outbox"
	if _, err := repo.ApplyMutation(ctx, crossUserOrder); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("cross-user existing order err=%v", err)
	}

	transactions, err := repo.ListTransactions(ctx, userA, 10, nil)
	if err != nil || len(transactions) != 1 || transactions[0].ID != result.Transaction.ID || transactions[0].TransactionNo != first.TransactionNo {
		t.Fatalf("original transactions=%+v err=%v", transactions, err)
	}
	gotFunds, err := repo.GetOrderFunds(ctx, orderA)
	if err != nil || gotFunds != originalFunds {
		t.Fatalf("original order funds changed: got=%+v want=%+v err=%v", gotFunds, originalFunds, err)
	}
	stateB, err := service.Get(ctx, userB)
	if err != nil || stateB.Balance != 0 || stateB.RebateEligibleBalance != 0 {
		t.Fatalf("cross-user wallet changed: %+v err=%v", stateB, err)
	}
}

func testFundingTime() time.Time {
	return time.Date(2026, 9, 14, 12, 0, 0, 0, time.UTC)
}
