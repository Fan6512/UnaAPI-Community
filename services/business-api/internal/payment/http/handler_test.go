package paymenthttp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/gin-gonic/gin"
)

type fakeService struct {
	createdUser     string
	readUser        string
	readErr         error
	readPage        *payment.RechargeRecordPage
	callbackHeader  string
	callbackBody    string
	callbackChannel string
	callbackMethod  payment.PaymentMethod
	callbackErr     error
}

func TestCallbackFailureDiagnosticsAreSafeAndSpecific(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{payment.ErrInvalidSignature, "PAYMENT_CALLBACK_SIGNATURE_INVALID"},
		{payment.ErrOrderNotFound, "PAYMENT_CALLBACK_ORDER_NOT_FOUND"},
		{payment.ErrAmountMismatch, "PAYMENT_CALLBACK_AMOUNT_MISMATCH"},
		{payment.ErrMethodMismatch, "PAYMENT_CALLBACK_METHOD_MISMATCH"},
		{payment.ErrChannelMismatch, "PAYMENT_CALLBACK_CHANNEL_MISMATCH"},
		{payment.ErrValidation, "PAYMENT_CALLBACK_VALIDATION_FAILED"},
		{payment.ErrInvalidStatus, "PAYMENT_CALLBACK_STATUS_CONFLICT"},
		{errors.New("private db or provider secret"), "PAYMENT_CALLBACK_PROCESSING_FAILED"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			var code string
			router := gin.New()
			router.Use(func(c *gin.Context) { c.Next(); code = c.GetString("business_code") })
			NewHandler(&fakeService{callbackErr: fmt.Errorf("private detail: %w", tc.err)}).RegisterCallbackRoutes(router.Group("/callbacks"))
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest("POST", "/callbacks/youqian", strings.NewReader(`{"wayCode":"ALI_QR"}`)))
			if code != tc.code || w.Code != 400 || w.Body.String() != "FAIL" {
				t.Fatalf("code=%s status=%d body=%s", code, w.Code, w.Body.String())
			}
		})
	}
}

func (f *fakeService) EnabledMethods() []payment.PaymentMethod {
	return []payment.PaymentMethod{payment.MethodAlipay, payment.MethodWechat}
}
func (f *fakeService) ListRechargeRecords(_ context.Context, userID, _ string, _ int) (payment.RechargeRecordPage, error) {
	f.readUser = userID
	if f.readErr != nil {
		return payment.RechargeRecordPage{}, f.readErr
	}
	if f.readPage != nil {
		return *f.readPage, nil
	}
	return payment.RechargeRecordPage{Records: []payment.RechargeRecord{{OrderID: "hidden-order", Source: "recharge", Amount: 123400, CreditedAt: time.Date(2026, 9, 20, 1, 2, 3, 0, time.UTC)}}}, nil
}
func (f *fakeService) CreateOrder(_ context.Context, user string, method payment.PaymentMethod, amount int64) (payment.Order, error) {
	f.createdUser = user
	return payment.Order{UserID: user, PaymentMethod: method, Amount: amount}, nil
}
func (f *fakeService) QueryOrderStatus(context.Context, string, string) (payment.Order, error) {
	return payment.Order{}, nil
}
func (f *fakeService) ListOrders(context.Context, string, int, int) ([]payment.Order, int, error) {
	return nil, 0, nil
}
func (f *fakeService) CancelOrder(context.Context, string, string) error { return nil }
func (f *fakeService) HandleNotification(_ context.Context, channel string, method payment.PaymentMethod, r *http.Request) error {
	f.callbackChannel = channel
	f.callbackMethod = method
	f.callbackHeader = r.Header.Get("Wechatpay-Signature")
	raw, _ := io.ReadAll(r.Body)
	f.callbackBody = string(raw)
	return f.callbackErr
}

func TestSharedYouqianCallbackPreservesBodyAndRoutesWayCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		body   string
		method payment.PaymentMethod
		status int
	}{
		{`{"wayCode":"WX_JSAPI","amount":1}`, payment.MethodWechat, http.StatusOK},
		{`{"wayCode":"ALI_QR","amount":1}`, payment.MethodAlipay, http.StatusOK},
		{`{"wayCode":"unknown"}`, "", http.StatusBadRequest},
	} {
		svc := &fakeService{}
		router := gin.New()
		NewHandler(svc).RegisterCallbackRoutes(router.Group("/callbacks"))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/callbacks/youqian", strings.NewReader(tc.body)))
		if w.Code != tc.status || svc.callbackMethod != tc.method {
			t.Fatalf("status=%d method=%s", w.Code, svc.callbackMethod)
		}
		if tc.status == http.StatusOK && (svc.callbackBody != tc.body || w.Body.String() != "SUCCESS") {
			t.Fatal("raw body or acknowledgment changed")
		}
	}
}

