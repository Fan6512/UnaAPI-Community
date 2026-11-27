package payment

import (
	"context"
	"sync"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type OutflowOrderReader interface {
	GetByID(context.Context, string) (Order, error)
}

// authorize checks the current agent profile and referral risk for withdrawals.
// No authorization callback means withdrawals fail closed.
type MemoryOutflowRepository struct {
	mu        sync.Mutex
	wallets   *wallet.MemoryRepository
	orders    OutflowOrderReader
	authorize func(context.Context, string) error
	items     map[string]Outflow
}

func NewMemoryOutflowRepository(w *wallet.MemoryRepository, authorize func(context.Context, string) error, orders ...OutflowOrderReader) *MemoryOutflowRepository {
	var reader OutflowOrderReader
	if len(orders) == 1 {
		reader = orders[0]
	}
	return &MemoryOutflowRepository{wallets: w, orders: reader, authorize: authorize, items: map[string]Outflow{}}
}

func (r *MemoryOutflowRepository) GetOutflow(_ context.Context, id string) (Outflow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.items[id]
	if !ok {
		return Outflow{}, ErrOrderNotFound
	}
	return o, nil
}

func (r *MemoryOutflowRepository) ClaimOutflow(_ context.Context, id string, at time.Time) (Outflow, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.items[id]
	if !ok {
		return Outflow{}, false, ErrOrderNotFound
	}
	claimed := o.State == OutflowReserved
	if claimed {
		o.State = OutflowUnknown
		o.UpdatedAt = at
		r.items[id] = o
	}
	return o, claimed, nil
}

func (r *MemoryOutflowRepository) ReserveOutflow(ctx context.Context, request Outflow) (Outflow, error) {
	if err := ValidateOutflow(request); err != nil || r.wallets == nil {
		return Outflow{}, ErrValidation
	}

	var result Outflow
	outflowLocked := false
	err := r.wallets.WithMutationTx(ctx, request.UserID, func(walletTx *wallet.MemoryMutationTx) error {
		r.mu.Lock()
		outflowLocked = true
		if existing, ok := r.items[request.ID]; ok {
			if !SameOutflowRequest(existing, request) {
				return wallet.ErrIdempotencyConflict
			}
			result = existing
			return nil
		}

		current, ok := walletTx.Wallet()
		if !ok {
			return wallet.ErrNotFound
		}
		o := request
		o.Sources = wallet.SourceAmounts{Recharge: o.Amount}
		var orderID *string
		if o.Kind == OutflowRefund {
			if r.orders == nil {
				return ErrValidation
			}
			order, err := r.orders.GetByID(ctx, o.OrderID)
			if err != nil {
				return err
			}
			if order.UserID != o.UserID {
				return ErrForbidden
			}
			if order.PaymentChannel == "" || order.Status != StatusCredited || order.TransactionID == nil || *order.TransactionID == "" || (order.PaymentMethod != MethodAlipay && order.PaymentMethod != MethodWechat) {
				return ErrInvalidStatus
			}
			if order.Amount <= 0 || order.Amount > MaxOrderAmountCents || o.Amount != wallet.Amount(order.Amount)*100 {
				return ErrValidation
			}
			funds, found := walletTx.OrderFunds(o.OrderID)
			if !found || funds.UserID != o.UserID || funds.Available < o.Amount {
				return wallet.ErrInsufficientBalance
			}
			o.PaymentChannel = order.PaymentChannel
			o.PaymentMethod = order.PaymentMethod
			o.PaymentOrderNo = order.OrderNo
			o.PaymentTransactionID = *order.TransactionID
			orderID = &o.OrderID
		} else {
			if r.authorize == nil {
				return ErrForbidden
			}
			if err := r.authorize(ctx, o.UserID); err != nil {
				return err
			}
			if current.RebateEligibleBalance < o.Amount {
				o.Sources.Recharge = current.RebateEligibleBalance
				o.Sources.Rebate = o.Amount - current.RebateEligibleBalance
			}
			if o.Sources.Rebate > current.PromoBalance {
				return wallet.ErrInsufficientBalance
			}
		}

		o.FreezeTransactionID = OutflowID(o.ID, "freeze")
		o.State = OutflowReserved
		o.UpdatedAt = o.CreatedAt
		_, err := walletTx.ApplyMutation(wallet.Mutation{
			WriteCommand: wallet.WriteCommand{
				UserID: o.UserID, TransactionNo: "outflow:" + o.ID + ":freeze",
				Type: wallet.TransactionFreeze, Amount: o.Amount, Sources: o.Sources,
				RelatedOrderID: orderID,
			},
			TransactionID: o.FreezeTransactionID,
			OutboxEventID: OutflowID(o.ID, "freeze-outbox"),
			CreatedAt:     o.CreatedAt,
		})
		if err != nil {
			return err
		}
		r.items[o.ID] = o
		result = o
		return nil
	})
	if outflowLocked {
		r.mu.Unlock()
	}
	if err != nil {
		return Outflow{}, err
	}
	return result, nil
}

func (r *MemoryOutflowRepository) ResolveOutflow(ctx context.Context, id string, gatewayResult OutflowResult, at time.Time) (Outflow, error) {
	initial, err := r.GetOutflow(ctx, id)
	if err != nil {
		return Outflow{}, err
	}
	if gatewayResult.Status != OutflowResultSucceeded && gatewayResult.Status != OutflowResultDefinitivelyFailed {
		return Outflow{}, ErrValidation
	}

	var result Outflow
	outflowLocked := false
	err = r.wallets.WithMutationTx(ctx, initial.UserID, func(walletTx *wallet.MemoryMutationTx) error {
		r.mu.Lock()
		outflowLocked = true
		o, ok := r.items[id]
		if !ok {
			return ErrOrderNotFound
		}
		if err := ValidateOutflowResult(o, gatewayResult); err != nil {
			return err
		}
		target := OutflowSucceeded
		if gatewayResult.Status == OutflowResultDefinitivelyFailed {
			target = OutflowFailed
		}
		if o.State == target {
			result = o
			return nil
		}
		if o.State != OutflowUnknown {
			return ErrInvalidStatus
		}

		kind := wallet.TransactionOutflow
		if target == OutflowFailed {
			kind = wallet.TransactionUnfreeze
		}
		source := wallet.FundingSourceOther
		if o.Kind == OutflowRefund {
			source = wallet.FundingSourceRefund
		}
		_, err := walletTx.ApplyMutation(wallet.Mutation{
			WriteCommand: wallet.WriteCommand{
				UserID: o.UserID, TransactionNo: "outflow:" + id + ":resolve",
				Type: kind, Amount: o.Amount, Sources: o.Sources, FundingSource: source,
				RelatedTransactionID: &o.FreezeTransactionID,
			},
			TransactionID: OutflowID(id, "resolve"),
			OutboxEventID: OutflowID(id, "resolve-outbox"),
			CreatedAt:     at,
		})
		if err != nil {
			return err
		}
		o.State = target
		o.UpdatedAt = at
		r.items[id] = o
		result = o
		return nil
	})
	if outflowLocked {
		r.mu.Unlock()
	}
	if err != nil {
		return Outflow{}, err
	}
	return result, nil
}
