package youqian

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type queryTransport func(*http.Request) (*http.Response, error)

func (f queryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func queryBody(t *testing.T, data map[string]string) string {
	t.Helper()
	sign, err := SignMD5(data, testConfig().MD5Key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"code": 0, "msg": "SUCCESS", "data": data, "sign": sign})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func mockQuery(g *Gateway, t *testing.T, state, way string) {
	g.client = &http.Client{Transport: queryTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		p, err := callbackParams(raw)
		if err != nil || VerifyMD5(p, testConfig().MD5Key) != nil {
			t.Error("invalid query request signature")
		}
		data := callbackValues()
		delete(data, "agentNo")
		data["mchOrderNo"], data["state"], data["wayCode"] = p["mchOrderNo"], state, way
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(queryBody(t, data)))}, nil
	})}
}

func TestQueryRequestAndAuthenticatedResponse(t *testing.T) {
	g, _ := NewGateway(testConfig(), payment.MethodAlipay)
	g.client.Transport = queryTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != queryURL || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Fatal("incorrect query destination")
		}
		raw, _ := io.ReadAll(r.Body)
		p, err := callbackParams(raw)
		if err != nil || VerifyMD5(p, testConfig().MD5Key) != nil || len(p) != 6 {
			t.Fatal("incorrect query signing fields")
		}
		var wire map[string]json.RawMessage
		if json.Unmarshal(raw, &wire) != nil || len(wire["reqTime"]) != 13 || wire["reqTime"][0] == '"' {
			t.Fatal("reqTime is not numeric Unix milliseconds")
		}
		data := callbackValues()
		delete(data, "agentNo")
		data["errCode"], data["errMsg"] = "", ""
		body := queryBody(t, data)
		body = strings.Replace(body, `"amount":"100"`, `"amount":100`, 1)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	got, err := g.QueryOrder(context.Background(), "M0000000000000000001")
	if err != nil || got.State != payment.GatewayStatePaid || got.Amount != 100 || got.PaymentMethod != payment.MethodWechat || got.TransactionID != "test-tx" || got.PaidAt.Hour() != 9 {
		t.Fatalf("result=%+v err=%v", got, err)
	}
}

func TestQueryRejectsUntrustedResults(t *testing.T) {
	for _, field := range []string{"mchNo", "mchOrderNo", "agentNo", "state", "wayCode", "payOrderId", "amount", "successTime"} {
		t.Run(field, func(t *testing.T) {
			g, _ := NewGateway(testConfig(), payment.MethodWechat)
			data := callbackValues()
			data[field] = "wrong"
			if field == "payOrderId" {
				data[field] = ""
			}
			g.client.Transport = queryTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(queryBody(t, data)))}, nil
			})
			if _, err := g.QueryOrder(context.Background(), "M0000000000000000001"); err == nil {
				t.Fatal("invalid query result accepted")
			}
		})
	}
	valid := queryBody(t, callbackValues())
	for _, raw := range []string{
		strings.Replace(valid, `"amount":"100"`, `"amount":"101"`, 1),
		strings.Replace(valid, `"code":0`, `"code":0,"code":0`, 1),
		strings.Replace(valid, `"amount":"100"`, `"amount":"100","amount":"100"`, 1),
		strings.Replace(valid, `"code":0`, `"code":200`, 1),
		strings.Replace(valid, `"amount":"100"`, `"amount":{}`, 1),
		valid + `{}`, `{"code":0,"data":null,"sign":null}`, strings.Repeat("x", (1<<20)+1),
	} {
		g, _ := NewGateway(testConfig(), payment.MethodWechat)
		g.client.Transport = queryTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
		})
		if _, err := g.QueryOrder(context.Background(), "M0000000000000000001"); err == nil {
			t.Fatal("unsafe query response accepted")
		}
	}
}

func TestQueryTimeoutAndRedirect(t *testing.T) {
	g, _ := NewGateway(testConfig(), payment.MethodWechat)
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	g.client.Transport = queryTransport(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() })
	if _, err := g.QueryOrder(ctx, "M0000000000000000001"); !errors.Is(err, payment.ErrGatewayUnavailable) {
		t.Fatal(err)
	}
	g.client.Transport = queryTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://other.test"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if _, err := g.QueryOrder(context.Background(), "M0000000000000000001"); !errors.Is(err, payment.ErrGatewayUnavailable) {
		t.Fatal(err)
	}
}

