package payment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

var (
	ErrValidation          = errors.New("payment validation failed")
	ErrOrderNotFound       = errors.New("payment order not found")
	ErrForbidden           = errors.New("payment order forbidden")
	ErrInvalidStatus       = errors.New("invalid payment order status")
	ErrAmountMismatch      = errors.New("payment amount mismatch")
	ErrMethodMismatch      = errors.New("payment method mismatch")
	ErrChannelMismatch     = errors.New("payment channel mismatch")
	ErrInvalidSignature    = errors.New("invalid payment signature")
	ErrUnsupportedMethod   = errors.New("unsupported payment method")
	ErrGatewayUnavailable  = errors.New("payment gateway unavailable")
	ErrQueryUnavailable    = errors.New("remote payment query unavailable")
	ErrOutflowManualReview = errors.New("outflow requires manual review")
	ErrDuplicateGateway    = errors.New("duplicate payment gateway")
)

const (
	MinOrderAmountCents int64 = 100
	MaxOrderAmountCents int64 = 9_999_999_999
	DefaultOrderTTL           = 15 * time.Minute
)

type PaymentMethod string

const (
	MethodAlipay       PaymentMethod = "alipay"
	MethodWechat       PaymentMethod = "wechat"
	MethodScan         PaymentMethod = "scan"
	ChannelAlipayMain                = "alipay_main"
	ChannelWechatMain                = "wechat_main"
	ChannelYouqianMain               = "youqian_main"
)

type OrderStatus string

const (
	StatusPending   OrderStatus = "pending"
	StatusFailed    OrderStatus = "failed"
	StatusPaid      OrderStatus = "paid"
	StatusCredited  OrderStatus = "credited"
	StatusCancelled OrderStatus = "cancelled"
	StatusExpired   OrderStatus = "expired"
)

// Order 是用户充值支付订单；金额统一使用分，避免浮点误差。
type Order struct {
	ID              string        `json:"id"`
	UserID          string        `json:"user_id"`
	BusinessType    string        `json:"-"`
	RechargeCodeID  string        `json:"-"`
	PublicTokenHash string        `json:"-"`
	OrderNo         string        `json:"order_no"`
	PaymentMethod   PaymentMethod `json:"payment_method"`
	PaymentChannel  string        `json:"-"`
	Amount          int64         `json:"amount"`
	Status          OrderStatus   `json:"status"`
	PaymentURL      string        `json:"payment_url,omitempty"`
	TransactionID   *string       `json:"transaction_id,omitempty"`
	PaidAt          *time.Time    `json:"paid_at,omitempty"`
	CreditedAt      *time.Time    `json:"credited_at,omitempty"`
	ExpireAt        time.Time     `json:"expire_at"`
	CreatedAt       time.Time     `json:"created_at"`
	UpdatedAt       time.Time     `json:"updated_at"`
	CallbackData    string        `json:"-"`
	FailureMessage  string        `json:"-"`
}

type PaymentIntent struct{ PaymentURL string }

type PaymentNotification struct {
	OrderNo       string
	TransactionID string
	Amount        int64
	PaidAt        time.Time
	RawData       string
}

type GatewayOrderState string

const (
	GatewayStatePending GatewayOrderState = "pending"
	GatewayStatePaid    GatewayOrderState = "paid"
	GatewayStateClosed  GatewayOrderState = "closed"
)

type GatewayOrder struct {
	State         GatewayOrderState
	PaymentMethod PaymentMethod
	TransactionID string
	Amount        int64
	PaidAt        time.Time
	RawData       string
}

// Gateway 是渠道适配端口；GoPay 类型不得越过该边界。
type Gateway interface {
	Channel() string
	Method() PaymentMethod
	CreatePayment(context.Context, Order) (PaymentIntent, error)
	VerifyNotification(context.Context, *http.Request) (PaymentNotification, error)
	QueryOrder(context.Context, string) (GatewayOrder, error)
	CloseOrder(context.Context, string) error
}

type CreditPaidOrderCommand struct {
	OrderNo string
	At      time.Time
}

type AtomicOrderCreditor interface {
	CreditPaidOrder(context.Context, CreditPaidOrderCommand) (Order, error)
}

type Repository interface {
	AtomicOrderCreditor
	Create(context.Context, Order) error
	SetPaymentURL(context.Context, string, string) error
	GetByOrderNo(context.Context, string) (Order, error)
	ListByUser(context.Context, string, int, int) ([]Order, int, error)
	MarkFailed(context.Context, string, string) error
	MarkPaid(context.Context, string, string, time.Time, string, PaymentMethod) error
	MarkCancelled(context.Context, string) error
	MarkExpired(context.Context, string) error
}

func PaidOrderMutation(order Order, at time.Time) (wallet.Mutation, error) {
	if order.ID == "" || order.UserID == "" || order.OrderNo == "" || strings.TrimSpace(order.PaymentChannel) == "" || at.IsZero() || order.Amount <= 0 || order.Amount > int64(wallet.MaxAmount)/100 ||
		(order.PaymentMethod != MethodAlipay && order.PaymentMethod != MethodWechat) || order.TransactionID == nil || strings.TrimSpace(*order.TransactionID) == "" || order.PaidAt == nil || order.PaidAt.IsZero() {
		return wallet.Mutation{}, ErrValidation
	}
	source := wallet.FundingSourcePayment
	switch order.BusinessType {
	case "", "recharge":
		if order.RechargeCodeID != "" || order.PublicTokenHash != "" {
			return wallet.Mutation{}, ErrValidation
		}
	case "recharge_code":
		if order.RechargeCodeID == "" || len(order.PublicTokenHash) != 64 {
			return wallet.Mutation{}, ErrValidation
		}
		source = wallet.FundingSourceRedemptionCode
	default:
		return wallet.Mutation{}, ErrValidation
	}
	transactionNo := "payment:" + order.OrderNo
	return wallet.Mutation{
		WriteCommand: wallet.WriteCommand{
			UserID: order.UserID, TransactionNo: transactionNo, Type: wallet.TransactionRecharge,
			FundingSource: source, Amount: wallet.Amount(order.Amount) * 100, RelatedOrderID: &order.ID,
		},
		TransactionID: stablePaymentID(transactionNo + ":transaction"),
		OutboxEventID: stablePaymentID(transactionNo + ":outbox"),
		CreatedAt:     at.UTC(),
	}, nil
}

func stablePaymentID(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:16])
}

type Service interface {
	EnabledMethods() []PaymentMethod
	ListRechargeRecords(context.Context, string, string, int) (RechargeRecordPage, error)
	CreateOrder(context.Context, string, PaymentMethod, int64) (Order, error)
	QueryOrderStatus(context.Context, string, string) (Order, error)
	ListOrders(context.Context, string, int, int) ([]Order, int, error)
	CancelOrder(context.Context, string, string) error
	HandleNotification(context.Context, string, PaymentMethod, *http.Request) error
}

// CodeService keeps anonymous credential access separate from ordinary owned orders.
type CodeService interface {
	Service
	CreateCodeOrder(context.Context, string, string, PaymentMethod, int64) (Order, string, error)
	QueryCodeOrderStatus(context.Context, string, string) (Order, error)
}
