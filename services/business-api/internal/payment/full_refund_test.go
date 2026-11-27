package payment

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

func TestRefundRequiresEntireUnspentOrder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		amount  wallet.Amount
		consume bool
		want    error
	}{
		{"partial", 5000, false, ErrValidation},
		{"overpayment", 10100, false, ErrValidation},
		{"consumed", 10000, true, wallet.ErrInsufficientBalance},
		{"full", 10000, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			at := time.Now().UTC()
			wallets := wallet.NewMemoryRepository()
			orders := NewMemoryRepository(wallets)
			gateway := &fakeGateway{method: MethodAlipay, query: GatewayOrder{State: GatewayStatePaid, TransactionID: "paid", Amount: 100, PaidAt: at}}
			svc, err := NewService(orders, map[PaymentMethod]string{MethodAlipay: gateway.Channel()}, gateway)
			if err != nil {
				t.Fatal(err)
			}
			order, err := svc.CreateOrder(ctx, "owner", MethodAlipay, 100)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = svc.QueryOrderStatus(ctx, "owner", order.OrderNo); err != nil {
				t.Fatal(err)
			}
			if tc.consume {
				w, _ := wallet.NewService(wallets)
				if _, err = w.Consume(ctx, wallet.WriteCommand{UserID: "owner", TransactionNo: "consume", Amount: 100, RelatedOrderID: &order.ID, RebateBusinessDate: &at}); err != nil {
					t.Fatal(err)
				}
			}
			repo := NewMemoryOutflowRepository(wallets, nil, orders)
			request := Outflow{ID: "refund", UserID: "owner", Kind: OutflowRefund, OrderID: order.ID, Amount: tc.amount, CreatedAt: at}
			before, _ := wallets.GetOrderFunds(ctx, order.ID)
			_, err = repo.ReserveOutflow(ctx, request)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err=%v want=%v", err, tc.want)
			}
			after, _ := wallets.GetOrderFunds(ctx, order.ID)
			if tc.want != nil {
				if before != after {
					t.Fatal("rejected refund changed funds")
				}
				return
			}
			if after.Reserved != 10000 || after.Available != 0 {
				t.Fatalf("funds=%+v", after)
			}
			if _, err = repo.ReserveOutflow(ctx, request); err != nil {
				t.Fatal(err)
			}
			request.ID = "duplicate"
			if _, err = repo.ReserveOutflow(ctx, request); !errors.Is(err, wallet.ErrInsufficientBalance) {
				t.Fatalf("duplicate full refund=%v", err)
			}
		})
	}
}
