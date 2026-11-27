package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
)

type Repository struct {
	db                *sql.DB
	commitOutflowHook func(*sql.Tx) error
}

func New(db *sql.DB) *Repository { return &Repository{db: db} }

const orderColumns = `id,user_id,order_no,payment_method,payment_channel,amount,status,payment_url,transaction_id,paid_at,credited_at,expire_at,created_at,updated_at,callback_data,failure_message,business_type,COALESCE(recharge_code_id,''),COALESCE(public_token_hash,'')`

func (r *Repository) CreditPaidOrder(ctx context.Context, command payment.CreditPaidOrderCommand) (payment.Order, error) {
	if command.OrderNo == "" || command.At.IsZero() {
		return payment.Order{}, payment.ErrValidation
	}
	candidate, err := r.GetByOrderNo(ctx, command.OrderNo)
	if err != nil {
		return payment.Order{}, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return payment.Order{}, fmt.Errorf("begin paid order credit: %w", err)
	}
	defer tx.Rollback()
	var walletID string
	if err = tx.QueryRowContext(ctx, `SELECT id FROM wallets WHERE user_id=? FOR UPDATE`, candidate.UserID).Scan(&walletID); err != nil {
		return payment.Order{}, fmt.Errorf("lock payment wallet: %w", err)
	}
	order, err := scanOrder(tx.QueryRowContext(ctx, `SELECT `+orderColumns+` FROM payment_orders WHERE order_no=? FOR UPDATE`, command.OrderNo))
	if err != nil {
		return payment.Order{}, err
	}
	if order.UserID != candidate.UserID || (order.Status != payment.StatusPaid && order.Status != payment.StatusCredited) {
		return payment.Order{}, payment.ErrInvalidStatus
	}
	mutation, err := payment.PaidOrderMutation(order, command.At)
	if err != nil {
		return payment.Order{}, err
	}
	if order.Status == payment.StatusCredited {
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM transactions WHERE transaction_no=?)`, mutation.TransactionNo).Scan(&exists); err != nil {
			return payment.Order{}, err
		}
		if !exists {
			return payment.Order{}, payment.ErrInvalidStatus
		}
	}
	applied, err := walletmysql.New(r.db).ApplyMutationTx(ctx, tx, mutation)
	if err != nil {
		return payment.Order{}, fmt.Errorf("apply paid order wallet mutation: %w", err)
	}
	if !validPaidSources(applied.Transaction.Sources, applied.Transaction.RebateEligibleDelta, applied.Transaction.RebateBasisDelta, mutation) {
		return payment.Order{}, payment.ErrInvalidStatus
	}
	if order.Status == payment.StatusCredited && !applied.Idempotent {
		return payment.Order{}, payment.ErrInvalidStatus
	}
	if err = verifyOrderFunds(ctx, tx, order, mutation); err != nil {
		return payment.Order{}, err
	}
	if order.Status == payment.StatusPaid {
		creditedAt := applied.Transaction.CreatedAt.UTC()
		update, updateErr := tx.ExecContext(ctx, `UPDATE payment_orders SET status='credited',credited_at=?,updated_at=? WHERE id=? AND status='paid'`, creditedAt, creditedAt, order.ID)
		if updateErr != nil {
			return payment.Order{}, fmt.Errorf("mark paid order credited: %w", updateErr)
		}
		changed, changedErr := update.RowsAffected()
		if changedErr != nil {
			return payment.Order{}, changedErr
		}
		if changed != 1 {
			return payment.Order{}, payment.ErrInvalidStatus
		}
		order.Status = payment.StatusCredited
		order.CreditedAt = &creditedAt
		order.UpdatedAt = creditedAt
	}
	if err = tx.Commit(); err != nil {
		if persisted, verifyErr := r.readCommittedPaidOrder(ctx, order, mutation); verifyErr == nil {
			return persisted, nil
		}
		return payment.Order{}, fmt.Errorf("commit paid order credit: %w", err)
	}
	return order, nil
}

func (r *Repository) readCommittedPaidOrder(ctx context.Context, expected payment.Order, mutation wallet.Mutation) (payment.Order, error) {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	persisted, err := r.GetByOrderNo(readCtx, expected.OrderNo)
	if err != nil {
		return payment.Order{}, err
	}
	if persisted.ID != expected.ID || persisted.UserID != expected.UserID || persisted.PaymentChannel != expected.PaymentChannel || persisted.PaymentMethod != expected.PaymentMethod || persisted.Amount != expected.Amount || persisted.BusinessType != expected.BusinessType || persisted.RechargeCodeID != expected.RechargeCodeID || persisted.PublicTokenHash != expected.PublicTokenHash || persisted.Status != payment.StatusCredited ||
		persisted.TransactionID == nil || expected.TransactionID == nil || *persisted.TransactionID != *expected.TransactionID || persisted.PaidAt == nil || expected.PaidAt == nil || !persisted.PaidAt.Equal(*expected.PaidAt) || persisted.CreditedAt == nil {
		return payment.Order{}, payment.ErrInvalidStatus
	}

	var transactionID, userID, transactionNo, kind, amountRaw, fundingSource, orderID, sourceRaw, eligibleRaw, basisRaw string
	if err = r.db.QueryRowContext(readCtx, `SELECT id,user_id,transaction_no,type,CAST(amount AS CHAR),COALESCE(funding_source,''),COALESCE(related_order_id,''),sources,CAST(rebate_eligible_delta AS CHAR),CAST(rebate_basis_delta AS CHAR) FROM transactions WHERE transaction_no=?`, mutation.TransactionNo).
		Scan(&transactionID, &userID, &transactionNo, &kind, &amountRaw, &fundingSource, &orderID, &sourceRaw, &eligibleRaw, &basisRaw); err != nil {
		return payment.Order{}, err
	}
	amount, err := wallet.ParseAmount(amountRaw)
	if err != nil || transactionID == "" || userID != mutation.UserID || transactionNo != mutation.TransactionNo || kind != string(wallet.TransactionRecharge) || amount != mutation.Amount || fundingSource != string(mutation.FundingSource) || mutation.RelatedOrderID == nil || orderID != *mutation.RelatedOrderID {
		return payment.Order{}, payment.ErrInvalidStatus
	}

	var sources wallet.SourceAmounts
	eligible, eligibleErr := wallet.ParseAmount(eligibleRaw)
	basis, basisErr := wallet.ParseAmount(basisRaw)
	if json.Unmarshal([]byte(sourceRaw), &sources) != nil || eligibleErr != nil || basisErr != nil || !validPaidSources(sources, eligible, basis, mutation) {
		return payment.Order{}, payment.ErrInvalidStatus
	}
	if err = verifyOrderFunds(readCtx, r.db, persisted, mutation); err != nil {
		return payment.Order{}, err
	}
	var outboxExists bool
	if err = r.db.QueryRowContext(readCtx, `SELECT EXISTS(SELECT 1 FROM outbox_events WHERE aggregate_type='wallet' AND event_type='wallet.balance.changed' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.transaction_id'))=?)`, transactionID).Scan(&outboxExists); err != nil {
		return payment.Order{}, err
	}
	if !outboxExists {
		return payment.Order{}, payment.ErrInvalidStatus
	}
	return persisted, nil
}

