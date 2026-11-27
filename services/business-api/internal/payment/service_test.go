package payment

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type fakeGateway struct {
	channel      string
	method       PaymentMethod
	repo         Repository
	notification PaymentNotification
	query        GatewayOrder
	createErr    error
	closeErr     error
	closed       bool
}

func (g *fakeGateway) Channel() string {
	if g.channel != "" {
		return g.channel
	}
	return string(g.method) + "_main"
}
func (g *fakeGateway) Method() PaymentMethod { return g.method }
func (g *fakeGateway) CreatePayment(ctx context.Context, o Order) (PaymentIntent, error) {
	if g.repo != nil {
		if _, err := g.repo.GetByOrderNo(ctx, o.OrderNo); err != nil {
			return PaymentIntent{}, errors.New("local order not persisted before gateway call")
		}
	}
	if g.createErr != nil {
		return PaymentIntent{}, g.createErr
	}
	return PaymentIntent{PaymentURL: "qr://" + o.OrderNo}, nil
}
func (g *fakeGateway) VerifyNotification(context.Context, *http.Request) (PaymentNotification, error) {
	return g.notification, nil
}
func (g *fakeGateway) QueryOrder(context.Context, string) (GatewayOrder, error) { return g.query, nil }
func (g *fakeGateway) CloseOrder(context.Context, string) error                 { g.closed = true; return g.closeErr }

type fakeWallet struct {
	fail    int
	applied map[string]wallet.ApplyResult
	calls   int
}

func (w *fakeWallet) CreditEligible(_ context.Context, c wallet.WriteCommand) (wallet.ApplyResult, error) {
	w.calls++
	if w.fail > 0 {
		w.fail--
		return wallet.ApplyResult{}, errors.New("temporary wallet failure")
	}
	if w.applied == nil {
		w.applied = make(map[string]wallet.ApplyResult)
	}
	if result, ok := w.applied[c.TransactionNo]; ok {
		result.Idempotent = true
		return result, nil
	}
	result := wallet.ApplyResult{}
	w.applied[c.TransactionNo] = result
	return result, nil
}

func TestCreateOrderPersistsBeforeGateway(t *testing.T) {
	repo := NewMemoryRepository(wallet.NewMemoryRepository())
	gw := &fakeGateway{method: MethodAlipay, repo: repo}
	svc, err := NewService(repo, map[PaymentMethod]string{gw.method: gw.Channel()}, gw)
	if err != nil {
		t.Fatal(err)
	}
	order, err := svc.CreateOrder(context.Background(), "0123456789abcdef0123456789abcdef", MethodAlipay, 100)
	if err != nil {
		t.Fatal(err)
	}
	if order.PaymentURL == "" || order.Status != StatusPending {
		t.Fatalf("unexpected order: %+v", order)
	}
}

func TestMaintenanceCallbackReplayAcrossServiceHandover(t *testing.T) {
	ctx := context.Background()
	w := wallet.NewMemoryRepository()
	repo := NewMemoryRepository(w)
	gw := &fakeGateway{channel: ChannelYouqianMain, method: MethodAlipay}
	old, err := NewService(repo, map[PaymentMethod]string{MethodAlipay: ChannelYouqianMain}, gw)
	if err != nil { t.Fatal(err) }
	order, err := old.CreateOrder(ctx, "synthetic-owner", MethodAlipay, 100)
	if err != nil { t.Fatal(err) }
	// The callback arrives while ingress is unavailable; replay and query share persisted identity.
	gw.notification = PaymentNotification{OrderNo: order.OrderNo, TransactionID: "maintenance-tx", Amount: 100, PaidAt: time.Now()}
	gw.query = GatewayOrder{State: GatewayStatePaid, TransactionID: "maintenance-tx", Amount: 100, PaidAt: gw.notification.PaidAt}
	next, err := NewService(repo, map[PaymentMethod]string{MethodAlipay: ChannelYouqianMain}, gw)
	if err != nil { t.Fatal(err) }
	for i := 0; i < 2; i++ {
		req, _ := http.NewRequest(http.MethodPost, "/", nil)
		if err := next.HandleNotification(ctx, ChannelYouqianMain, MethodAlipay, req); err != nil { t.Fatal(err) }
		if _, err := next.QueryOrderStatus(ctx, order.UserID, order.OrderNo); err != nil { t.Fatal(err) }
	}
	funds, err := w.GetOrderFunds(ctx, order.ID)
	if err != nil || funds.Credited != 10000 { t.Fatalf("duplicate credit or lost order: %+v %v", funds, err) }
}

