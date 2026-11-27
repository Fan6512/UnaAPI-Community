package gopay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	base "github.com/go-pay/gopay"
	"github.com/go-pay/gopay/alipay"
)

type AlipayConfig struct {
	AppID            string
	PrivateKey       string
	AlipayPublicKey  string
	AppCert          string
	AlipayRootCert   string
	AlipayPublicCert string
	IsProd           bool
	NotifyURL        string
	Subject          string
}
type AlipayGateway struct {
	client          *alipay.Client
	config          AlipayConfig
	certificateMode bool
}

func NewAlipayGateway(cfg AlipayConfig) (*AlipayGateway, error) {
	cfg.AppID = strings.TrimSpace(cfg.AppID)
	cfg.PrivateKey = strings.TrimSpace(cfg.PrivateKey)
	cfg.NotifyURL = strings.TrimSpace(cfg.NotifyURL)
	if cfg.AppID == "" || cfg.PrivateKey == "" || cfg.NotifyURL == "" {
		return nil, payment.ErrValidation
	}
	client, err := alipay.NewClient(cfg.AppID, cfg.PrivateKey, cfg.IsProd)
	if err != nil {
		return nil, fmt.Errorf("create alipay client: %w", err)
	}
	client.SetCharset(alipay.UTF8).SetSignType(alipay.RSA2).SetNotifyUrl(cfg.NotifyURL)
	certMode := cfg.AppCert != "" || cfg.AlipayRootCert != "" || cfg.AlipayPublicCert != ""
	if certMode {
		if cfg.AppCert == "" || cfg.AlipayRootCert == "" || cfg.AlipayPublicCert == "" {
			return nil, fmt.Errorf("alipay certificate configuration must be complete: %w", payment.ErrValidation)
		}
		if err := client.SetCertSnByContent([]byte(cfg.AppCert), []byte(cfg.AlipayRootCert), []byte(cfg.AlipayPublicCert)); err != nil {
			return nil, fmt.Errorf("configure alipay certificates: %w", err)
		}
		client.AutoVerifySign([]byte(cfg.AlipayPublicCert))
	} else {
		if strings.TrimSpace(cfg.AlipayPublicKey) == "" {
			return nil, fmt.Errorf("alipay public key is required: %w", payment.ErrValidation)
		}
		client.AutoVerifySign([]byte(cfg.AlipayPublicKey))
	}
	if cfg.Subject == "" {
		cfg.Subject = "UnaAPI 余额充值"
	}
	return &AlipayGateway{client: client, config: cfg, certificateMode: certMode}, nil
}
func (g *AlipayGateway) Channel() string               { return payment.ChannelAlipayMain }
func (g *AlipayGateway) Method() payment.PaymentMethod { return payment.MethodAlipay }
func (g *AlipayGateway) CreatePayment(ctx context.Context, o payment.Order) (payment.PaymentIntent, error) {
	bm := base.BodyMap{"out_trade_no": o.OrderNo, "total_amount": formatCents(o.Amount), "subject": g.config.Subject, "notify_url": g.config.NotifyURL, "timeout_express": fmt.Sprintf("%dm", int(o.ExpireAt.Sub(o.CreatedAt).Minutes()))}
	rsp, err := g.client.TradePrecreate(ctx, bm)
	if err != nil {
		return payment.PaymentIntent{}, fmt.Errorf("alipay trade precreate: %w", err)
	}
	if rsp == nil || rsp.Response == nil {
		return payment.PaymentIntent{}, payment.ErrGatewayUnavailable
	}
	if rsp.Response.Code != "10000" || rsp.Response.QrCode == "" {
		return payment.PaymentIntent{}, fmt.Errorf("alipay trade precreate rejected: code=%s sub_code=%s msg=%s", rsp.Response.Code, rsp.Response.SubCode, rsp.Response.Msg)
	}
	return payment.PaymentIntent{PaymentURL: rsp.Response.QrCode}, nil
}
func (g *AlipayGateway) VerifyNotification(_ context.Context, req *http.Request) (payment.PaymentNotification, error) {
	bm, err := alipay.ParseNotifyToBodyMap(req)
	if err != nil {
		return payment.PaymentNotification{}, fmt.Errorf("parse alipay notification: %w", err)
	}
	var ok bool
	if g.certificateMode {
		ok, err = alipay.VerifySignWithCert([]byte(g.config.AlipayPublicCert), bm)
	} else {
		ok, err = alipay.VerifySign(g.config.AlipayPublicKey, bm)
	}
	if err != nil {
		return payment.PaymentNotification{}, fmt.Errorf("verify alipay notification: %w", err)
	}
	if !ok {
		return payment.PaymentNotification{}, payment.ErrInvalidSignature
	}
	if bm.GetString("app_id") != g.config.AppID {
		return payment.PaymentNotification{}, payment.ErrMethodMismatch
	}
	status := bm.GetString("trade_status")
	if status != "TRADE_SUCCESS" && status != "TRADE_FINISHED" {
		return payment.PaymentNotification{}, payment.ErrInvalidStatus
	}
	amount, err := parseCents(bm.GetString("total_amount"))
	if err != nil {
		return payment.PaymentNotification{}, err
	}
	loc, _ := time.LoadLocation("Asia/Shanghai")
	paidAt, err := time.ParseInLocation("2006-01-02 15:04:05", bm.GetString("gmt_payment"), loc)
	if err != nil {
		return payment.PaymentNotification{}, fmt.Errorf("parse alipay payment time: %w", err)
	}
	raw, _ := json.Marshal(bm)
	return payment.PaymentNotification{OrderNo: bm.GetString("out_trade_no"), TransactionID: bm.GetString("trade_no"), Amount: amount, PaidAt: paidAt.UTC(), RawData: string(raw)}, nil
}
func (g *AlipayGateway) QueryOrder(ctx context.Context, orderNo string) (payment.GatewayOrder, error) {
	rsp, err := g.client.TradeQuery(ctx, base.BodyMap{"out_trade_no": orderNo})
	if err != nil {
		return payment.GatewayOrder{}, fmt.Errorf("alipay trade query: %w", err)
	}
	if rsp == nil || rsp.Response == nil {
		return payment.GatewayOrder{}, payment.ErrGatewayUnavailable
	}
	if rsp.Response.Code != "10000" {
		if rsp.Response.SubCode == "ACQ.TRADE_NOT_EXIST" {
			return payment.GatewayOrder{State: payment.GatewayStatePending}, nil
		}
		return payment.GatewayOrder{}, fmt.Errorf("alipay trade query rejected: code=%s sub_code=%s", rsp.Response.Code, rsp.Response.SubCode)
	}
	switch rsp.Response.TradeStatus {
	case "WAIT_BUYER_PAY":
		return payment.GatewayOrder{State: payment.GatewayStatePending}, nil
	case "TRADE_CLOSED":
		return payment.GatewayOrder{State: payment.GatewayStateClosed}, nil
	case "TRADE_SUCCESS", "TRADE_FINISHED":
		amount, err := parseCents(rsp.Response.TotalAmount)
		if err != nil {
			return payment.GatewayOrder{}, err
		}
		loc, _ := time.LoadLocation("Asia/Shanghai")
		paidAt, err := time.ParseInLocation("2006-01-02 15:04:05", rsp.Response.SendPayDate, loc)
		if err != nil {
			return payment.GatewayOrder{}, fmt.Errorf("parse alipay query payment time: %w", err)
		}
		raw, _ := json.Marshal(rsp.Response)
		return payment.GatewayOrder{State: payment.GatewayStatePaid, TransactionID: rsp.Response.TradeNo, Amount: amount, PaidAt: paidAt.UTC(), RawData: string(raw)}, nil
	default:
		return payment.GatewayOrder{}, payment.ErrGatewayUnavailable
	}
}
func (g *AlipayGateway) CloseOrder(ctx context.Context, orderNo string) error {
	rsp, err := g.client.TradeClose(ctx, base.BodyMap{"out_trade_no": orderNo})
	if err != nil {
		return fmt.Errorf("alipay trade close: %w", err)
	}
	if rsp == nil || rsp.Response == nil {
		return payment.ErrGatewayUnavailable
	}
	if rsp.Response.Code != "10000" && rsp.Response.SubCode != "ACQ.TRADE_NOT_EXIST" {
		return fmt.Errorf("alipay trade close rejected: code=%s sub_code=%s", rsp.Response.Code, rsp.Response.SubCode)
	}
	return nil
}
func formatCents(cents int64) string { return fmt.Sprintf("%d.%02d", cents/100, cents%100) }
func parseCents(value string) (int64, error) {
	value = strings.TrimSpace(value)
	parts := strings.Split(value, ".")
	if len(parts) > 2 || parts[0] == "" {
		return 0, payment.ErrValidation
	}
	var whole, frac int64
	for _, ch := range parts[0] {
		if ch < '0' || ch > '9' {
			return 0, payment.ErrValidation
		}
		whole = whole*10 + int64(ch-'0')
	}
	if len(parts) == 2 {
		if len(parts[1]) == 0 || len(parts[1]) > 2 {
			return 0, payment.ErrValidation
		}
		for _, ch := range parts[1] {
			if ch < '0' || ch > '9' {
				return 0, payment.ErrValidation
			}
			frac = frac*10 + int64(ch-'0')
		}
		if len(parts[1]) == 1 {
			frac *= 10
		}
	}
	if whole > (payment.MaxOrderAmountCents-frac)/100 {
		return 0, payment.ErrValidation
	}
	return whole*100 + frac, nil
}
