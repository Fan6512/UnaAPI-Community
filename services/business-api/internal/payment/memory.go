package payment

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type MemoryRepository struct {
	mu           sync.RWMutex
	orders       map[string]Order
	orderIDs     map[string]string
	transactions map[string]string
	wallets      *wallet.MemoryRepository
}

func NewMemoryRepository(wallets *wallet.MemoryRepository) *MemoryRepository {
	return &MemoryRepository{orders: make(map[string]Order), orderIDs: make(map[string]string), transactions: make(map[string]string), wallets: wallets}
}

func (r *MemoryRepository) CreditPaidOrder(ctx context.Context, command CreditPaidOrderCommand) (Order, error) {
	if r.wallets == nil || command.OrderNo == "" || command.At.IsZero() {
		return Order{}, ErrValidation
	}
	candidate, err := r.GetByOrderNo(ctx, command.OrderNo)
	if err != nil {
		return Order{}, err
	}
	var result Order
	orderLocked := false
	err = r.wallets.WithMutationTx(ctx, candidate.UserID, func(walletTx *wallet.MemoryMutationTx) error {
		r.mu.Lock()
		orderLocked = true
		order, ok := r.orders[command.OrderNo]
		if !ok {
			return ErrOrderNotFound
		}
		if order.UserID != candidate.UserID || (order.Status != StatusPaid && order.Status != StatusCredited) {
			return ErrInvalidStatus
		}
		mutation, mutationErr := PaidOrderMutation(order, command.At)
		if mutationErr != nil {
			return mutationErr
		}
		if order.Status == StatusCredited {
			if _, ok := walletTx.TransactionByNo(mutation.TransactionNo); !ok {
				return ErrInvalidStatus
			}
		}
		applied, applyErr := walletTx.ApplyMutation(mutation)
		if applyErr != nil {
			return applyErr
		}
		if order.Status == StatusCredited && !applied.Idempotent {
			return ErrInvalidStatus
		}
		funds, ok := walletTx.OrderFunds(order.ID)
		if (mutation.FundingSource == wallet.FundingSourcePayment && (!ok || funds.UserID != order.UserID || funds.Credited != mutation.Amount)) || (mutation.FundingSource != wallet.FundingSourcePayment && ok) {
			return ErrInvalidStatus
		}
		if order.Status == StatusPaid {
			creditedAt := applied.Transaction.CreatedAt.UTC()
			order.Status = StatusCredited
			order.CreditedAt = &creditedAt
			order.UpdatedAt = creditedAt
			r.orders[command.OrderNo] = cloneOrder(order)
		}
		result = cloneOrder(order)
		return nil
	})
	if orderLocked {
		r.mu.Unlock()
	}
	if err != nil {
		return Order{}, err
	}
	return result, nil
}
func (r *MemoryRepository) Create(_ context.Context, order Order) error {
	if strings.TrimSpace(order.PaymentChannel) == "" {
		return ErrValidation
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.orders[order.OrderNo]; ok {
		return ErrValidation
	}
	if _, ok := r.orderIDs[order.ID]; ok {
		return ErrValidation
	}
	r.orders[order.OrderNo] = cloneOrder(order)
	r.orderIDs[order.ID] = order.OrderNo
	return nil
}
func (r *MemoryRepository) SetPaymentURL(_ context.Context, orderNo, url string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.orders[orderNo]
	if !ok {
		return ErrOrderNotFound
	}
	if o.Status != StatusPending {
		return ErrInvalidStatus
	}
	o.PaymentURL = url
	o.UpdatedAt = time.Now().UTC()
	r.orders[orderNo] = o
	return nil
}
func (r *MemoryRepository) GetByOrderNo(_ context.Context, orderNo string) (Order, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	o, ok := r.orders[orderNo]
	if !ok {
		return Order{}, ErrOrderNotFound
	}
	return cloneOrder(o), nil
}

func (r *MemoryRepository) GetByID(_ context.Context, orderID string) (Order, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	orderNo, ok := r.orderIDs[orderID]
	if ok {
		return cloneOrder(r.orders[orderNo]), nil
	}
	return Order{}, ErrOrderNotFound
}
func (r *MemoryRepository) ListByUser(_ context.Context, userID string, page, pageSize int) ([]Order, int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	all := make([]Order, 0)
	for _, o := range r.orders {
		if o.UserID == userID {
			all = append(all, cloneOrder(o))
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].CreatedAt.After(all[j].CreatedAt) })
	total := len(all)
	start := (page - 1) * pageSize
	if start >= total {
		return []Order{}, total, nil
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return all[start:end], total, nil
}

func (r *MemoryRepository) ListCreditedRecharges(ctx context.Context, userID string, limit int, cursor *RechargeRecordCursor) ([]RechargeRecord, error) {
	// CreditPaidOrder locks wallet before payment. Copy orders before reading funds.
	r.mu.RLock()
	orders := make([]Order, 0)
	for _, order := range r.orders {
		if order.UserID == userID && order.Status == StatusCredited && order.CreditedAt != nil {
			orders = append(orders, cloneOrder(order))
		}
	}
	r.mu.RUnlock()
	items := make([]RechargeRecord, 0)
	if r.wallets == nil {
		return nil, errPublicProjection
	}
	for _, order := range orders {
		creditedAt := order.CreditedAt.UTC()
		if cursor != nil && (creditedAt.After(cursor.CreditedAt) || (creditedAt.Equal(cursor.CreditedAt) && order.ID >= cursor.OrderID)) {
			continue
		}
		// 码充值没有可退款资金事实，到账金额直接读取已结算订单。
		if order.BusinessType == "recharge_code" {
			if order.Amount <= 0 || order.Amount > int64(wallet.MaxAmount)/100 {
				return nil, errPublicProjection
			}
			items = append(items, RechargeRecord{OrderID: order.ID, CreditedAt: creditedAt, Amount: wallet.Amount(order.Amount) * 100, Source: "recharge_code"})
			continue
		}
		if order.BusinessType != "" && order.BusinessType != "recharge" {
			continue
		}
		funds, err := r.wallets.GetOrderFunds(ctx, order.ID)
		if errors.Is(err, wallet.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if funds.UserID != userID || !funds.CreditedAt.Equal(*order.CreditedAt) {
			continue
		}
		if funds.Credited < 0 || funds.Credited > wallet.MaxAmount {
			return nil, errPublicProjection
		}
		items = append(items, RechargeRecord{OrderID: order.ID, CreditedAt: creditedAt, Amount: funds.Credited, Source: "recharge"})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreditedAt.Equal(items[j].CreditedAt) {
			return items[i].OrderID > items[j].OrderID
		}
		return items[i].CreditedAt.After(items[j].CreditedAt)
	})
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}
func (r *MemoryRepository) MarkFailed(_ context.Context, orderNo, message string) error {
	return r.transition(orderNo, StatusPending, StatusFailed, func(o *Order) { o.FailureMessage = message })
}
func (r *MemoryRepository) MarkPaid(_ context.Context, orderNo, transactionID string, paidAt time.Time, raw string, method PaymentMethod) error {
	if strings.TrimSpace(transactionID) == "" || paidAt.IsZero() || (method != MethodAlipay && method != MethodWechat) {
		return ErrValidation
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.orders[orderNo]
	if !ok {
		return ErrOrderNotFound
	}
	if o.Status == StatusPaid || o.Status == StatusCredited {
		if o.TransactionID != nil && *o.TransactionID == transactionID && o.PaymentMethod == method {
			return nil
		}
		return ErrInvalidStatus
	}
	if o.Status != StatusPending {
		return ErrInvalidStatus
	}
	if o.PaymentMethod != method && o.PaymentChannel != ChannelYouqianMain {
		return ErrMethodMismatch
	}
	key := o.PaymentChannel + ":" + transactionID
	if existing, exists := r.transactions[key]; exists && existing != orderNo {
		return ErrValidation
	}
	r.transactions[key] = orderNo
	o.Status = StatusPaid
	o.PaymentMethod = method
	o.TransactionID = &transactionID
	t := paidAt.UTC()
	o.PaidAt = &t
	o.CallbackData = raw
	o.UpdatedAt = time.Now().UTC()
	r.orders[orderNo] = o
	return nil
}
func (r *MemoryRepository) MarkCancelled(_ context.Context, orderNo string) error {
	return r.transition(orderNo, StatusPending, StatusCancelled, nil)
}
func (r *MemoryRepository) MarkExpired(_ context.Context, orderNo string) error {
	return r.transition(orderNo, StatusPending, StatusExpired, nil)
}
func (r *MemoryRepository) transition(orderNo string, from, to OrderStatus, mutate func(*Order)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.orders[orderNo]
	if !ok {
		return ErrOrderNotFound
	}
	if o.Status == to {
		return nil
	}
	if o.Status != from {
		return ErrInvalidStatus
	}
	o.Status = to
	if mutate != nil {
		mutate(&o)
	}
	o.UpdatedAt = time.Now().UTC()
	r.orders[orderNo] = o
	return nil
}
func cloneOrder(o Order) Order {
	if o.TransactionID != nil {
		v := *o.TransactionID
		o.TransactionID = &v
	}
	if o.PaidAt != nil {
		v := *o.PaidAt
		o.PaidAt = &v
	}
	if o.CreditedAt != nil {
		v := *o.CreditedAt
		o.CreditedAt = &v
	}
	return o
}
