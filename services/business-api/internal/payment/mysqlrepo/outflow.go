package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletrepo "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
)

const outflowSelect = "SELECT id,user_id,kind,COALESCE(order_id,''),CAST(amount AS CHAR),sources,COALESCE(payment_method,''),COALESCE(payment_channel,''),COALESCE(payment_order_no,''),COALESCE(payment_transaction_id,''),status,freeze_transaction_id,created_at,updated_at FROM payment_outflows WHERE id=?"

func scanOutflow(s scanner) (payment.Outflow, error) {
	var o payment.Outflow
	var raw string
	var sources []byte
	err := s.Scan(&o.ID, &o.UserID, &o.Kind, &o.OrderID, &raw, &sources, &o.PaymentMethod, &o.PaymentChannel, &o.PaymentOrderNo, &o.PaymentTransactionID, &o.State, &o.FreezeTransactionID, &o.CreatedAt, &o.UpdatedAt)
	if err != nil {
		return o, err
	}
	o.Amount, err = wallet.ParseAmount(raw)
	if err != nil {
		return o, err
	}
	err = json.Unmarshal(sources, &o.Sources)
	return o, err
}

func (r *Repository) GetOutflow(ctx context.Context, id string) (payment.Outflow, error) {
	return scanOutflow(r.db.QueryRowContext(ctx, outflowSelect, id))
}

func (r *Repository) commitOutflow(tx *sql.Tx) error {
	if r.commitOutflowHook != nil {
		return r.commitOutflowHook(tx)
	}
	return tx.Commit()
}

func (r *Repository) ClaimOutflow(ctx context.Context, id string, at time.Time) (payment.Outflow, bool, error) {
	res, err := r.db.ExecContext(ctx, "UPDATE payment_outflows SET status='unknown',updated_at=? WHERE id=? AND status='reserved'", at, id)
	if err != nil {
		return payment.Outflow{}, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return payment.Outflow{}, false, err
	}
	o, err := r.GetOutflow(ctx, id)
	return o, n == 1, err
}

