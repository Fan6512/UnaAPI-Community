package payment

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

func TestGatewayRegistrationAndDefaults(t *testing.T) {
	repo := NewMemoryRepository(wallet.NewMemoryRepository())
	official := &fakeGateway{method: MethodAlipay}
	other := &fakeGateway{method: MethodAlipay, channel: ChannelYouqianMain}
	for _, tc := range []struct {
		defaults map[PaymentMethod]string
		gateways []Gateway
		want     error
	}{
		{nil, []Gateway{official, other}, nil},
		{map[PaymentMethod]string{MethodAlipay: ChannelYouqianMain}, []Gateway{official, other}, nil},
		{nil, []Gateway{official, official}, ErrDuplicateGateway},
		{map[PaymentMethod]string{MethodAlipay: ChannelYouqianMain}, []Gateway{official}, ErrValidation},
		{nil, []Gateway{nil}, ErrValidation},
		{nil, []Gateway{&fakeGateway{method: "other"}}, ErrUnsupportedMethod},
		{nil, []Gateway{&fakeGateway{method: MethodAlipay, channel: " bad "}}, ErrValidation},
	} {
		_, err := NewService(repo, tc.defaults, tc.gateways...)
		if !errors.Is(err, tc.want) {
			t.Fatalf("err=%v want=%v", err, tc.want)
		}
	}
	svc, _ := NewService(repo, nil, official)
	if len(svc.EnabledMethods()) != 0 {
		t.Fatal("gateway without default enabled creation")
	}
}

func TestOfficialChannelsRequireMethodAndRejectAggregateSelection(t *testing.T) {
	svc, _ := NewService(NewMemoryRepository(wallet.NewMemoryRepository()), map[PaymentMethod]string{MethodAlipay: ChannelAlipayMain}, &fakeGateway{method: MethodAlipay})
	for _, method := range []PaymentMethod{"", MethodScan} {
		if _, err := svc.CreateOrder(context.Background(), "owner", method, 100); !errors.Is(err, ErrUnsupportedMethod) {
			t.Fatalf("method=%s err=%v", method, err)
		}
	}
}

func TestDefaultSwitchKeepsExistingOrderChannel(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository(wallet.NewMemoryRepository())
	old := &fakeGateway{method: MethodAlipay, query: GatewayOrder{State: GatewayStatePending}}
	next := &fakeGateway{method: MethodAlipay, channel: ChannelYouqianMain, query: GatewayOrder{State: GatewayStateClosed}}
	defaults := map[PaymentMethod]string{MethodAlipay: old.Channel()}
	first, _ := NewService(repo, defaults, old, next)
	defaults[MethodAlipay] = next.Channel()
	order, err := first.CreateOrder(ctx, "owner", MethodAlipay, 100)
	if err != nil {
		t.Fatal(err)
	}
	switched, _ := NewService(repo, defaults, old, next)
	got, err := switched.QueryOrderStatus(ctx, "owner", order.OrderNo)
	if err != nil || got.Status != StatusPending {
		t.Fatalf("order=%+v err=%v", got, err)
	}
	if err := switched.CancelOrder(ctx, "owner", order.OrderNo); err != nil {
		t.Fatal(err)
	}
	if !old.closed || next.closed {
		t.Fatal("cancel used changed default")
	}
	fresh, err := switched.CreateOrder(ctx, "owner", MethodAlipay, 100)
	if err != nil || fresh.PaymentChannel != next.Channel() {
		t.Fatalf("order=%+v err=%v", fresh, err)
	}
	raw, _ := json.Marshal(fresh)
	if strings.Contains(string(raw), "channel") || strings.Contains(string(raw), ChannelYouqianMain) {
		t.Fatalf("channel leaked: %s", raw)
	}
	if !regexp.MustCompile(`^M\d{19}$`).MatchString(fresh.OrderNo) {
		t.Fatalf("bad order number %q", fresh.OrderNo)
	}
}

func TestWrongChannelRejectedAndConcurrentNotificationsCreditOnce(t *testing.T) {
	ctx := context.Background()
	wallets := wallet.NewMemoryRepository()
	repo := NewMemoryRepository(wallets)
	official := &fakeGateway{method: MethodAlipay}
	other := &fakeGateway{method: MethodAlipay, channel: ChannelYouqianMain}
	svc, _ := NewService(repo, map[PaymentMethod]string{MethodAlipay: official.Channel()}, official, other)
	order, err := svc.CreateOrder(ctx, "owner", MethodAlipay, 100)
	if err != nil {
		t.Fatal(err)
	}
	notification := PaymentNotification{OrderNo: order.OrderNo, TransactionID: "provider-tx", Amount: 100, PaidAt: time.Now()}
	official.notification, other.notification = notification, notification
	req := httptest.NewRequest("POST", "/", nil)
	if err := svc.HandleNotification(ctx, other.Channel(), MethodAlipay, req); !errors.Is(err, ErrChannelMismatch) {
		t.Fatalf("wrong channel err=%v", err)
	}
	before, _ := repo.GetByOrderNo(ctx, order.OrderNo)
	if before.Status != StatusPending {
		t.Fatal("wrong channel changed money state")
	}
	var workers sync.WaitGroup
	for i := 0; i < 16; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if err := svc.HandleNotification(ctx, official.Channel(), MethodAlipay, req); err != nil {
				t.Error(err)
			}
		}()
	}
	workers.Wait()
	funds, err := wallets.GetOrderFunds(ctx, order.ID)
	if err != nil || funds.Credited != 10000 {
		t.Fatalf("funds=%+v err=%v", funds, err)
	}
	official.notification.TransactionID = "changed-tx"
	if err := svc.HandleNotification(ctx, official.Channel(), MethodAlipay, req); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("changed transaction accepted: %v", err)
	}
}

func TestTransactionUniquenessUsesMerchantChannel(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository(wallet.NewMemoryRepository())
	for i, channel := range []string{ChannelAlipayMain, ChannelYouqianMain, ChannelAlipayMain} {
		no := string(rune('a' + i))
		order := Order{ID: no, OrderNo: no, PaymentMethod: MethodAlipay, PaymentChannel: channel, Status: StatusPending}
		if err := repo.Create(ctx, order); err != nil {
			t.Fatal(err)
		}
		err := repo.MarkPaid(ctx, no, "same-provider-tx", time.Now(), "", MethodAlipay)
		if i < 2 && err != nil {
			t.Fatal(err)
		}
		if i == 2 && !errors.Is(err, ErrValidation) {
			t.Fatalf("duplicate accepted: %v", err)
		}
	}
}

func TestOutflowResultBindsOriginalPaymentChannel(t *testing.T) {
	o := testOutflow()
	result := ResultForOutflow(o, OutflowResultSucceeded)
	result.PaymentChannel = ChannelYouqianMain
	if err := ValidateOutflowResult(o, result); !errors.Is(err, ErrValidation) {
		t.Fatalf("wrong refund channel accepted: %v", err)
	}
	request := Outflow{ID: "refund", UserID: "owner", Kind: OutflowRefund, OrderID: "order", Amount: 100, CreatedAt: time.Now(), PaymentChannel: ChannelAlipayMain}
	if err := ValidateOutflow(request); !errors.Is(err, ErrValidation) {
		t.Fatalf("caller supplied refund routing: %v", err)
	}
}
