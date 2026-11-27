package payment

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type reconcileService struct {
	Service
	calls  int
	cancel context.CancelFunc
}

func (s *reconcileService) QueryOrderStatus(context.Context, string, string) (Order, error) {
	s.calls++
	if s.cancel != nil {
		s.cancel()
	}
	return Order{}, errors.New("untrusted response")
}

func TestReconcileWithoutBrowserCreditsAndRestartsIdempotently(t *testing.T) {
	ctx := context.Background()
	w := wallet.NewMemoryRepository()
	r := NewMemoryRepository(w)
	g := &fakeGateway{channel: ChannelYouqianMain, method: MethodAlipay, query: GatewayOrder{State: GatewayStatePaid, PaymentMethod: MethodWechat, Amount: 100, TransactionID: "synthetic-tx", PaidAt: time.Now()}}
	wx := &fakeGateway{channel: ChannelYouqianMain, method: MethodWechat}
	s, _ := NewService(r, map[PaymentMethod]string{MethodAlipay: ChannelYouqianMain, MethodWechat: ChannelYouqianMain}, g, wx)
	o, err := s.CreateOrder(ctx, "synthetic-owner", MethodScan, 100)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		checked, credited, failed := ReconcileOrders(ctx, s, []Order{o})
		if checked != 1 || credited != 1 || failed != 0 {
			t.Fatalf("checked=%d credited=%d failed=%d", checked, credited, failed)
		}
	}
	funds, err := w.GetOrderFunds(ctx, o.ID)
	got, _ := r.GetByOrderNo(ctx, o.OrderNo)
	if err != nil || funds.Credited != 10000 || got.Status != StatusCredited || got.PaymentMethod != MethodWechat {
		t.Fatalf("funds=%+v status=%s err=%v", funds, got.Status, err)
	}
}

func TestReconcileKeepsErrorsAndHonorsCancellation(t *testing.T) {
	orders := []Order{{PaymentChannel: ChannelYouqianMain, Status: StatusPending}, {PaymentChannel: ChannelYouqianMain, Status: StatusPaid}, {PaymentChannel: ChannelAlipayMain, Status: StatusPending}, {PaymentChannel: ChannelYouqianMain, Status: StatusCredited}}
	s := &reconcileService{}
	checked, credited, failed := ReconcileOrders(context.Background(), s, orders)
	if checked != 4 || credited != 0 || failed != 2 || s.calls != 2 {
		t.Fatal("must continue past errors and skip other channels or credited orders")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s = &reconcileService{cancel: cancel}
	checked, _, failed = ReconcileOrders(ctx, s, orders)
	if checked != 1 || failed != 1 {
		t.Fatal("cancelled batch must report the actual last attempt")
	}
}