func validPaidSources(sources wallet.SourceAmounts, eligible, basis wallet.Amount, m wallet.Mutation) bool {
	expected := wallet.SourceAmounts{Recharge: m.Amount}
	expectedEligible := m.Amount
	if m.FundingSource == wallet.FundingSourceRedemptionCode {
		expected = wallet.SourceAmounts{Activity: m.Amount}
		expectedEligible = 0
	}
	return sources == expected && eligible == expectedEligible && basis == 0
}

type fundsReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func verifyOrderFunds(ctx context.Context, q fundsReader, order payment.Order, mutation wallet.Mutation) error {
	var fundsUserID, creditedRaw string
	err := q.QueryRowContext(ctx, `SELECT user_id,CAST(credited_amount AS CHAR) FROM payment_order_funds WHERE order_id=?`, order.ID).Scan(&fundsUserID, &creditedRaw)
	if mutation.FundingSource == wallet.FundingSourceRedemptionCode {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return payment.ErrInvalidStatus
	}
	if err != nil {
		return fmt.Errorf("read paid order funds: %w", err)
	}
	credited, err := wallet.ParseAmount(creditedRaw)
	if err != nil || fundsUserID != order.UserID || credited != mutation.Amount {
		return payment.ErrInvalidStatus
	}
	return nil
}
func (r *Repository) Create(ctx context.Context, o payment.Order) error {
	if o.BusinessType == "" {
		o.BusinessType = "recharge"
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if o.BusinessType == "recharge_code" {
		var status string
		if err = tx.QueryRowContext(ctx, `SELECT status FROM users WHERE id=? FOR UPDATE`, o.UserID).Scan(&status); err != nil {
			return err
		}
		if status != "active" {
			return payment.ErrForbidden
		}
		var owner string
		if err = tx.QueryRowContext(ctx, `SELECT user_id FROM recharge_codes WHERE id=? AND status='active' FOR UPDATE`, o.RechargeCodeID).Scan(&owner); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return payment.ErrForbidden
			}
			return err
		}
		if owner != o.UserID {
			return payment.ErrForbidden
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO payment_orders (id,user_id,order_no,payment_method,payment_channel,amount,status,payment_url,transaction_id,paid_at,credited_at,expire_at,created_at,updated_at,callback_data,failure_message,business_type,recharge_code_id,public_token_hash) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, o.ID, o.UserID, o.OrderNo, nullString(string(o.PaymentMethod)), o.PaymentChannel, o.Amount, o.Status, nullString(o.PaymentURL), nil, nil, nil, o.ExpireAt.UTC(), o.CreatedAt.UTC(), o.UpdatedAt.UTC(), nil, nil, o.BusinessType, nullString(o.RechargeCodeID), nullString(o.PublicTokenHash))
	if err != nil {
		return fmt.Errorf("insert payment order: %w", err)
	}
	return tx.Commit()
}
func (r *Repository) SetPaymentURL(ctx context.Context, orderNo, url string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE payment_orders SET payment_url=?,updated_at=UTC_TIMESTAMP(6) WHERE order_no=? AND status='pending'`, url, orderNo)
	return r.expectChanged(ctx, res, err, orderNo, payment.StatusPending)
}
func (r *Repository) GetByOrderNo(ctx context.Context, orderNo string) (payment.Order, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+orderColumns+` FROM payment_orders WHERE order_no=?`, orderNo)
	return scanOrder(row)
}
func (r *Repository) ListByUser(ctx context.Context, userID string, page, pageSize int) ([]payment.Order, int, error) {
	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM payment_orders WHERE user_id=?`, userID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count payment orders: %w", err)
	}
	rows, err := r.db.QueryContext(ctx, `SELECT `+orderColumns+` FROM payment_orders WHERE user_id=? ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?`, userID, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, fmt.Errorf("list payment orders: %w", err)
	}
	defer rows.Close()
	orders := make([]payment.Order, 0)
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, 0, err
		}
		orders = append(orders, o)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate payment orders: %w", err)
	}
	return orders, total, nil
}