func (r *Repository) ReserveOutflow(ctx context.Context, request payment.Outflow) (payment.Outflow, error) {
	if err := payment.ValidateOutflow(request); err != nil {
		return payment.Outflow{}, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return payment.Outflow{}, err
	}
	defer tx.Rollback()

	// Every wallet mutation and outflow takes the wallet first.
	var recharge, rebate string
	if err = tx.QueryRowContext(ctx, "SELECT CAST(rebate_eligible_balance AS CHAR),CAST(promo_balance AS CHAR) FROM wallets WHERE user_id=? FOR UPDATE", request.UserID).Scan(&recharge, &rebate); err != nil {
		return payment.Outflow{}, err
	}
	existing, err := scanOutflow(tx.QueryRowContext(ctx, outflowSelect+" FOR UPDATE", request.ID))
	if err == nil {
		if !payment.SameOutflowRequest(existing, request) {
			return payment.Outflow{}, wallet.ErrIdempotencyConflict
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return payment.Outflow{}, err
	}

	rechargeAmount, err := wallet.ParseAmount(recharge)
	if err != nil {
		return payment.Outflow{}, err
	}
	rebateAmount, err := wallet.ParseAmount(rebate)
	if err != nil {
		return payment.Outflow{}, err
	}
	o := request
	o.Sources = wallet.SourceAmounts{Recharge: o.Amount}
	var orderID *string
	if o.Kind == payment.OutflowRefund {
		var userID, status, transactionID string
		var orderAmount int64
		if err = tx.QueryRowContext(ctx, "SELECT user_id,status,payment_method,payment_channel,order_no,COALESCE(transaction_id,''),amount FROM payment_orders WHERE id=? FOR UPDATE", o.OrderID).Scan(&userID, &status, &o.PaymentMethod, &o.PaymentChannel, &o.PaymentOrderNo, &transactionID, &orderAmount); err != nil {
			return payment.Outflow{}, err
		}
		if userID != o.UserID {
			return payment.Outflow{}, payment.ErrForbidden
		}
		if o.PaymentChannel == "" || status != string(payment.StatusCredited) || transactionID == "" || (o.PaymentMethod != payment.MethodAlipay && o.PaymentMethod != payment.MethodWechat) {
			return payment.Outflow{}, payment.ErrInvalidStatus
		}
		if orderAmount <= 0 || orderAmount > payment.MaxOrderAmountCents || o.Amount != wallet.Amount(orderAmount)*100 {
			return payment.Outflow{}, payment.ErrValidation
		}
		o.PaymentTransactionID = transactionID
		orderID = &o.OrderID
	} else {
		var role, status string
		if err = tx.QueryRowContext(ctx, "SELECT role,agent_status FROM referral_profiles WHERE user_id=? FOR UPDATE", o.UserID).Scan(&role, &status); err != nil {
			return payment.Outflow{}, err
		}
		if role != "agent" || status != "active" {
			return payment.Outflow{}, payment.ErrForbidden
		}
		var blocked bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM referral_risk_events r LEFT JOIN referral_daily_settlements s ON r.target_type='daily_settlement' AND s.id=r.target_id LEFT JOIN agent_withdrawal_requests w ON r.target_type='withdrawal' AND w.id=r.target_id WHERE r.status IN ('review_required','held','rejected') AND ((r.target_type='user' AND r.target_id=?) OR s.inviter_user_id=? OR w.user_id=?))", o.UserID, o.UserID, o.UserID).Scan(&blocked); err != nil {
			return payment.Outflow{}, err
		}
		if blocked {
			return payment.Outflow{}, wallet.ErrRiskRestricted
		}
		if rechargeAmount < o.Amount {
			o.Sources.Recharge = rechargeAmount
			o.Sources.Rebate = o.Amount - rechargeAmount
		}
		if o.Sources.Rebate > rebateAmount {
			return payment.Outflow{}, wallet.ErrInsufficientBalance
		}
	}

	o.FreezeTransactionID = payment.OutflowID(o.ID, "freeze")
	o.State = payment.OutflowReserved
	o.UpdatedAt = o.CreatedAt
	_, err = walletrepo.New(r.db).ApplyMutationTx(ctx, tx, wallet.Mutation{
		WriteCommand: wallet.WriteCommand{
			UserID: o.UserID, TransactionNo: "outflow:" + o.ID + ":freeze",
			Type: wallet.TransactionFreeze, Amount: o.Amount, Sources: o.Sources,
			RelatedOrderID: orderID,
		},
		TransactionID: o.FreezeTransactionID,
		OutboxEventID: payment.OutflowID(o.ID, "freeze-outbox"),
		CreatedAt:     o.CreatedAt,
	})
	if err != nil {
		return payment.Outflow{}, err
	}
	raw, err := json.Marshal(o.Sources)
	if err != nil {
		return payment.Outflow{}, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO payment_outflows(id,user_id,kind,order_id,amount,sources,payment_method,payment_channel,payment_order_no,payment_transaction_id,status,freeze_transaction_id,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)", o.ID, o.UserID, o.Kind, orderID, o.Amount.String(), raw, nullablePaymentMethod(o.PaymentMethod), nullString(o.PaymentChannel), nullString(o.PaymentOrderNo), nullString(o.PaymentTransactionID), o.State, o.FreezeTransactionID, o.CreatedAt, o.UpdatedAt); err != nil {
		return payment.Outflow{}, err
	}
	if err = r.commitOutflow(tx); err != nil {
		persisted, readErr := r.readCommittedOutflow(ctx, o, payment.OutflowReserved)
		if readErr == nil {
			return persisted, nil
		}
		return payment.Outflow{}, err
	}
	return o, nil
}

