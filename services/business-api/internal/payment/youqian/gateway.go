package youqian

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
)

type Config struct {
	CashierURL string
	MD5Key     string
	AgentNo    string
	MchNo      string
}

type Gateway struct {
	config Config
	method payment.PaymentMethod
	client *http.Client
}

func NewGateway(config Config, method payment.PaymentMethod) (*Gateway, error) {
	u, err := url.Parse(config.CashierURL)
	if err != nil || u.Scheme != "https" || u.Host != "cashier.cardinfo.com.cn" || u.Path != "/cashier/pages/hub/default/" || u.User != nil || u.Fragment != "" {
		return nil, payment.ErrValidation
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != 1 || len(q["token"]) != 1 || strings.TrimSpace(q.Get("token")) == "" || strings.TrimSpace(config.MD5Key) == "" || strings.TrimSpace(config.AgentNo) == "" || strings.TrimSpace(config.MchNo) == "" {
		return nil, payment.ErrValidation
	}
	if method != payment.MethodAlipay && method != payment.MethodWechat {
		return nil, payment.ErrUnsupportedMethod
	}
	return &Gateway{config: config, method: method, client: newQueryClient()}, nil
}

func (g *Gateway) Channel() string               { return payment.ChannelYouqianMain }
func (g *Gateway) Method() payment.PaymentMethod { return g.method }

func (g *Gateway) CreatePayment(_ context.Context, order payment.Order) (payment.PaymentIntent, error) {
	if order.PaymentChannel != g.Channel() || (order.PaymentMethod != "" && order.PaymentMethod != g.method) || order.OrderNo == "" || order.Amount < payment.MinOrderAmountCents || order.Amount > payment.MaxOrderAmountCents {
		return payment.PaymentIntent{}, payment.ErrValidation
	}
	u, _ := url.Parse(g.config.CashierURL)
	q := u.Query()
	q.Set("amount", fmt.Sprintf("%d.%02d", order.Amount/100, order.Amount%100))
	q.Set("mchOrderNo", order.OrderNo)
	u.RawQuery = q.Encode()
	return payment.PaymentIntent{PaymentURL: u.String()}, nil
}

func (g *Gateway) VerifyNotification(_ context.Context, req *http.Request) (payment.PaymentNotification, error) {
	if req == nil || req.Body == nil {
		return payment.PaymentNotification{}, payment.ErrValidation
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return payment.PaymentNotification{}, payment.ErrValidation
	}
	params, err := callbackParams(raw)
	if err != nil {
		return payment.PaymentNotification{}, err
	}
	if VerifyMD5(params, g.config.MD5Key) != nil {
		return payment.PaymentNotification{}, payment.ErrInvalidSignature
	}
	if params["agentNo"] != g.config.AgentNo || params["mchNo"] != g.config.MchNo || params["state"] != "2" || strings.TrimSpace(params["payOrderId"]) == "" || strings.TrimSpace(params["mchOrderNo"]) == "" {
		return payment.PaymentNotification{}, payment.ErrValidation
	}
	method := MethodForWayCode(params["wayCode"])
	if method != g.method {
		return payment.PaymentNotification{}, payment.ErrMethodMismatch
	}
	amount, err := callbackAmountCents(params["amount"])
	if err != nil {
		return payment.PaymentNotification{}, err
	}
	// 回调金额为整数分；只有收银台链接使用元，成功时间为北京时间。
	paidAt, err := time.ParseInLocation("2006-01-02 15:04:05", params["successTime"], time.FixedZone("Asia/Shanghai", 8*60*60))
	if err != nil {
		return payment.PaymentNotification{}, payment.ErrValidation
	}
	return payment.PaymentNotification{OrderNo: params["mchOrderNo"], TransactionID: params["payOrderId"], Amount: amount, PaidAt: paidAt.UTC(), RawData: string(raw)}, nil
}

func MethodForWayCode(code string) payment.PaymentMethod {
	switch code {
	case "ALI_QR", "ALI_JSAPI", "ALI_BAR", "ALI_LITE":
		return payment.MethodAlipay
	case "WX_BAR", "WX_JSAPI", "WX_LITE":
		return payment.MethodWechat
	default:
		return ""
	}
}

// shortcut: 服务商尚未提供关单合同，不根据本地时限推断远端失效。
func (g *Gateway) CloseOrder(context.Context, string) error { return payment.ErrGatewayUnavailable }

func callbackAmountCents(value string) (int64, error) {
	if len(value) == 0 || len(value) > 10 {
		return 0, payment.ErrValidation
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return 0, payment.ErrValidation
		}
	}
	amount, err := strconv.ParseInt(value, 10, 64)
	if err != nil || amount <= 0 || amount > payment.MaxOrderAmountCents {
		return 0, payment.ErrValidation
	}
	return amount, nil
}

func callbackParams(raw []byte) (map[string]string, error) {
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return nil, payment.ErrValidation
	}
	params := make(map[string]string)
	for d.More() {
		name, err := d.Token()
		if err != nil {
			return nil, payment.ErrValidation
		}
		key, ok := name.(string)
		if !ok {
			return nil, payment.ErrValidation
		}
		if _, exists := params[key]; exists {
			return nil, payment.ErrValidation
		}
		var value any
		if err = d.Decode(&value); err != nil {
			return nil, payment.ErrValidation
		}
		switch v := value.(type) {
		case string:
			params[key] = v
		case json.Number:
			params[key] = v.String()
		case nil:
			params[key] = ""
		default:
			return nil, payment.ErrValidation
		}
	}
	if _, err = d.Token(); err != nil {
		return nil, payment.ErrValidation
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, payment.ErrValidation
	}
	return params, nil
}