func TestCallbackChannelsAndYouqianAcknowledgment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct{ path, channel, ack string }{
		{"/alipay", payment.ChannelAlipayMain, "success"},
		{"/wechat", payment.ChannelWechatMain, `{"code":"SUCCESS","message":"成功"}`},
		{"/youqian/alipay", payment.ChannelYouqianMain, "SUCCESS"},
		{"/youqian/wechat", payment.ChannelYouqianMain, "SUCCESS"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			svc := &fakeService{}
			router := gin.New()
			NewHandler(svc).RegisterCallbackRoutes(router.Group("/callbacks"))
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/callbacks"+tc.path, nil))
			if response.Code != http.StatusOK || response.Body.String() != tc.ack || svc.callbackChannel != tc.channel {
				t.Fatalf("status=%d body=%q channel=%s", response.Code, response.Body.String(), svc.callbackChannel)
			}
			if tc.channel == payment.ChannelYouqianMain {
				svc.callbackErr = errors.New("commit failed; provider secret")
				response = httptest.NewRecorder()
				router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/callbacks"+tc.path, nil))
				if response.Code == http.StatusOK || response.Body.String() != "FAIL" {
					t.Fatalf("failure ack=%q status=%d", response.Body.String(), response.Code)
				}
			}
		})
	}
}
func TestCreateOrderUsesAuthenticatedUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &fakeService{}
	router := gin.New()
	middleware := func(c *gin.Context) { c.Set("auth_user", auth.User{ID: "owner"}); c.Next() }
	NewHandler(svc).RegisterRoutes(router.Group("/api/v1/payments"), middleware)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/payments/orders", strings.NewReader(`{"payment_method":"alipay","amount":100,"user_id":"attacker"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if svc.createdUser != "owner" {
		t.Fatalf("created user=%q", svc.createdUser)
	}
}
func TestRechargeRecordsUseAuthenticatedUserAndHideOrderFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	at := time.Date(2026, 9, 20, 1, 2, 3, 0, time.UTC)
	svc := &fakeService{readPage: &payment.RechargeRecordPage{Records: []payment.RechargeRecord{
		{OrderID: "hidden-order", Source: "recharge", Amount: 123400, CreditedAt: at},
		{OrderID: "hidden-code-order", Source: "recharge_code", Amount: 12500, CreditedAt: at},
	}}}
	router := gin.New()
	middleware := func(c *gin.Context) { c.Set("auth_user", auth.User{ID: "owner"}); c.Next() }
	NewHandler(svc).RegisterRoutes(router.Group("/api/v1/payments"), middleware)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/payments/recharge-records?user_id=attacker", nil))
	if response.Code != http.StatusOK || svc.readUser != "owner" {
		t.Fatalf("status=%d user=%q body=%s", response.Code, svc.readUser, response.Body.String())
	}
	body := response.Body.String()
	if !strings.Contains(body, `"amount":"12.3400"`) || !strings.Contains(body, `"amount":"1.2500"`) || !strings.Contains(body, `"credited_at"`) || !strings.Contains(body, `"source":"recharge"`) || !strings.Contains(body, `"source":"recharge_code"`) {
		t.Fatalf("unexpected public projection: %s", body)
	}
	for _, private := range []string{"hidden-order", "hidden-code-order", "user_id", "payer", "payment_method", "transaction_id", "callback_data", "recharge_code_id", "public_token_hash"} {
		if strings.Contains(body, private) {
			t.Fatalf("public projection leaked %s: %s", private, body)
		}
	}
}

func TestRechargeRecordsAuthValidationEmptyAndErrorContracts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := map[string]struct {
		svc        *fakeService
		middleware gin.HandlerFunc
		path       string
		status     int
		code       string
	}{
		"unauthenticated": {&fakeService{}, func(c *gin.Context) { c.Next() }, "/api/v1/payments/recharge-records", http.StatusUnauthorized, "INVALID_TOKEN"},
		"invalid limit":   {&fakeService{}, func(c *gin.Context) { c.Set("auth_user", auth.User{ID: "owner"}); c.Next() }, "/api/v1/payments/recharge-records?limit=nope", http.StatusBadRequest, "VALIDATION_ERROR"},
		"invalid cursor":  {&fakeService{readErr: payment.ErrInvalidCursor}, func(c *gin.Context) { c.Set("auth_user", auth.User{ID: "owner"}); c.Next() }, "/api/v1/payments/recharge-records?cursor=bad", http.StatusBadRequest, "INVALID_CURSOR"},
		"empty":           {&fakeService{readPage: &payment.RechargeRecordPage{Records: []payment.RechargeRecord{}}}, func(c *gin.Context) { c.Set("auth_user", auth.User{ID: "owner"}); c.Next() }, "/api/v1/payments/recharge-records", http.StatusOK, `"records":[]`},
		"storage error":   {&fakeService{readErr: errors.New("sql secret")}, func(c *gin.Context) { c.Set("auth_user", auth.User{ID: "owner"}); c.Next() }, "/api/v1/payments/recharge-records", http.StatusInternalServerError, "INTERNAL_ERROR"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			router := gin.New()
			NewHandler(test.svc).RegisterRoutes(router.Group("/api/v1/payments"), test.middleware)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.path, nil))
			if response.Code != test.status || !strings.Contains(response.Body.String(), test.code) || strings.Contains(response.Body.String(), "sql secret") {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
		})
	}
}
func TestWechatCallbackPreservesRawRequestAndHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &fakeService{}
	router := gin.New()
	NewHandler(svc).RegisterCallbackRoutes(router.Group("/api/v1/payment-callbacks"))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/payment-callbacks/wechat", strings.NewReader(`{"resource":{"ciphertext":"x"}}`))
	req.Header.Set("Wechatpay-Signature", "signature")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if svc.callbackHeader != "signature" || svc.callbackBody == "" {
		t.Fatalf("header=%q body=%q", svc.callbackHeader, svc.callbackBody)
	}
}
