package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/database"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

type Repository struct{ db *sql.DB }

type rowScanner interface{ Scan(...any) error }

const walletSelect = "SELECT id,user_id,CAST(balance AS CHAR),CAST(freeze_balance AS CHAR),CAST(promo_balance AS CHAR),CAST(rebate_eligible_balance AS CHAR),version,updated_at,CAST(recharge_frozen_balance AS CHAR),CAST(promo_frozen_balance AS CHAR) FROM wallets WHERE user_id=? LIMIT 1"
const transactionSelect = "SELECT id,user_id,wallet_id,type,balance_scope,CAST(amount AS CHAR),CAST(balance_after AS CHAR),CAST(freeze_balance_after AS CHAR),CAST(promo_balance_after AS CHAR),CAST(rebate_eligible_balance_after AS CHAR),funding_source,CAST(rebate_eligible_delta AS CHAR),CAST(rebate_basis_delta AS CHAR),rebate_business_date,transaction_no,related_order_id,related_log_id,related_transaction_id,created_at,sources,requested_sources FROM transactions"

func New(db *sql.DB) *Repository { return &Repository{db: db} }
func (r *Repository) GetByUser(ctx context.Context, userID string) (wallet.Wallet, error) {
	return scanWallet(r.db.QueryRowContext(ctx, walletSelect, userID))
}
func (r *Repository) ListTransactions(ctx context.Context, userID string, limit int, cursor *wallet.Cursor) ([]wallet.Transaction, error) {
	query := transactionSelect + " WHERE user_id=?"
	args := []any{userID}
	if cursor != nil {
		query += " AND (created_at<? OR (created_at=? AND id<?))"
		args = append(args, cursor.CreatedAt, cursor.CreatedAt, cursor.ID)
	}
	query += " ORDER BY created_at DESC,id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list wallet transactions: %w", err)
	}
	defer rows.Close()
	out := make([]wallet.Transaction, 0)
	for rows.Next() {
		item, err := scanTransaction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate wallet transactions: %w", err)
	}
	return out, nil
}

func (r *Repository) ApplyMutation(ctx context.Context, mutation wallet.Mutation) (wallet.ApplyResult, error) {
	m, err := wallet.NormalizeMutation(mutation)
	if err != nil {
		return wallet.ApplyResult{}, err
	}
	result, err := r.applyOnce(ctx, m)
	if err == nil || !isDuplicateKey(err) {
		return result, err
	}
	// Different wallets can race on the global transaction_no unique index.
	// The losing transaction is rolled back; resolve the committed row as a replay
	// or a semantic idempotency conflict.
	existing, findErr := r.TransactionByNo(ctx, m.TransactionNo)
	if findErr != nil {
		return wallet.ApplyResult{}, err
	}
	if !wallet.SameMutation(existing, m) {
		return wallet.ApplyResult{}, wallet.ErrIdempotencyConflict
	}
	current, findErr := r.GetByUser(ctx, m.UserID)
	if findErr != nil {
		return wallet.ApplyResult{}, findErr
	}
	return wallet.ApplyResult{Wallet: current, Transaction: existing, Idempotent: true}, nil
}