func TestNotificationRetriesWalletAndReachesCredited(t *testing.T) {
	repo := &failCreditRepository{Repository: NewMemoryRepository(wallet.NewMemoryRepository()), fail: true}
	paidAt := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	gw := &fakeGateway{method: MethodWechat, notification: PaymentNotification{TransactionID: "wx-tx", Amount: 299, PaidAt: paidAt}}
	svc, err := NewService(repo, map[PaymentMethod]string{gw.method: gw.Channel()}, gw)
	if err != nil {
		t.Fatal(err)
	}
	order, err := svc.CreateOrder(context.Background(), "0123456789abcdef0123456789abcdef", MethodWechat, 299)
	if err != nil {
		t.Fatal(err)
	}
	gw.notification.OrderNo = order.OrderNo
	req, _ := http.NewRequest(http.MethodPost, "/", nil)
	if err := svc.HandleNotification(context.Background(), ChannelWechatMain, MethodWechat, req); err == nil {
		t.Fatal("expected first wallet attempt to fail")
	}
	stored, _ := repo.GetByOrderNo(context.Background(), order.OrderNo)
	if stored.Status != StatusCredited {
		t.Fatalf("status=%s, want credited", stored.Status)
	}
	if err := svc.HandleNotification(context.Background(), ChannelWechatMain, MethodWechat, req); err != nil {
		t.Fatal(err)
	}
	stored, _ = repo.GetByOrderNo(context.Background(), order.OrderNo)
	if stored.Status != StatusCredited {
		t.Fatalf("status=%s, want credited", stored.Status)
	}
}
func TestQueryPaidOrderUsesSameSettlementPath(t *testing.T) {
	repo := NewMemoryRepository(wallet.NewMemoryRepository())
	gw := &fakeGateway{method: MethodAlipay, query: GatewayOrder{State: GatewayStatePaid, TransactionID: "ali-tx", Amount: 500, PaidAt: time.Now()}}
	svc, _ := NewService(repo, map[PaymentMethod]string{gw.method: gw.Channel()}, gw)
	order, err := svc.CreateOrder(context.Background(), "0123456789abcdef0123456789abcdef", MethodAlipay, 500)
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.QueryOrderStatus(context.Background(), order.UserID, order.OrderNo)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusCredited {
		t.Fatalf("status=%s", got.Status)
	}
}
func TestCancelRejectsOtherUser(t *testing.T) {
	repo := NewMemoryRepository(wallet.NewMemoryRepository())
	gw := &fakeGateway{method: MethodAlipay}
	svc, _ := NewService(repo, map[PaymentMethod]string{gw.method: gw.Channel()}, gw)
	order, err := svc.CreateOrder(context.Background(), "0123456789abcdef0123456789abcdef", MethodAlipay, 100)
	if err != nil {
		t.Fatal(err)
	}
	err = svc.CancelOrder(context.Background(), "ffffffffffffffffffffffffffffffff", order.OrderNo)
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("err=%v", err)
	}
	if gw.closed {
		t.Fatal("gateway must not be called for unauthorized user")
	}
}