func (r *Repository) ListCreditedRecharges(ctx context.Context, userID string, limit int, cursor *payment.RechargeRecordCursor) ([]payment.RechargeRecord, error) {
	// 普通充值保留匹配资金事实校验；码充值只读取已到账订单，不创建可退款资金。
	query := `SELECT p.id,p.credited_at,CASE WHEN p.business_type='recharge_code' THEN CAST(CAST(p.amount/100 AS DECIMAL(12,4)) AS CHAR) ELSE CAST(f.credited_amount AS CHAR) END,p.business_type FROM payment_orders p LEFT JOIN payment_order_funds f ON f.order_id=p.id AND f.user_id=p.user_id AND f.credited_at=p.credited_at WHERE p.user_id=? AND p.status='credited' AND p.credited_at IS NOT NULL AND (p.business_type='recharge_code' OR (p.business_type='recharge' AND f.order_id IS NOT NULL))`
	args := []any{userID}
	if cursor != nil {
		query += ` AND (p.credited_at<? OR (p.credited_at=? AND p.id<?))`
		args = append(args, cursor.CreditedAt, cursor.CreditedAt, cursor.OrderID)
	}
	query += ` ORDER BY p.credited_at DESC,p.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list credited recharge records: %w", err)
	}
	defer rows.Close()
	items := make([]payment.RechargeRecord, 0)
	for rows.Next() {
		var item payment.RechargeRecord
		var amount string
		if err := rows.Scan(&item.OrderID, &item.CreditedAt, &amount, &item.Source); err != nil {
			return nil, fmt.Errorf("scan credited recharge record: %w", err)
		}
		item.Amount, err = wallet.ParseAmount(amount)
		if err != nil || item.Amount < 0 {
			return nil, payment.ErrInvalidStatus
		}
		item.CreditedAt = item.CreditedAt.UTC()
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate credited recharge records: %w", err)
	}
	return items, nil
}
func (r *Repository) MarkFailed(ctx context.Context, orderNo, message string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE payment_orders SET status='failed',failure_message=?,updated_at=UTC_TIMESTAMP(6) WHERE order_no=? AND status='pending'`, message, orderNo)
	return r.expectChanged(ctx, res, err, orderNo, payment.StatusFailed)
}
func (r *Repository) MarkPaid(ctx context.Context, orderNo, transactionID string, paidAt time.Time, raw string, method payment.PaymentMethod) error {
	if strings.TrimSpace(transactionID) == "" || paidAt.IsZero() || (method != payment.MethodAlipay && method != payment.MethodWechat) {
		return payment.ErrValidation
	}
	res, err := r.db.ExecContext(ctx, `UPDATE payment_orders SET status='paid',transaction_id=?,paid_at=?,callback_data=?,payment_method=?,updated_at=UTC_TIMESTAMP(6) WHERE order_no=? AND status='pending' AND (payment_method=? OR payment_channel=?)`, transactionID, paidAt.UTC(), nullString(raw), method, orderNo, method, payment.ChannelYouqianMain)
	if err != nil {
		return fmt.Errorf("mark payment paid: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 1 {
		return nil
	}
	o, getErr := r.GetByOrderNo(ctx, orderNo)
	if getErr != nil {
		return getErr
	}
	if (o.Status == payment.StatusPaid || o.Status == payment.StatusCredited) && o.TransactionID != nil && *o.TransactionID == transactionID && o.PaymentMethod == method {
		return nil
	}
	return payment.ErrInvalidStatus
}
func (r *Repository) MarkCancelled(ctx context.Context, orderNo string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE payment_orders SET status='cancelled',updated_at=UTC_TIMESTAMP(6) WHERE order_no=? AND status='pending'`, orderNo)
	return r.expectChanged(ctx, res, err, orderNo, payment.StatusCancelled)
}
func (r *Repository) MarkExpired(ctx context.Context, orderNo string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE payment_orders SET status='expired',updated_at=UTC_TIMESTAMP(6) WHERE order_no=? AND status='pending'`, orderNo)
	return r.expectChanged(ctx, res, err, orderNo, payment.StatusExpired)
}
func (r *Repository) expectChanged(ctx context.Context, res sql.Result, err error, orderNo string, target payment.OrderStatus) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 1 {
		return nil
	}
	o, getErr := r.GetByOrderNo(ctx, orderNo)
	if getErr != nil {
		return getErr
	}
	if o.Status == target {
		return nil
	}
	return payment.ErrInvalidStatus
}