func (r *Repository) applyOnce(ctx context.Context, mutation wallet.Mutation) (result wallet.ApplyResult, err error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return wallet.ApplyResult{}, fmt.Errorf("begin wallet mutation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	result, err = r.ApplyMutationTx(ctx, tx, mutation)
	if err != nil {
		return result, err
	}
	if err = tx.Commit(); err != nil {
		return wallet.ApplyResult{}, err
	}
	return result, nil
}

// ApplyMutationTx keeps the wallet ledger and outbox in the caller's transaction.
// The caller owns commit and must roll back on any error.
func (r *Repository) ApplyMutationTx(ctx context.Context, tx *sql.Tx, mutation wallet.Mutation) (wallet.ApplyResult, error) {
	mutation, err := wallet.NormalizeMutation(mutation)
	if err != nil {
		return wallet.ApplyResult{}, err
	}
	current, err := scanWallet(tx.QueryRowContext(ctx, database.QueryForUpdate(walletSelect, database.DialectMySQL), mutation.UserID))
	if err != nil {
		return wallet.ApplyResult{}, err
	}

	existing, err := scanTransaction(tx.QueryRowContext(ctx, database.QueryForUpdate(transactionSelect+" WHERE transaction_no=? LIMIT 1", database.DialectMySQL), mutation.TransactionNo))
	if err == nil {
		if !wallet.SameMutation(existing, mutation) {
			return wallet.ApplyResult{}, wallet.ErrIdempotencyConflict
		}
		return wallet.ApplyResult{Wallet: current, Transaction: existing, Idempotent: true}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return wallet.ApplyResult{}, err
	}

	if mutation.Type == wallet.TransactionPromoConvert {
		if err := checkReferralConversionRisk(ctx, tx, mutation.UserID); err != nil {
			return wallet.ApplyResult{}, err
		}
	}
	if wallet.IsResolution(mutation) {
		if mutation.RelatedTransactionID==nil {return wallet.ApplyResult{},wallet.ErrValidation}
		original,e:=scanTransaction(tx.QueryRowContext(ctx,transactionSelect+" WHERE id=?",*mutation.RelatedTransactionID));if e!=nil{return wallet.ApplyResult{},e}
		rows,e:=tx.QueryContext(ctx,transactionSelect+" WHERE related_transaction_id=? AND type IN ('consume','unfreeze','freeze_refund','outflow')",*mutation.RelatedTransactionID);if e!=nil{return wallet.ApplyResult{},e}
		var resolved []wallet.Transaction
		for rows.Next(){item,e:=scanTransaction(rows);if e!=nil{rows.Close();return wallet.ApplyResult{},e};resolved=append(resolved,item)};e=rows.Err();rows.Close();if e!=nil{return wallet.ApplyResult{},e}
		if e=wallet.ValidateResolution(original,resolved,mutation);e!=nil{return wallet.ApplyResult{},e}
	}
	next, transaction, err := wallet.ApplyTransition(current, mutation)
	if err != nil {
		return wallet.ApplyResult{}, err
	}
	if err = r.allocateOrdersTx(ctx,tx,mutation,transaction); err != nil { return wallet.ApplyResult{},err }
	update, err := tx.ExecContext(ctx, "UPDATE wallets SET balance=?,freeze_balance=?,promo_balance=?,rebate_eligible_balance=?,version=version+1,updated_at=?,recharge_frozen_balance=?,promo_frozen_balance=? WHERE id=? AND user_id=? AND version=?", next.Balance.String(), next.FreezeBalance.String(), next.PromoBalance.String(), next.RebateEligibleBalance.String(), next.UpdatedAt, next.RechargeFrozenBalance.String(),next.PromoFrozenBalance.String(),current.ID, mutation.UserID, current.Version)
	if err != nil {
		return wallet.ApplyResult{}, fmt.Errorf("update wallet balance: %w", err)
	}
	affected, err := update.RowsAffected()
	if err != nil {
		return wallet.ApplyResult{}, fmt.Errorf("read wallet update count: %w", err)
	}
	if affected != 1 {
		return wallet.ApplyResult{}, wallet.ErrConcurrentUpdate
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO transactions(id,user_id,wallet_id,transaction_no,type,balance_scope,amount,balance_after,freeze_balance_after,promo_balance_after,rebate_eligible_balance_after,funding_source,rebate_eligible_delta,rebate_basis_delta,rebate_business_date,related_order_id,related_log_id,related_transaction_id,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		transaction.ID, transaction.UserID, transaction.WalletID, transaction.TransactionNo, transaction.Type, transaction.BalanceScope, transaction.Amount.String(), transaction.BalanceAfter.String(), transaction.FreezeBalanceAfter.String(), transaction.PromoBalanceAfter.String(), transaction.RebateEligibleBalanceAfter.String(), nullableFundingSource(transaction.FundingSource), transaction.RebateEligibleDelta.String(), transaction.RebateBasisDelta.String(), nullableDate(transaction.RebateBusinessDate), nullableID(transaction.RelatedOrderID), nullableID(transaction.RelatedLogID), nullableID(transaction.RelatedTransactionID), transaction.CreatedAt)
	if err != nil {
		return wallet.ApplyResult{}, fmt.Errorf("insert wallet transaction: %w", err)
	}
	sources,_:=json.Marshal(transaction.Sources)
	requested,_:=json.Marshal(transaction.RequestedSources)
	if _,err=tx.ExecContext(ctx,"UPDATE transactions SET sources=?,requested_sources=? WHERE id=?",sources,requested,transaction.ID);err!=nil { return wallet.ApplyResult{},err }
	payload, err := json.Marshal(map[string]any{
		"user_id": mutation.UserID, "wallet_id": current.ID, "transaction_id": transaction.ID,
		"transaction_no": transaction.TransactionNo, "balance": next.SpendableBalance().String(),
		"freeze_balance": next.FreezeBalance.String(), "promo_balance": next.PromoBalance.String(), "version": next.Version,
	})
	if err != nil {
		return wallet.ApplyResult{}, fmt.Errorf("marshal wallet outbox payload: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,created_at) VALUES(?,'wallet',?,'wallet.balance.changed',?,'pending',0,?,?)`, mutation.OutboxEventID, current.ID, payload, mutation.CreatedAt, mutation.CreatedAt)
	if err != nil {
		return wallet.ApplyResult{}, fmt.Errorf("insert wallet outbox event: %w", err)
	}
	if mutation.Admin != nil {
		before, marshalErr := json.Marshal(map[string]any{"balance": current.Balance.String(), "freeze_balance": current.FreezeBalance.String(), "version": current.Version})
		if marshalErr != nil {
			return wallet.ApplyResult{}, fmt.Errorf("marshal wallet audit before: %w", marshalErr)
		}
		after, marshalErr := json.Marshal(map[string]any{"balance": next.Balance.String(), "freeze_balance": next.FreezeBalance.String(), "version": next.Version, "transaction_no": transaction.TransactionNo, "amount": transaction.Amount.String()})
		if marshalErr != nil {
			return wallet.ApplyResult{}, fmt.Errorf("marshal wallet audit after: %w", marshalErr)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,idempotency_key,outcome,resource_version,before_json,after_json,request_id,ip,created_at) VALUES(?,?,'wallet.adjust','wallet',?,?,?,'succeeded',?,?,?,?,?,?)`, mutation.Admin.ActorUserID, mutation.Admin.ActorRole, current.ID, mutation.Admin.Reason, transaction.TransactionNo, next.Version, before, after, nullableText(mutation.Admin.RequestID), nullableText(mutation.Admin.IP), mutation.CreatedAt)
		if err != nil {
			return wallet.ApplyResult{}, fmt.Errorf("insert wallet audit: %w", err)
		}
	}
	return wallet.ApplyResult{Wallet: next, Transaction: transaction}, nil
}

func (r *Repository) TransactionByNo(ctx context.Context, transactionNo string) (wallet.Transaction, error) {
	return scanTransaction(r.db.QueryRowContext(ctx, transactionSelect+" WHERE transaction_no=? LIMIT 1", transactionNo))
}

func scanWallet(row rowScanner) (wallet.Wallet, error) {
	var value wallet.Wallet
	var balance, freeze, promo, eligible,rechargeFrozen,promoFrozen string
	err := row.Scan(&value.ID, &value.UserID, &balance, &freeze, &promo, &eligible, &value.Version, &value.UpdatedAt,&rechargeFrozen,&promoFrozen)
	if errors.Is(err, sql.ErrNoRows) {
		return wallet.Wallet{}, wallet.ErrNotFound
	}
	if err != nil {
		return wallet.Wallet{}, fmt.Errorf("scan wallet: %w", err)
	}
	value.Balance, err = wallet.ParseAmount(balance)
	if err != nil {
		return wallet.Wallet{}, fmt.Errorf("parse wallet balance: %w", err)
	}
	value.FreezeBalance, err = wallet.ParseAmount(freeze)
	if err != nil {
		return wallet.Wallet{}, fmt.Errorf("parse frozen balance: %w", err)
	}
	value.PromoBalance, err = wallet.ParseAmount(promo)
	if err != nil {
		return wallet.Wallet{}, fmt.Errorf("parse wallet promo balance: %w", err)
	}
	value.RebateEligibleBalance, err = wallet.ParseAmount(eligible)
	if err != nil {
		return wallet.Wallet{}, fmt.Errorf("parse wallet eligible balance: %w", err)
	}
	value.RechargeFrozenBalance,err=wallet.ParseAmount(rechargeFrozen);if err!=nil{return wallet.Wallet{},err}
	value.PromoFrozenBalance,err=wallet.ParseAmount(promoFrozen);if err!=nil{return wallet.Wallet{},err}
	return value, nil
}

func scanTransaction(row rowScanner) (wallet.Transaction, error) {
	var item wallet.Transaction
	var amount, balance, freeze, promo, eligible, eligibleDelta, basisDelta string
	var orderID, logID, relatedTx, funding sql.NullString
	var businessDate sql.NullTime
	var sources,requested []byte
	err := row.Scan(&item.ID, &item.UserID, &item.WalletID, &item.Type, &item.BalanceScope, &amount, &balance, &freeze, &promo, &eligible, &funding, &eligibleDelta, &basisDelta, &businessDate, &item.TransactionNo, &orderID, &logID, &relatedTx, &item.CreatedAt,&sources,&requested)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return wallet.Transaction{}, sql.ErrNoRows
		}
		return wallet.Transaction{}, fmt.Errorf("scan wallet transaction: %w", err)
	}
	item.Amount, err = wallet.ParseAmount(amount)
	if err != nil {
		return wallet.Transaction{}, fmt.Errorf("parse transaction amount: %w", err)
	}
	if len(sources)>0 { if err=json.Unmarshal(sources,&item.Sources);err!=nil{return wallet.Transaction{},err} }
	if len(requested)>0 { if err=json.Unmarshal(requested,&item.RequestedSources);err!=nil{return wallet.Transaction{},err} }
	item.BalanceAfter, err = wallet.ParseAmount(balance)
	if err != nil {
		return wallet.Transaction{}, fmt.Errorf("parse transaction balance: %w", err)
	}
	item.FreezeBalanceAfter, err = wallet.ParseAmount(freeze)
	if err != nil {
		return wallet.Transaction{}, fmt.Errorf("parse transaction frozen balance: %w", err)
	}
	item.PromoBalanceAfter, err = wallet.ParseAmount(promo)
	if err != nil {
		return wallet.Transaction{}, fmt.Errorf("parse transaction promo balance: %w", err)
	}
	item.RebateEligibleBalanceAfter, err = wallet.ParseAmount(eligible)
	if err != nil {
		return wallet.Transaction{}, fmt.Errorf("parse transaction eligible balance: %w", err)
	}
	if funding.Valid {
		item.FundingSource = wallet.FundingSource(funding.String)
	}
	item.RebateEligibleDelta, err = wallet.ParseAmount(eligibleDelta)
	if err != nil {
		return wallet.Transaction{}, fmt.Errorf("parse eligible delta: %w", err)
	}
	item.RebateBasisDelta, err = wallet.ParseAmount(basisDelta)
	if err != nil {
		return wallet.Transaction{}, fmt.Errorf("parse basis delta: %w", err)
	}
	if businessDate.Valid {
		d := businessDate.Time
		item.RebateBusinessDate = &d
	}
	if orderID.Valid {
		item.RelatedOrderID = &orderID.String
	}
	if logID.Valid {
		item.RelatedLogID = &logID.String
	}
	if relatedTx.Valid {
		item.RelatedTransactionID = &relatedTx.String
	}
	return item, nil
}

func nullableID(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}
func nullableFundingSource(value wallet.FundingSource) any {
	if value == "" {
		return nil
	}
	return value
}
func nullableDate(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.Format("2006-01-02")
}
func isDuplicateKey(err error) bool {
	var mysqlErr *mysqlDriver.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 && strings.Contains(strings.ToLower(mysqlErr.Message), "duplicate")
}

func nullableText(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}
