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
	wechat "github.com/go-pay/gopay/wechat/v3"
)

type WechatConfig struct {
	AppID       string
	MchID       string
	SerialNo    string
	APIv3Key    string
	PrivateKey  string
	NotifyURL   string
	Description string
}
type WechatGateway struct {
	client *wechat.ClientV3
	config WechatConfig
}

func NewWechatGateway(cfg WechatConfig) (*WechatGateway, error) {
	cfg.AppID = strings.TrimSpace(cfg.AppID)
	cfg.MchID = strings.TrimSpace(cfg.MchID)
	cfg.SerialNo = strings.TrimSpace(cfg.SerialNo)
	cfg.APIv3Key = strings.TrimSpace(cfg.APIv3Key)
	cfg.PrivateKey = strings.TrimSpace(cfg.PrivateKey)
	cfg.NotifyURL = strings.TrimSpace(cfg.NotifyURL)
	if cfg.AppID == "" || cfg.MchID == "" || cfg.SerialNo == "" || len(cfg.APIv3Key) != 32 || cfg.PrivateKey == "" || cfg.NotifyURL == "" {
		return nil, payment.ErrValidation
	}
	client, err := wechat.NewClientV3(cfg.MchID, cfg.SerialNo, cfg.APIv3Key, cfg.PrivateKey)
	if err != nil {
		return nil, fmt.Errorf("create wechat pay client: %w", err)
	}
	if err := client.AutoVerifySign(); err != nil {
		return nil, fmt.Errorf("load wechat platform certificates: %w", err)
	}
	if cfg.Description == "" {
		cfg.Description = "UnaAPI 余额充值"
	}
	return &WechatGateway{client: client, config: cfg}, nil
}
func (g *WechatGateway) Channel() string               { return payment.ChannelWechatMain }
func (g *WechatGateway) Method() payment.PaymentMethod { return payment.MethodWechat }
func (g *WechatGateway) CreatePayment(ctx context.Context, o payment.Order) (payment.PaymentIntent, error) {
	bm := base.BodyMap{"appid": g.config.AppID, "mchid": g.config.MchID, "description": g.config.Description, "out_trade_no": o.OrderNo, "notify_url": g.config.NotifyURL, "time_expire": o.ExpireAt.Format(time.RFC3339), "amount": base.BodyMap{"total": o.Amount, "currency": "CNY"}}
	rsp, err := g.client.V3TransactionNative(ctx, bm)
	if err != nil {
		return payment.PaymentIntent{}, fmt.Errorf("wechat native payment: %w", err)
	}
	if rsp == nil || rsp.Code != wechat.Success || rsp.Response == nil || rsp.Response.CodeUrl == "" {
		if rsp != nil {
			return payment.PaymentIntent{}, fmt.Errorf("wechat native payment rejected: http=%d code=%s message=%s", rsp.Code, rsp.ErrResponse.Code, rsp.ErrResponse.Message)
		}
		return payment.PaymentIntent{}, payment.ErrGatewayUnavailable
	}
	return payment.PaymentIntent{PaymentURL: rsp.Response.CodeUrl}, nil
}
func (g *WechatGateway) VerifyNotification(_ context.Context, req *http.Request) (payment.PaymentNotification, error) {
	notify, err := wechat.V3ParseNotify(req)
	if err != nil {
		return payment.PaymentNotification{}, fmt.Errorf("parse wechat notification: %w", err)
	}
	if err := notify.VerifySignByPKMap(g.client.WxPublicKeyMap()); err != nil {
		return payment.PaymentNotification{}, fmt.Errorf("%w: %v", payment.ErrInvalidSignature, err)
	}
	result, err := notify.DecryptPayCipherText(g.config.APIv3Key)
	if err != nil {
		return payment.PaymentNotification{}, fmt.Errorf("decrypt wechat notification: %w", err)
	}
	if result.Appid != g.config.AppID || result.Mchid != g.config.MchID {
		return payment.PaymentNotification{}, payment.ErrMethodMismatch
	}
	if result.TradeState != "SUCCESS" || result.Amount == nil {
		return payment.PaymentNotification{}, payment.ErrInvalidStatus
	}
	paidAt, err := time.Parse(time.RFC3339, result.SuccessTime)
	if err != nil {
		return payment.PaymentNotification{}, fmt.Errorf("parse wechat payment time: %w", err)
	}
	raw, _ := json.Marshal(result)
	return payment.PaymentNotification{OrderNo: result.OutTradeNo, TransactionID: result.TransactionId, Amount: int64(result.Amount.Total), PaidAt: paidAt.UTC(), RawData: string(raw)}, nil
}
func (g *WechatGateway) QueryOrder(ctx context.Context, orderNo string) (payment.GatewayOrder, error) {
	rsp, err := g.client.V3TransactionQueryOrder(ctx, wechat.OutTradeNo, orderNo)
	if err != nil {
		return payment.GatewayOrder{}, fmt.Errorf("wechat query order: %w", err)
	}
	if rsp == nil {
		return payment.GatewayOrder{}, payment.ErrGatewayUnavailable
	}
	if rsp.Code == http.StatusNotFound {
		return payment.GatewayOrder{State: payment.GatewayStatePending}, nil
	}
	if rsp.Code != wechat.Success || rsp.Response == nil {
		return payment.GatewayOrder{}, fmt.Errorf("wechat query rejected: http=%d code=%s message=%s", rsp.Code, rsp.ErrResponse.Code, rsp.ErrResponse.Message)
	}
	switch rsp.Response.TradeState {
	case "NOTPAY", "USERPAYING":
		return payment.GatewayOrder{State: payment.GatewayStatePending}, nil
	case "CLOSED", "REVOKED", "PAYERROR":
		return payment.GatewayOrder{State: payment.GatewayStateClosed}, nil
	case "SUCCESS":
		if rsp.Response.Amount == nil {
			return payment.GatewayOrder{}, payment.ErrGatewayUnavailable
		}
		paidAt, err := time.Parse(time.RFC3339, rsp.Response.SuccessTime)
		if err != nil {
			return payment.GatewayOrder{}, fmt.Errorf("parse wechat query payment time: %w", err)
		}
		raw, _ := json.Marshal(rsp.Response)
		return payment.GatewayOrder{State: payment.GatewayStatePaid, TransactionID: rsp.Response.TransactionId, Amount: int64(rsp.Response.Amount.Total), PaidAt: paidAt.UTC(), RawData: string(raw)}, nil
	default:
		return payment.GatewayOrder{}, payment.ErrGatewayUnavailable
	}
}
func (g *WechatGateway) CloseOrder(ctx context.Context, orderNo string) error {
	rsp, err := g.client.V3TransactionCloseOrder(ctx, orderNo)
	if err != nil {
		return fmt.Errorf("wechat close order: %w", err)
	}
	if rsp == nil || rsp.Code != wechat.Success {
		return fmt.Errorf("wechat close order rejected")
	}
	return nil
}