func TestQueryAndCallbackCreditUnifiedScanOnce(t *testing.T) {
	for _, way := range []string{"WX_JSAPI", "ALI_QR"} {
		t.Run(way, func(t *testing.T) {
			ctx := context.Background()
			a, _ := NewGateway(testConfig(), payment.MethodAlipay)
			w, _ := NewGateway(testConfig(), payment.MethodWechat)
			mockQuery(a, t, "2", way)
			mockQuery(w, t, "2", way)
			walletRepo := wallet.NewMemoryRepository()
			repo := payment.NewMemoryRepository(walletRepo)
			s, _ := payment.NewService(repo, map[payment.PaymentMethod]string{payment.MethodAlipay: a.Channel(), payment.MethodWechat: w.Channel()}, a, w)
			o, err := s.CreateOrder(ctx, "owner", payment.MethodScan, 100)
			if err != nil {
				t.Fatal(err)
			}
			p := callbackValues()
			p["mchOrderNo"], p["wayCode"] = o.OrderNo, way
			body := signedBody(t, p)
			var wg sync.WaitGroup
			for i := 0; i < 20; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					var err error
					if i%2 == 0 {
						_, err = s.QueryOrderStatus(ctx, "owner", o.OrderNo)
					} else {
						req, _ := http.NewRequest("POST", "https://test.invalid", strings.NewReader(body))
						err = s.HandleNotification(ctx, a.Channel(), MethodForWayCode(way), req)
					}
					if err != nil {
						t.Error(err)
					}
				}(i)
			}
			wg.Wait()
			got, _ := repo.GetByOrderNo(ctx, o.OrderNo)
			funds, err := walletRepo.GetOrderFunds(ctx, o.ID)
			if err != nil || got.Status != payment.StatusCredited || got.PaymentMethod != MethodForWayCode(way) || funds.Credited != 10000 {
				t.Fatalf("order=%+v funds=%+v err=%v", got, funds, err)
			}
		})
	}
}

func TestHistoricalNullMethodPendingQueryPreservesOrder(t *testing.T) {
	for _, state := range []string{"0", "1"} {
		t.Run(state, func(t *testing.T) {
			g, _ := NewGateway(testConfig(), payment.MethodAlipay)
			mockQuery(g, t, state, "")
			calls := 0
			transport := g.client.Transport
			g.client.Transport = queryTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				return transport.RoundTrip(r)
			})
			ctx := context.Background()
			repo := payment.NewMemoryRepository(wallet.NewMemoryRepository())
			at := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
			order := payment.Order{ID: "synthetic", UserID: "owner", OrderNo: "M0000000000000000001", PaymentChannel: payment.ChannelYouqianMain, Amount: 100, Status: payment.StatusPending, CreatedAt: at, UpdatedAt: at, ExpireAt: at.Add(time.Minute)}
			if err := repo.Create(ctx, order); err != nil {
				t.Fatal(err)
			}
			svc, _ := payment.NewService(repo, map[payment.PaymentMethod]string{g.Method(): g.Channel()}, g)
			if _, err := svc.QueryOrderStatus(ctx, "other-user", order.OrderNo); !errors.Is(err, payment.ErrForbidden) || calls != 0 {
				t.Fatal("foreign query was not rejected before contacting provider")
			}
			got, err := svc.QueryOrderStatus(ctx, "owner", order.OrderNo)
			if err != nil || calls != 1 || got.Status != payment.StatusPending || got.PaymentMethod != "" || !got.UpdatedAt.Equal(at) || got.TransactionID != nil || got.CreditedAt != nil {
				t.Fatalf("historical pending order changed: %+v, err=%v calls=%d", got, err, calls)
			}
		})
	}
}

func TestQueryCannotCreditWrongAmount(t *testing.T) {
	g, _ := NewGateway(testConfig(), payment.MethodWechat)
	mockQuery(g, t, "2", "WX_JSAPI")
	repo := payment.NewMemoryRepository(wallet.NewMemoryRepository())
	s, _ := payment.NewService(repo, map[payment.PaymentMethod]string{g.Method(): g.Channel()}, g)
	o, err := s.CreateOrder(context.Background(), "owner", g.Method(), 200)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.QueryOrderStatus(context.Background(), "owner", o.OrderNo); !errors.Is(err, payment.ErrAmountMismatch) {
		t.Fatal(err)
	}
	got, _ := repo.GetByOrderNo(context.Background(), o.OrderNo)
	if got.Status != payment.StatusPending {
		t.Fatal("invalid result changed order")
	}
}