func (r *Repository) ResolveOutflow(ctx context.Context, id string, gatewayResult payment.OutflowResult, at time.Time) (payment.Outflow, error) {
	if gatewayResult.Status != payment.OutflowResultSucceeded && gatewayResult.Status != payment.OutflowResultDefinitivelyFailed {
		return payment.Outflow{}, payment.ErrValidation
	}
	initial, err := r.GetOutflow(ctx, id)
	if err != nil {
		return payment.Outflow{}, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return payment.Outflow{}, err
	}
	defer tx.Rollback()
	var walletID string
	if err = tx.QueryRowContext(ctx, "SELECT id FROM wallets WHERE user_id=? FOR UPDATE", initial.UserID).Scan(&walletID); err != nil {
		return payment.Outflow{}, err
	}
	o, err := scanOutflow(tx.QueryRowContext(ctx, outflowSelect+" FOR UPDATE", id))
	if err != nil {
		return payment.Outflow{}, err
	}
	if err = payment.ValidateOutflowResult(o, gatewayResult); err != nil {
		return payment.Outflow{}, err
	}
	target := payment.OutflowSucceeded
	if gatewayResult.Status == payment.OutflowResultDefinitivelyFailed {
		target = payment.OutflowFailed
	}
	if o.State == target {
		return o, nil
	}
	if o.State != payment.OutflowUnknown {
		return payment.Outflow{}, payment.ErrInvalidStatus
	}

	kind := wallet.TransactionOutflow
	if target == payment.OutflowFailed {
		kind = wallet.TransactionUnfreeze
	}
	source := wallet.FundingSourceOther
	if o.Kind == payment.OutflowRefund {
		source = wallet.FundingSourceRefund
	}
	_, err = walletrepo.New(r.db).ApplyMutationTx(ctx, tx, wallet.Mutation{
		WriteCommand: wallet.WriteCommand{
			UserID: o.UserID, TransactionNo: "outflow:" + id + ":resolve",
			Type: kind, Amount: o.Amount, Sources: o.Sources, FundingSource: source,
			RelatedTransactionID: &o.FreezeTransactionID,
		},
		TransactionID: payment.OutflowID(id, "resolve"),
		OutboxEventID: payment.OutflowID(id, "resolve-outbox"),
		CreatedAt:     at,
	})
	if err != nil {
		return payment.Outflow{}, err
	}
	updated, err := tx.ExecContext(ctx, "UPDATE payment_outflows SET status=?,updated_at=? WHERE id=? AND status='unknown'", target, at, id)
	if err != nil {
		return payment.Outflow{}, err
	}
	affected, err := updated.RowsAffected()
	if err != nil {
		return payment.Outflow{}, err
	}
	if affected != 1 {
		return payment.Outflow{}, payment.ErrInvalidStatus
	}
	o.State = target
	o.UpdatedAt = at
	if err = r.commitOutflow(tx); err != nil {
		persisted, readErr := r.readCommittedOutflow(ctx, o, target)
		if readErr == nil {
			return persisted, nil
		}
		return payment.Outflow{}, err
	}
	return o, nil
}

func (r *Repository) readCommittedOutflow(ctx context.Context, expected payment.Outflow, expectedState payment.OutflowState) (payment.Outflow, error) {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	persisted, err := r.GetOutflow(readCtx, expected.ID)
	if err != nil {
		return payment.Outflow{}, err
	}
	if persisted.State != expectedState || !payment.SameOutflow(persisted, expected) || persisted.Sources != expected.Sources || persisted.FreezeTransactionID != expected.FreezeTransactionID {
		return payment.Outflow{}, payment.ErrInvalidStatus
	}

	transactionNo := "outflow:" + expected.ID + ":freeze"
	transactionID := expected.FreezeTransactionID
	typeName := wallet.TransactionFreeze
	expectedAmount := -expected.Amount
	relatedTransactionID := ""
	if expectedState == payment.OutflowSucceeded || expectedState == payment.OutflowFailed {
		transactionNo = "outflow:" + expected.ID + ":resolve"
		transactionID = payment.OutflowID(expected.ID, "resolve")
		typeName = wallet.TransactionOutflow
		if expectedState == payment.OutflowFailed {
			typeName = wallet.TransactionUnfreeze
			expectedAmount = expected.Amount
		}
		relatedTransactionID = expected.FreezeTransactionID
	}

	var actualID, userID, actualNo, actualType, amountRaw, actualRelatedID string
	if err = r.db.QueryRowContext(readCtx, `SELECT id,user_id,transaction_no,type,CAST(amount AS CHAR),COALESCE(related_transaction_id,'') FROM transactions WHERE transaction_no=?`, transactionNo).
		Scan(&actualID, &userID, &actualNo, &actualType, &amountRaw, &actualRelatedID); err != nil {
		return payment.Outflow{}, err
	}
	amount, err := wallet.ParseAmount(amountRaw)
	if err != nil || actualID != transactionID || userID != expected.UserID || actualNo != transactionNo || actualType != string(typeName) || amount != expectedAmount || actualRelatedID != relatedTransactionID {
		return payment.Outflow{}, payment.ErrInvalidStatus
	}
	var outboxExists bool
	if err = r.db.QueryRowContext(readCtx, `SELECT EXISTS(SELECT 1 FROM outbox_events WHERE aggregate_type='wallet' AND event_type='wallet.balance.changed' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.transaction_id'))=?)`, actualID).Scan(&outboxExists); err != nil {
		return payment.Outflow{}, err
	}
	if !outboxExists {
		return payment.Outflow{}, payment.ErrInvalidStatus
	}
	return persisted, nil
}

func nullablePaymentMethod(value payment.PaymentMethod) any {
	if value == "" {
		return nil
	}
	return value
}