type scanner interface{ Scan(...any) error }

func scanOrder(s scanner) (payment.Order, error) {
	var o payment.Order
	var status string
	var method, paymentURL, transactionID, callbackData, failureMessage sql.NullString
	var paidAt, creditedAt sql.NullTime
	err := s.Scan(&o.ID, &o.UserID, &o.OrderNo, &method, &o.PaymentChannel, &o.Amount, &status, &paymentURL, &transactionID, &paidAt, &creditedAt, &o.ExpireAt, &o.CreatedAt, &o.UpdatedAt, &callbackData, &failureMessage, &o.BusinessType, &o.RechargeCodeID, &o.PublicTokenHash)
	if errors.Is(err, sql.ErrNoRows) {
		return payment.Order{}, payment.ErrOrderNotFound
	}
	if err != nil {
		return payment.Order{}, fmt.Errorf("scan payment order: %w", err)
	}
	o.PaymentMethod = payment.PaymentMethod(method.String)
	o.Status = payment.OrderStatus(status)
	o.PaymentURL = paymentURL.String
	o.CallbackData = callbackData.String
	o.FailureMessage = failureMessage.String
	if transactionID.Valid {
		o.TransactionID = &transactionID.String
	}
	if paidAt.Valid {
		t := paidAt.Time.UTC()
		o.PaidAt = &t
	}
	if creditedAt.Valid {
		t := creditedAt.Time.UTC()
		o.CreditedAt = &t
	}
	o.ExpireAt = o.ExpireAt.UTC()
	o.CreatedAt = o.CreatedAt.UTC()
	o.UpdatedAt = o.UpdatedAt.UTC()
	return o, nil
}
func nullString(v string) any {
	if v == "" {
		return nil
	}
	return v
}
