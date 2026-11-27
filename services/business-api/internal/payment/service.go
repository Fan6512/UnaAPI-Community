package payment

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"time"
)

type service struct {
	repo     Repository
	gateways map[gatewayKey]Gateway
	defaults map[PaymentMethod]string
	now      func() time.Time
	newID    func() (string, error)
}

type gatewayKey struct {
	channel string
	method  PaymentMethod
}

func NewService(repo Repository, defaults map[PaymentMethod]string, gateways ...Gateway) (CodeService, error) {
	if repo == nil {
		return nil, ErrValidation
	}
	s := &service{repo: repo, gateways: make(map[gatewayKey]Gateway), defaults: make(map[PaymentMethod]string), now: time.Now, newID: randomID}
	for _, gateway := range gateways {
		if gateway == nil {
			return nil, ErrValidation
		}
		method := gateway.Method()
		if method != MethodAlipay && method != MethodWechat {
			return nil, ErrUnsupportedMethod
		}
		channel := gateway.Channel()
		if strings.TrimSpace(channel) != channel || channel == "" || len(channel) > 64 {
			return nil, ErrValidation
		}
		key := gatewayKey{channel, method}
		if _, exists := s.gateways[key]; exists {
			return nil, ErrDuplicateGateway
		}
		s.gateways[key] = gateway
	}
	for method, channel := range defaults {
		if _, ok := s.gateways[gatewayKey{channel, method}]; !ok {
			return nil, ErrValidation
		}
		s.defaults[method] = channel
	}
	return s, nil
}

func (s *service) EnabledMethods() []PaymentMethod {
	if s.defaults[MethodAlipay] == ChannelYouqianMain && s.defaults[MethodWechat] == ChannelYouqianMain {
		return []PaymentMethod{MethodScan}
	}
	methods := make([]PaymentMethod, 0, len(s.defaults))
	for method := range s.defaults {
		methods = append(methods, method)
	}
	sort.Slice(methods, func(i, j int) bool { return methods[i] < methods[j] })
	return methods
}

func (s *service) CreateOrder(ctx context.Context, userID string, method PaymentMethod, amount int64) (Order, error) {
	return s.createOrder(ctx, userID, "", "", method, amount)
}

func (s *service) CreateCodeOrder(ctx context.Context, userID, codeID string, method PaymentMethod, amount int64) (Order, string, error) {
	if len(codeID) != 32 {
		return Order{}, "", ErrValidation
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return Order{}, "", err
	}
	token := hex.EncodeToString(raw[:])
	digest := sha256.Sum256([]byte(token))
	order, err := s.createOrder(ctx, userID, codeID, hex.EncodeToString(digest[:]), method, amount)
	if err != nil {
		return Order{}, "", err
	}
	return order, token, nil
}

func (s *service) createOrder(ctx context.Context, userID, codeID, tokenHash string, method PaymentMethod, amount int64) (Order, error) {
	userID = strings.TrimSpace(userID)
	if method == MethodScan {
		method = ""
	}
	channel := s.defaults[method]
	gatewayMethod := method
	if method == "" {
		channel, gatewayMethod = ChannelYouqianMain, MethodAlipay
		if s.defaults[MethodAlipay] != channel || s.defaults[MethodWechat] != channel {
			return Order{}, ErrUnsupportedMethod
		}
	}
	gateway, ok := s.gateways[gatewayKey{channel, gatewayMethod}]
	if userID == "" || len(userID) > 32 || amount < MinOrderAmountCents || amount > MaxOrderAmountCents {
		return Order{}, ErrValidation
	}
	if !ok {
		return Order{}, ErrUnsupportedMethod
	}
	id, err := s.newID()
	if err != nil {
		return Order{}, fmt.Errorf("generate payment id: %w", err)
	}
	orderNo, err := newOrderNo(method, s.now())
	if err != nil {
		return Order{}, fmt.Errorf("generate order number: %w", err)
	}
	now := s.now().UTC()
	order := Order{ID: id, UserID: userID, OrderNo: orderNo, PaymentMethod: method, PaymentChannel: channel, Amount: amount, Status: StatusPending, ExpireAt: now.Add(DefaultOrderTTL), CreatedAt: now, UpdatedAt: now}
	order.BusinessType = "recharge"
	if codeID != "" {
		order.BusinessType = "recharge_code"
		order.RechargeCodeID = codeID
		order.PublicTokenHash = tokenHash
	}
	// 先持久化本地订单，避免渠道下单成功后本地无记录形成孤儿订单。
	if err := s.repo.Create(ctx, order); err != nil {
		return Order{}, fmt.Errorf("create local payment order: %w", err)
	}
	intent, err := gateway.CreatePayment(ctx, order)
	if err != nil {
		// 渠道调用失败可能是超时后的未知结果；只有确认关单成功才把本地订单置为失败。
		if closeErr := gateway.CloseOrder(ctx, order.OrderNo); closeErr == nil {
			_ = s.repo.MarkFailed(ctx, order.OrderNo, truncateMessage(err.Error(), 500))
		}
		return Order{}, fmt.Errorf("create %s payment: %w", method, err)
	}
	if strings.TrimSpace(intent.PaymentURL) == "" {
		if closeErr := gateway.CloseOrder(ctx, order.OrderNo); closeErr == nil {
			_ = s.repo.MarkFailed(ctx, order.OrderNo, "payment gateway returned empty payment URL")
		}
		return Order{}, ErrGatewayUnavailable
	}
	if err := s.repo.SetPaymentURL(ctx, order.OrderNo, intent.PaymentURL); err != nil {
		// 关单失败时保留 pending，使迟到回调仍可完成入账，避免用户已付款但本地拒绝回调。
		if closeErr := gateway.CloseOrder(ctx, order.OrderNo); closeErr == nil {
			_ = s.repo.MarkFailed(ctx, order.OrderNo, truncateMessage(err.Error(), 500))
		}
		return Order{}, fmt.Errorf("store payment URL: %w", err)
	}
	order.PaymentURL = intent.PaymentURL
	return order, nil
}

