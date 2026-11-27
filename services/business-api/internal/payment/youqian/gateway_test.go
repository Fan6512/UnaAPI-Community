package youqian

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

func testConfig() Config {
	return Config{CashierURL: "https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=test-only", MD5Key: "test-key", AgentNo: "test-agent", MchNo: "test-merchant"}
}

func TestToolkitCallbackAmountIsCents(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method payment.PaymentMethod
		body   string
	}{
		{"wechat", payment.MethodWechat, `{"payOrderId":"P202610120930001","mchOrderNo":"M2717667458000001234","state":2,"wayCode":"WX_JSAPI","feeAmount":1,"amount":100,"successTime":"2026-10-12 09:30:05","mchNo":"M1717000001","agentNo":"A1776766458","ifCode":"wxpay","payCardType":0,"sign":"D03DE3F7D695608C53A4ECE4CBA5B036"}`},
		{"alipay", payment.MethodAlipay, `{"payOrderId":"P202610120935002","mchOrderNo":"M2717667458000001236","state":2,"wayCode":"ALI_JSAPI","feeAmount":1,"amount":100,"successTime":"2026-10-12 09:35:41","mchNo":"M1717000001","agentNo":"A1776766458","ifCode":"alipay","payCardType":0,"sign":"B8526EE6AB3E844AEB105AC16E557A37"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			// Toolkit vectors use a public synthetic key and merchant; no production credentials.
			cfg.MD5Key, cfg.AgentNo, cfg.MchNo = "TESTKEY_9f2c7b41e8a05d63", "A1776766458", "M1717000001"
			g, err := NewGateway(cfg, tc.method)
			if err != nil {
				t.Fatal(err)
			}
			n, err := g.VerifyNotification(context.Background(), httptest.NewRequest("POST", "/", strings.NewReader(tc.body)))
			if err != nil || n.Amount != 100 {
				t.Fatalf("want 100 cents, got %d; error=%v", n.Amount, err)
			}
		})
	}
}

func signedBody(t *testing.T, params map[string]string) string {
	t.Helper()
	sign, err := SignMD5(params, testConfig().MD5Key)
	if err != nil {
		t.Fatal(err)
	}
	params["sign"] = sign
	body, _ := json.Marshal(params)
	return string(body)
}

func callbackValues() map[string]string {
	return map[string]string{"mchOrderNo": "M0000000000000000001", "payOrderId": "test-tx", "agentNo": "test-agent", "mchNo": "test-merchant", "state": "2", "wayCode": "WX_JSAPI", "amount": "100", "successTime": "2026-09-24 17:12:17", "feeAmount": "0", "platformOrderNo": "platform-test"}
}

func TestCashierYuanURLAndCentsCallback(t *testing.T) {
	g, err := NewGateway(testConfig(), payment.MethodWechat)
	if err != nil {
		t.Fatal(err)
	}
	intent, err := g.CreatePayment(context.Background(), payment.Order{OrderNo: "M0000000000000000001", PaymentChannel: g.Channel(), PaymentMethod: g.Method(), Amount: 1029})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(intent.PaymentURL)
	if u.Query().Get("amount") != "10.29" || u.Query().Get("mchOrderNo") != "M0000000000000000001" || u.Query().Get("token") != "test-only" {
		t.Fatal("incorrect cashier parameters")
	}
	p := callbackValues()
	body := signedBody(t, p)
	// 历史样例是 JSON 数值；验签使用原始数字文本，不用浮点数重写。
	body = strings.Replace(body, `"amount":"100"`, `"amount":100`, 1)
	n, err := g.VerifyNotification(context.Background(), httptest.NewRequest("POST", "/", strings.NewReader(body)))
	wantTime := time.Date(2026, 9, 24, 9, 12, 17, 0, time.UTC)
	if err != nil || n.Amount != 100 || !n.PaidAt.Equal(wantTime) {
		t.Fatalf("notification=%+v err=%v", n, err)
	}
	for _, value := range []string{"1", "29", "100", "9999999999"} {
		if _, err := callbackAmountCents(value); err != nil {
			t.Fatalf("amount %s: %v", value, err)
		}
	}
	for _, value := range []string{"", "0", "-1", "+100", " 100", "100.0", "1e2", "NaN", "0.001", "10000000000", strings.Repeat("9", 40)} {
		if _, err := callbackAmountCents(value); !errors.Is(err, payment.ErrValidation) {
			t.Fatalf("accepted %s", value)
		}
	}
}

func TestCallbackRejectsUnsafeOrWrongMerchantData(t *testing.T) {
	g, _ := NewGateway(testConfig(), payment.MethodWechat)
	for _, mutate := range []func(map[string]string){
		func(p map[string]string) { p["mchNo"] = "other" },
		func(p map[string]string) { p["agentNo"] = "other" },
		func(p map[string]string) { p["state"] = "1" },
		func(p map[string]string) { p["wayCode"] = "ALI_QR" },
		func(p map[string]string) { p["amount"] = "0.001" },
		func(p map[string]string) { p["successTime"] = "wrong" },
		func(p map[string]string) { p["payOrderId"] = "" },
	} {
		p := callbackValues()
		mutate(p)
		if _, err := g.VerifyNotification(context.Background(), httptest.NewRequest("POST", "/", strings.NewReader(signedBody(t, p)))); err == nil {
			t.Fatal("invalid callback accepted")
		}
	}
	valid := signedBody(t, callbackValues())
	for _, body := range []string{strings.Replace(valid, `"amount":"100"`, `"amount":"101"`, 1), strings.Replace(valid, `"amount":"100"`, `"amount":"100","amount":"100"`, 1), valid + `{}`, `{"amount":{}}`, strings.Repeat("x", (1<<20)+1)} {
		if _, err := g.VerifyNotification(context.Background(), httptest.NewRequest("POST", "/", strings.NewReader(body))); err == nil {
			t.Fatal("unsafe callback accepted")
		}
	}
}

func TestCallbackOnlyOrderCreditsOnceAndDoesNotExpireLocally(t *testing.T) {
	ctx := context.Background()
	g, _ := NewGateway(testConfig(), payment.MethodWechat)
	mockQuery(g, t, "0", "WX_JSAPI")
	w := wallet.NewMemoryRepository()
	r := payment.NewMemoryRepository(w)
	s, _ := payment.NewService(r, map[payment.PaymentMethod]string{payment.MethodWechat: g.Channel()}, g)
	o, err := s.CreateOrder(ctx, "owner", payment.MethodWechat, 100)
	if err != nil {
		t.Fatal(err)
	}
	local, err := s.QueryOrderStatus(ctx, "owner", o.OrderNo)
	if err != nil || local.Status != payment.StatusPending {
		t.Fatalf("local=%+v err=%v", local, err)
	}
	if err := s.CancelOrder(ctx, "owner", o.OrderNo); err == nil {
		t.Fatal("cancel without remote close succeeded")
	}
	p := callbackValues()
	p["mchOrderNo"] = o.OrderNo
	for i := 0; i < 2; i++ {
		err = s.HandleNotification(ctx, g.Channel(), g.Method(), httptest.NewRequest("POST", "/", strings.NewReader(signedBody(t, p))))
		if err != nil {
			t.Fatal(err)
		}
	}
	funds, err := w.GetOrderFunds(ctx, o.ID)
	if err != nil || funds.Credited != 10000 {
		t.Fatalf("funds=%+v err=%v", funds, err)
	}
}

func TestConfigRejectsUntrustedCashierURLAndMissingSecrets(t *testing.T) {
	for _, mutate := range []func(*Config){
		func(c *Config) { c.CashierURL = "https://evil.test/?token=x" },
		func(c *Config) { c.CashierURL = "http://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=x" },
		func(c *Config) { c.CashierURL += "&amount=1" },
		func(c *Config) { c.MD5Key = "" }, func(c *Config) { c.MchNo = "" }, func(c *Config) { c.AgentNo = "" },
	} {
		c := testConfig()
		mutate(&c)
		if _, err := NewGateway(c, payment.MethodWechat); err == nil {
			t.Fatal("bad config accepted")
		}
	}
}

func TestAggregatedCashierRecordsActualMethodAndCreditsOnce(t *testing.T) {
	for _, actual := range []payment.PaymentMethod{payment.MethodWechat, payment.MethodAlipay} {
		t.Run(string(actual), func(t *testing.T) {
			ctx := context.Background()
			alipay, _ := NewGateway(testConfig(), payment.MethodAlipay)
			wechat, _ := NewGateway(testConfig(), payment.MethodWechat)
			mockQuery(alipay, t, "0", "")
			w := wallet.NewMemoryRepository()
			r := payment.NewMemoryRepository(w)
			s, _ := payment.NewService(r, map[payment.PaymentMethod]string{payment.MethodAlipay: alipay.Channel(), payment.MethodWechat: wechat.Channel()}, alipay, wechat)
			selected, code := payment.MethodAlipay, "WX_JSAPI"
			if actual == payment.MethodAlipay {
				selected, code = payment.MethodWechat, "ALI_QR"
			}
			o, err := s.CreateOrder(ctx, "owner", payment.MethodScan, 100)
			if err != nil {
				t.Fatal(err)
			}
			if o.PaymentMethod != "" {
				t.Fatal("actual method prefilled before payment")
			}
			if methods := s.EnabledMethods(); len(methods) != 1 || methods[0] != payment.MethodScan {
				t.Fatalf("methods=%v", methods)
			}
			if _, err := s.QueryOrderStatus(ctx, "owner", o.OrderNo); err != nil {
				t.Fatal(err)
			}
			p := callbackValues()
			p["mchOrderNo"], p["wayCode"] = o.OrderNo, code
			for i := 0; i < 2; i++ {
				if err := s.HandleNotification(ctx, alipay.Channel(), actual, httptest.NewRequest("POST", "/", strings.NewReader(signedBody(t, p)))); err != nil {
					t.Fatal(err)
				}
			}
			got, _ := r.GetByOrderNo(ctx, o.OrderNo)
			funds, err := w.GetOrderFunds(ctx, o.ID)
			if err != nil || got.PaymentMethod != actual || got.PaymentChannel != alipay.Channel() || got.Status != payment.StatusCredited || funds.Credited != 10000 {
				t.Fatalf("order=%+v funds=%+v err=%v", got, funds, err)
			}
			if selected == payment.MethodAlipay {
				p["wayCode"] = "ALI_QR"
			} else {
				p["wayCode"] = "WX_JSAPI"
			}
			if err := s.HandleNotification(ctx, alipay.Channel(), selected, httptest.NewRequest("POST", "/", strings.NewReader(signedBody(t, p)))); err == nil {
				t.Fatal("conflicting settled method accepted")
			}
		})
	}
}

func TestLocalDeadlineDoesNotExpireUnqueriedCashierOrder(t *testing.T) {
	ctx := context.Background()
	g, _ := NewGateway(testConfig(), payment.MethodWechat)
	mockQuery(g, t, "1", "")
	r := payment.NewMemoryRepository(wallet.NewMemoryRepository())
	o := payment.Order{ID: "order", UserID: "owner", OrderNo: "M0000000000000000001", PaymentChannel: g.Channel(), PaymentMethod: g.Method(), Amount: 100, Status: payment.StatusPending, ExpireAt: time.Now().Add(-time.Hour)}
	if err := r.Create(ctx, o); err != nil {
		t.Fatal(err)
	}
	s, _ := payment.NewService(r, map[payment.PaymentMethod]string{g.Method(): g.Channel()}, g)
	got, err := s.QueryOrderStatus(ctx, "owner", o.OrderNo)
	if err != nil || got.Status != payment.StatusPending {
		t.Fatalf("status=%s err=%v", got.Status, err)
	}
}
