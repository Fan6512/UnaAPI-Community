package payment

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type rechargeReadFailureRepository struct {
	*MemoryRepository
	err     error
	records []RechargeRecord
}

func (r rechargeReadFailureRepository) ListCreditedRecharges(context.Context, string, int, *RechargeRecordCursor) ([]RechargeRecord, error) {
	return r.records, r.err
}

func TestRechargeRecordsRejectUnknownSource(t *testing.T) {
	for _, source := range []string{"", "other"} {
		repo := rechargeReadFailureRepository{MemoryRepository: NewMemoryRepository(wallet.NewMemoryRepository()), records: []RechargeRecord{{Amount: 10000, Source: source}}}
		service, err := NewService(repo, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.ListRechargeRecords(context.Background(), "owner", "", 20); !errors.Is(err, errPublicProjection) {
			t.Fatalf("unknown source %q: %v", source, err)
		}
	}
}

func TestRechargeReadPreservesProjectionAndRepositoryErrors(t *testing.T) {
	cause := errors.New("sql secret")
	repo := rechargeReadFailureRepository{MemoryRepository: NewMemoryRepository(wallet.NewMemoryRepository()), err: cause}
	service, err := NewService(repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.ListRechargeRecords(context.Background(), "owner", "", 20)
	if !errors.Is(err, errPublicProjection) || !errors.Is(err, cause) {
		t.Fatalf("error chain=%v", err)
	}
}

func TestRechargeRecordsOnlyReturnOwnedCreditedOrdersInYuan(t *testing.T) {
	repo := NewMemoryRepository(wallet.NewMemoryRepository())
	at := time.Date(2026, 9, 20, 1, 2, 3, 0, time.UTC)
	orders := []Order{
		{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", OrderNo: "credited-a", UserID: "owner", Amount: 1234, Status: StatusCredited, CreditedAt: &at},
		{ID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", OrderNo: "pending-a", UserID: "owner", Amount: 9999, Status: StatusPending},
		{ID: "cccccccccccccccccccccccccccccccc", OrderNo: "credited-b", UserID: "other", Amount: 7777, Status: StatusCredited, CreditedAt: &at},
		{ID: "dddddddddddddddddddddddddddddddd", OrderNo: "unmatched", UserID: "owner", Amount: 9999, Status: StatusCredited, CreditedAt: &at},
		{ID: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", OrderNo: "code", UserID: "owner", BusinessType: "recharge_code", Amount: 125, Status: StatusCredited, CreditedAt: &at},
		{ID: "ffffffffffffffffffffffffffffffff", OrderNo: "other-code", UserID: "other", BusinessType: "recharge_code", Amount: 700, Status: StatusCredited, CreditedAt: &at},
		{ID: "gggggggggggggggggggggggggggggggg", OrderNo: "pending-code", UserID: "owner", BusinessType: "recharge_code", Amount: 9999, Status: StatusPending},
	}
	for _, order := range orders {
		repo.orders[order.OrderNo] = order
		repo.orderIDs[order.ID] = order.OrderNo
		if order.Status == StatusCredited && order.OrderNo != "unmatched" && order.BusinessType != "recharge_code" {
			seedRechargeFunds(t, repo, order)
		}
	}
	service, err := NewService(repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	beforeOrders := len(repo.orders)
	beforeTransactions := len(repo.transactions)
	beforeWallet, _ := repo.wallets.GetByUser(context.Background(), "owner")
	beforeFunds, _ := repo.wallets.GetOrderFunds(context.Background(), orders[0].ID)
	beforeOutbox, _ := repo.wallets.OutboxEvent(stablePaymentID(orders[0].ID + ":outbox"))
	page, err := service.ListRechargeRecords(context.Background(), "owner", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 2 || page.Records[0].Amount.String() != "1.2500" || page.Records[0].Source != "recharge_code" || page.Records[1].Amount.String() != "12.3400" || page.Records[1].Source != "recharge" || !page.Records[0].CreditedAt.Equal(at) {
		t.Fatalf("records=%#v", page.Records)
	}
	if len(repo.orders) != beforeOrders || len(repo.transactions) != beforeTransactions {
		t.Fatal("read changed payment or wallet state")
	}
	afterWallet, _ := repo.wallets.GetByUser(context.Background(), "owner")
	afterFunds, _ := repo.wallets.GetOrderFunds(context.Background(), orders[0].ID)
	afterOutbox, _ := repo.wallets.OutboxEvent(stablePaymentID(orders[0].ID + ":outbox"))
	if !reflect.DeepEqual(beforeWallet, afterWallet) || !reflect.DeepEqual(beforeFunds, afterFunds) || !reflect.DeepEqual(beforeOutbox, afterOutbox) {
		t.Fatal("read changed persisted wallet or order funds")
	}
	if _, err := repo.wallets.GetOrderFunds(context.Background(), orders[4].ID); !errors.Is(err, wallet.ErrNotFound) {
		t.Fatalf("code read created refundable funds: %v", err)
	}
}

func TestRechargeRecordCursorIsStableForEqualTimestamps(t *testing.T) {
	repo := NewMemoryRepository(wallet.NewMemoryRepository())
	at := time.Date(2026, 9, 20, 1, 2, 3, 0, time.UTC)
	for _, id := range []string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"} {
		order := Order{ID: id, OrderNo: id, UserID: "owner", Amount: 100, Status: StatusCredited, CreditedAt: &at}
		if id[0] == 'b' {
			order.BusinessType = "recharge_code"
		}
		repo.orders[id] = order
		repo.orderIDs[id] = id
		if order.BusinessType != "recharge_code" {
			seedRechargeFunds(t, repo, order)
		}
	}
	service, _ := NewService(repo, nil)
	first, err := service.ListRechargeRecords(context.Background(), "owner", "", 1)
	if err != nil || len(first.Records) != 1 || first.NextCursor == "" {
		t.Fatalf("first=%#v err=%v", first, err)
	}
	second, err := service.ListRechargeRecords(context.Background(), "owner", first.NextCursor, 1)
	if err != nil || len(second.Records) != 1 || first.Records[0].OrderID == second.Records[0].OrderID {
		t.Fatalf("second=%#v err=%v", second, err)
	}
	if first.Records[0].Source != "recharge_code" || second.Records[0].Source != "recharge" || second.NextCursor != "" {
		t.Fatalf("mixed cursor sources first=%#v second=%#v", first, second)
	}
	if _, err := service.ListRechargeRecords(context.Background(), "owner", "not-valid!", 1); err != ErrInvalidCursor {
		t.Fatalf("invalid cursor err=%v", err)
	}
}

func seedRechargeFunds(t *testing.T, repo *MemoryRepository, order Order) {
	t.Helper()
	_, err := repo.wallets.ApplyMutation(context.Background(), wallet.Mutation{
		WriteCommand:  wallet.WriteCommand{UserID: order.UserID, TransactionNo: "payment:" + order.OrderNo, Type: wallet.TransactionRecharge, FundingSource: wallet.FundingSourcePayment, Amount: wallet.Amount(order.Amount) * 100, RelatedOrderID: &order.ID},
		TransactionID: stablePaymentID(order.ID + ":transaction"), OutboxEventID: stablePaymentID(order.ID + ":outbox"), CreatedAt: *order.CreditedAt,
	})
	if err != nil {
		t.Fatal(err)
	}
}