func (s *service) HandleNotification(ctx context.Context, channel string, method PaymentMethod, req *http.Request) error {
	gateway, ok := s.gateways[gatewayKey{channel, method}]
	if !ok {
		return ErrUnsupportedMethod
	}
	notification, err := gateway.VerifyNotification(ctx, req)
	if err != nil {
		return fmt.Errorf("verify %s notification: %w", method, err)
	}
	order, err := s.repo.GetByOrderNo(ctx, notification.OrderNo)
	if err != nil {
		return err
	}
	// 聚合收银台不能限制扫码应用；仅友钱允许验签后的实际方式覆盖待支付选择。
	if order.PaymentMethod != method && channel != ChannelYouqianMain {
		return ErrMethodMismatch
	}
	if order.PaymentChannel != channel {
		return ErrChannelMismatch
	}
	if order.Amount != notification.Amount {
		return ErrAmountMismatch
	}
	if notification.TransactionID == "" {
		return ErrValidation
	}
	paidAt := notification.PaidAt.UTC()
	if paidAt.IsZero() {
		paidAt = s.now().UTC()
	}
	if err := s.repo.MarkPaid(ctx, order.OrderNo, notification.TransactionID, paidAt, notification.RawData, method); err != nil {
		return err
	}
	return s.settle(ctx, order.OrderNo)
}

func (s *service) QueryOrderStatus(ctx context.Context, userID, orderNo string) (Order, error) {
	order, err := s.ownedOrder(ctx, userID, orderNo)
	if err != nil {
		return Order{}, err
	}
	return s.queryOrder(ctx, order)
}

func (s *service) QueryCodeOrderStatus(ctx context.Context, orderNo, token string) (Order, error) {
	if len(token) != 64 {
		return Order{}, ErrForbidden
	}
	order, err := s.repo.GetByOrderNo(ctx, orderNo)
	if err != nil {
		if errors.Is(err, ErrOrderNotFound) {
			return Order{}, ErrForbidden
		}
		return Order{}, err
	}
	digest := sha256.Sum256([]byte(token))
	hash := hex.EncodeToString(digest[:])
	if order.BusinessType != "recharge_code" || subtle.ConstantTimeCompare([]byte(hash), []byte(order.PublicTokenHash)) != 1 {
		return Order{}, ErrForbidden
	}
	return s.queryOrder(ctx, order)
}