func TestAmbiguousCreateFailureKeepsOrderPendingWhenCloseFails(t *testing.T) {
	repo := NewMemoryRepository(wallet.NewMemoryRepository())
	gw := &fakeGateway{method: MethodAlipay, repo: repo, createErr: errors.New("timeout"), closeErr: errors.New("close unknown")}
	svc, _ := NewService(repo, map[PaymentMethod]string{gw.method: gw.Channel()}, gw)
	_, err := svc.CreateOrder(context.Background(), "0123456789abcdef0123456789abcdef", MethodAlipay, 100)
	if err == nil {
		t.Fatal("expected create failure")
	}
	orders, total, err := repo.ListByUser(context.Background(), "0123456789abcdef0123456789abcdef", 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || orders[0].Status != StatusPending {
		t.Fatalf("orders=%+v", orders)
	}
}

// 钱包已提交而订单标记失败时，回调重放不能重复生成合格来源。
type failCreditRepository struct {
	Repository
	fail bool
}

// CreditPaidOrder 已包含钱包流水、订单状态和 outbox 的原子边界；这里模拟
// 提交响应丢失，验证重放只读取同一已提交事实而不会再次入账。
func (r *failCreditRepository) CreditPaidOrder(ctx context.Context, command CreditPaidOrderCommand) (Order, error) {
	if r.fail {
		r.fail = false
		_, err := r.Repository.CreditPaidOrder(ctx, command)
		if err != nil {
			return Order{}, err
		}
		return Order{}, errors.New("commit response unavailable")
	}
	return r.Repository.CreditPaidOrder(ctx, command)
}
func TestPaymentCreditsEligibleFundsOnceAfterMarkFailure(t *testing.T) {
	ctx := context.Background()
	walletRepo := wallet.NewMemoryRepository()
	repo := &failCreditRepository{Repository: NewMemoryRepository(walletRepo), fail: true}
	w, err := wallet.NewService(walletRepo)
	if err != nil {
		t.Fatal(err)
	}
	gw := &fakeGateway{method: MethodAlipay, notification: PaymentNotification{TransactionID: "test-paid", Amount: 500, PaidAt: time.Now().UTC()}}
	svc, err := NewService(repo, map[PaymentMethod]string{gw.method: gw.Channel()}, gw)
	if err != nil {
		t.Fatal(err)
	}
	user := "0123456789abcdef0123456789abcdef"
	order, err := svc.CreateOrder(ctx, user, MethodAlipay, 500)
	if err != nil {
		t.Fatal(err)
	}
	gw.notification.OrderNo = order.OrderNo
	req, _ := http.NewRequest(http.MethodPost, "/", nil)
	if err := svc.HandleNotification(ctx, ChannelAlipayMain, MethodAlipay, req); err == nil {
		t.Fatal("expected commit response failure")
	}
	stored, err := repo.GetByOrderNo(ctx, order.OrderNo)
	if err != nil || stored.Status != StatusCredited {
		t.Fatalf("committed order=%+v err=%v", stored, err)
	}
	state, err := w.Get(ctx, user)
	if err != nil || state.Balance != 50000 || state.RebateEligibleBalance != 50000 {
		t.Fatalf("committed wallet=%+v err=%v", state, err)
	}
	for i := 0; i < 2; i++ {
		if err := svc.HandleNotification(ctx, ChannelAlipayMain, MethodAlipay, req); err != nil {
			t.Fatal(err)
		}
	}
	state, err = w.Get(ctx, user)
	if err != nil || state.Balance != 50000 || state.RebateEligibleBalance != 50000 {
		t.Fatalf("wallet=%+v err=%v", state, err)
	}
	page, err := w.ListTransactions(ctx, user, "", 100)
	if err != nil || len(page.Transactions) != 1 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	tx := page.Transactions[0]
	if tx.FundingSource != wallet.FundingSourcePayment || tx.RebateEligibleDelta != 50000 || tx.RebateBasisDelta != 0 || tx.RelatedOrderID == nil || *tx.RelatedOrderID != order.ID {
		t.Fatalf("tx=%+v", tx)
	}
	stored, err = repo.GetByOrderNo(ctx, order.OrderNo)
	if err != nil || stored.Status != StatusCredited {
		t.Fatalf("order=%+v err=%v", stored, err)
	}
}