func (s *service) queryOrder(ctx context.Context, order Order) (Order, error) {
	if order.Status == StatusCredited || order.Status == StatusCancelled || order.Status == StatusExpired || order.Status == StatusFailed {
		return order, nil
	}
	if order.Status == StatusPaid {
		if err := s.settle(ctx, order.OrderNo); err != nil {
			return Order{}, err
		}
		return s.repo.GetByOrderNo(ctx, order.OrderNo)
	}
	gateway, ok := s.gateways[gatewayKey{order.PaymentChannel, order.PaymentMethod}]
	if order.PaymentChannel == ChannelYouqianMain && order.PaymentMethod == "" {
		gateway, ok = s.gateways[gatewayKey{order.PaymentChannel, MethodAlipay}]
	}
	if !ok {
		return Order{}, ErrUnsupportedMethod
	}
	remote, err := gateway.QueryOrder(ctx, order.OrderNo)
	if errors.Is(err, ErrQueryUnavailable) {
		// 无远端查单时只返回本地状态，不推断付款失败或远端二维码失效。
		return s.repo.GetByOrderNo(ctx, order.OrderNo)
	}
	if err != nil {
		return Order{}, fmt.Errorf("query %s order: %w", order.PaymentMethod, err)
	}
	switch remote.State {
	case GatewayStatePaid:
		if remote.Amount != order.Amount {
			return Order{}, ErrAmountMismatch
		}
		method := order.PaymentMethod
		if order.PaymentChannel == ChannelYouqianMain {
			method = remote.PaymentMethod
			if method != MethodAlipay && method != MethodWechat {
				return Order{}, ErrMethodMismatch
			}
		} else if remote.PaymentMethod != "" && remote.PaymentMethod != method {
			return Order{}, ErrMethodMismatch
		}
		if strings.TrimSpace(remote.TransactionID) == "" {
			return Order{}, ErrValidation
		}
		paidAt := remote.PaidAt.UTC()
		if paidAt.IsZero() {
			paidAt = s.now().UTC()
		}
		if err := s.repo.MarkPaid(ctx, order.OrderNo, remote.TransactionID, paidAt, remote.RawData, method); err != nil {
			return Order{}, err
		}
		if err := s.settle(ctx, order.OrderNo); err != nil {
			return Order{}, err
		}
	case GatewayStateClosed:
		if err := s.repo.MarkExpired(ctx, order.OrderNo); err != nil && !errors.Is(err, ErrInvalidStatus) {
			return Order{}, err
		}
	case GatewayStatePending:
		if order.PaymentChannel == ChannelYouqianMain {
			// 友钱永久付款码仍可支付；本地超时不能执行尚不存在的关单。
			return s.repo.GetByOrderNo(ctx, order.OrderNo)
		}
		if !s.now().UTC().Before(order.ExpireAt.UTC()) {
			if err := gateway.CloseOrder(ctx, order.OrderNo); err != nil {
				return Order{}, fmt.Errorf("close expired %s order: %w", order.PaymentMethod, err)
			}
			if err := s.repo.MarkExpired(ctx, order.OrderNo); err != nil {
				return Order{}, err
			}
		}
	default:
		return Order{}, ErrGatewayUnavailable
	}
	return s.repo.GetByOrderNo(ctx, order.OrderNo)
}

func (s *service) ListOrders(ctx context.Context, userID string, page, pageSize int) ([]Order, int, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" || page < 1 || pageSize < 1 || pageSize > 100 {
		return nil, 0, ErrValidation
	}
	return s.repo.ListByUser(ctx, userID, page, pageSize)
}

func (s *service) CancelOrder(ctx context.Context, userID, orderNo string) error {
	order, err := s.ownedOrder(ctx, userID, orderNo)
	if err != nil {
		return err
	}
	if order.Status != StatusPending {
		return ErrInvalidStatus
	}
	if order.PaymentChannel == ChannelYouqianMain && order.PaymentMethod == "" {
		return ErrGatewayUnavailable
	}
	gateway, ok := s.gateways[gatewayKey{order.PaymentChannel, order.PaymentMethod}]
	if !ok {
		return ErrUnsupportedMethod
	}
	// 先关闭渠道订单，成功后再改变本地状态，避免本地取消但渠道仍可付款。
	if err := gateway.CloseOrder(ctx, order.OrderNo); err != nil {
		return fmt.Errorf("close %s order: %w", order.PaymentMethod, err)
	}
	return s.repo.MarkCancelled(ctx, order.OrderNo)
}

func (s *service) ownedOrder(ctx context.Context, userID, orderNo string) (Order, error) {
	userID, orderNo = strings.TrimSpace(userID), strings.TrimSpace(orderNo)
	if userID == "" || orderNo == "" {
		return Order{}, ErrValidation
	}
	order, err := s.repo.GetByOrderNo(ctx, orderNo)
	if err != nil {
		return Order{}, err
	}
	if order.UserID != userID {
		return Order{}, ErrForbidden
	}
	return order, nil
}

func (s *service) settle(ctx context.Context, orderNo string) error {
	_, err := s.repo.CreditPaidOrder(ctx, CreditPaidOrderCommand{OrderNo: orderNo, At: s.now().UTC()})
	if err != nil {
		return fmt.Errorf("credit wallet for payment %s: %w", orderNo, err)
	}
	return nil
}

func randomID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}
func newOrderNo(_ PaymentMethod, _ time.Time) (string, error) {
	n, err := rand.Int(rand.Reader, new(big.Int).Exp(big.NewInt(10), big.NewInt(19), nil))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("M%019d", n), nil
}
func truncateMessage(v string, max int) string {
	if len(v) <= max {
		return v
	}
	return v[:max]
}
