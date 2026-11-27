package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	authmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
)

type candidate struct {
	userID string
	amount wallet.Amount
}

type commissionState struct {
	pending, available, frozen, paid wallet.Amount
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	apply := flag.Bool("apply", false, "atomically move audited available commission into wallet rebate funds")
	flag.Parse()
	dsn := strings.TrimSpace(os.Getenv("MYSQL_DSN"))
	if dsn == "" {
		return fmt.Errorf("MYSQL_DSN is required")
	}
	db, err := authmysql.OpenMigrations(dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err = db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping mysql: %w", err)
	}
	if err = auditWalletHistory(ctx, db); err != nil {
		return err
	}
	if err = auditDailyFunding(ctx, db); err != nil {
		return err
	}
	candidates, err := auditCommission(ctx, db)
	if err != nil {
		return err
	}
	log.Printf("audit passed; commission accounts checked for migration: %d", len(candidates))
	if !*apply {
		return nil
	}
	if err = auditReceiptOwners(ctx, db); err != nil {
		return err
	}
	for _, item := range candidates {
		if err = migrateOne(ctx, db, item.userID); err != nil {
			return fmt.Errorf("migrate commission account %s: %w", item.userID, err)
		}
	}
	log.Printf("commission migration converged: %d", len(candidates))
	return nil
}

// auditWalletHistory replays every pre-0031 entry. It accepts only histories
// whose three source balances can be proved without guessing.
func auditWalletHistory(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT id,user_id,type,CAST(amount AS CHAR),CAST(balance_after AS CHAR),CAST(freeze_balance_after AS CHAR),CAST(promo_balance_after AS CHAR),CAST(rebate_eligible_balance_after AS CHAR),COALESCE(funding_source,''),COALESCE(related_order_id,'') FROM transactions ORDER BY user_id,created_at,id`)
	if err != nil {
		return fmt.Errorf("read wallet history: %w", err)
	}
	defer rows.Close()
	states := make(map[string]wallet.SourceAmounts)
	var unsupported []string
	var failureCount int
	for rows.Next() {
		var id, userID, kind, amountRaw, balanceRaw, freezeRaw, promoRaw, eligibleRaw, source, orderID string
		if err = rows.Scan(&id, &userID, &kind, &amountRaw, &balanceRaw, &freezeRaw, &promoRaw, &eligibleRaw, &source, &orderID); err != nil {
			return err
		}
		amount, e := wallet.ParseAmount(amountRaw)
		if e != nil || amount < 0 {
			failureCount++
			unsupported = appendIssue(unsupported, "invalid_amount", id)
			continue
		}
		state := states[userID]
		switch wallet.TransactionType(kind) {
		case wallet.TransactionRecharge:
			if source == string(wallet.FundingSourcePayment) {
				if e = auditPaymentOrder(ctx, db, userID, orderID, amount); e != nil {
					failureCount++
					unsupported = appendIssue(unsupported, "unproved_payment_recharge", id)
					continue
				}
				state.Recharge += amount
			} else {
				state.Activity += amount
			}
		case wallet.TransactionAdjust:
			state.Activity += amount
		case wallet.TransactionPromoCredit:
			state.Rebate += amount
		default:
			failureCount++
			unsupported = appendIssue(unsupported, "unreconstructable_"+kind, id)
			continue
		}
		if !state.Valid() {
			failureCount++
			unsupported = appendIssue(unsupported, "source_total_out_of_range", id)
			continue
		}
		balance, e1 := wallet.ParseAmount(balanceRaw)
		freeze, e2 := wallet.ParseAmount(freezeRaw)
		promo, e3 := wallet.ParseAmount(promoRaw)
		eligible, e4 := wallet.ParseAmount(eligibleRaw)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || freeze != 0 || balance != state.Recharge+state.Activity || promo != state.Rebate || eligible != state.Recharge {
			failureCount++
			unsupported = appendIssue(unsupported, "wallet_snapshot_mismatch", id)
			continue
		}
		states[userID] = state
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if failureCount != 0 {
		return fmt.Errorf("unsupported wallet history (%d; first rows: %s)", failureCount, strings.Join(unsupported, ", "))
	}
	if err = auditCurrentWallets(ctx, db, states); err != nil {
		return err
	}
	log.Printf("audit wallet_history: every transaction replayed (%d accounts)", len(states))
	return nil
}

func auditCurrentWallets(ctx context.Context, db *sql.DB, states map[string]wallet.SourceAmounts) error {
	rows, err := db.QueryContext(ctx, `SELECT user_id,CAST(balance AS CHAR),CAST(freeze_balance AS CHAR),CAST(promo_balance AS CHAR),CAST(rebate_eligible_balance AS CHAR) FROM wallets ORDER BY user_id`)
	if err != nil {
		return fmt.Errorf("read current wallets: %w", err)
	}
	defer rows.Close()
	seen := make(map[string]bool)
	var failures []string
	var failureCount int
	for rows.Next() {
		var userID, balanceRaw, freezeRaw, promoRaw, eligibleRaw string
		if err = rows.Scan(&userID, &balanceRaw, &freezeRaw, &promoRaw, &eligibleRaw); err != nil {
			return err
		}
		seen[userID] = true
		balance, e1 := wallet.ParseAmount(balanceRaw)
		freeze, e2 := wallet.ParseAmount(freezeRaw)
		promo, e3 := wallet.ParseAmount(promoRaw)
		eligible, e4 := wallet.ParseAmount(eligibleRaw)
		state := states[userID]
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || balance != state.Recharge+state.Activity || promo != state.Rebate || eligible != state.Recharge || freeze != 0 {
			failureCount++
			failures = appendIssue(failures, "current_wallet_mismatch", userID)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for userID := range states {
		if !seen[userID] {
			failureCount++
			failures = appendIssue(failures, "transaction_wallet_missing", userID)
		}
	}
	if failureCount != 0 {
		return fmt.Errorf("unsupported current wallets (%d; first accounts: %s)", failureCount, strings.Join(failures, ", "))
	}
	return nil
}

func auditPaymentOrder(ctx context.Context, db *sql.DB, userID, orderID string, amount wallet.Amount) error {
	if orderID == "" {
		return errors.New("missing order")
	}
	var storedUser, status, paymentMethod string
	var cents int64
	var transactionID sql.NullString
	var paidAt, creditedAt sql.NullTime
	err := db.QueryRowContext(ctx, `SELECT user_id,status,payment_method,amount,transaction_id,paid_at,credited_at FROM payment_orders WHERE id=?`, orderID).Scan(&storedUser, &status, &paymentMethod, &cents, &transactionID, &paidAt, &creditedAt)
	if err != nil {
		return err
	}
	if storedUser != userID || status != "credited" || (paymentMethod != "alipay" && paymentMethod != "wechat") || cents <= 0 || cents > int64(wallet.MaxAmount)/100 || wallet.Amount(cents)*100 != amount || !transactionID.Valid || strings.TrimSpace(transactionID.String) == "" || !paidAt.Valid || !creditedAt.Valid {
		return errors.New("order does not prove credited payment")
	}
	return nil
}

func auditDailyFunding(ctx context.Context, db *sql.DB) error {
	var unresolved int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM referral_daily_settlements WHERE status<>'settled'`).Scan(&unresolved); err != nil {
		return err
	}
	if unresolved != 0 {
		return fmt.Errorf("unsupported daily settlements: unresolved=%d", unresolved)
	}
	rows, err := db.QueryContext(ctx, `SELECT id,inviter_user_id,CAST(rebate_applied AS CHAR) FROM referral_daily_settlements WHERE status='settled' ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var failures []string
	var failureCount, count int
	for rows.Next() {
		var id, userID, raw string
		if err = rows.Scan(&id, &userID, &raw); err != nil {
			return err
		}
		count++
		applied, e := wallet.ParseAmount(raw)
		if e != nil {
			failureCount++
			failures = appendIssue(failures, "invalid_daily_amount", id)
			continue
		}
		var walletRaw, commissionRaw string
		e = db.QueryRowContext(ctx, `SELECT CAST(COALESCE(SUM(amount),0) AS CHAR) FROM transactions WHERE user_id=? AND type='promo_credit' AND transaction_no LIKE CONCAT('referral:credit:',?,':%')`, userID, id).Scan(&walletRaw)
		if e == nil {
			e = db.QueryRowContext(ctx, `SELECT CAST(COALESCE(SUM(amount),0) AS CHAR) FROM agent_commission_entries WHERE user_id=? AND type='release' AND related_daily_settlement_id=?`, userID, id).Scan(&commissionRaw)
		}
		walletAmount, e1 := wallet.ParseAmount(walletRaw)
		commissionAmount, e2 := wallet.ParseAmount(commissionRaw)
		if e != nil || e1 != nil || e2 != nil || walletAmount+commissionAmount != applied || (walletAmount != 0 && commissionAmount != 0) {
			failureCount++
			failures = appendIssue(failures, "daily_funding_mismatch", id)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if failureCount != 0 {
		return fmt.Errorf("unsupported settled daily funding (%d; first rows: %s)", failureCount, strings.Join(failures, ", "))
	}
	log.Printf("audit settled_daily_funding: every settled row checked (%d rows)", count)
	return nil
}

func auditCommission(ctx context.Context, db *sql.DB) ([]candidate, error) {
	var unresolved int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_withdrawal_requests WHERE status IN ('pending_review','approved')`).Scan(&unresolved); err != nil {
		return nil, err
	}
	if unresolved != 0 {
		return nil, fmt.Errorf("unsupported commission dataset: unresolved_withdrawal=%d", unresolved)
	}
	rows, err := db.QueryContext(ctx, `SELECT user_id,CAST(pending_amount AS CHAR),CAST(available_amount AS CHAR),CAST(frozen_amount AS CHAR),CAST(paid_amount AS CHAR),CAST(reversed_amount AS CHAR) FROM agent_commission_accounts ORDER BY user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []candidate
	var failures []string
	var failureCount int
	for rows.Next() {
		var userID, pendingRaw, availableRaw, frozenRaw, paidRaw, reversedRaw string
		if err = rows.Scan(&userID, &pendingRaw, &availableRaw, &frozenRaw, &paidRaw, &reversedRaw); err != nil {
			return nil, err
		}
		expected, e := parseCommissionState(pendingRaw, availableRaw, frozenRaw, paidRaw)
		reversed, re := wallet.ParseAmount(reversedRaw)
		if e != nil || re != nil || reversed != 0 {
			failureCount++
			failures = appendIssue(failures, "invalid_commission_account", userID)
			continue
		}
		actual, e := replayCommission(ctx, db, userID)
		if e != nil || actual != expected || expected.pending != 0 || expected.frozen != 0 {
			failureCount++
			failures = appendIssue(failures, "commission_ledger_mismatch", userID)
			continue
		}
		result = append(result, candidate{userID: userID, amount: expected.available})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if failureCount != 0 {
		return nil, fmt.Errorf("unsupported commission ledger (%d; first accounts: %s)", failureCount, strings.Join(failures, ", "))
	}
	return result, nil
}

func auditReceiptOwners(ctx context.Context, db *sql.DB) error {
	var count int64
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM three_fund_commission_migrations m LEFT JOIN agent_commission_accounts a ON a.user_id=m.user_id WHERE a.user_id IS NULL`).Scan(&count)
	if err != nil {
		return fmt.Errorf("audit migration receipt owners: %w", err)
	}
	if count != 0 {
		return fmt.Errorf("unsupported commission dataset: orphan_migration_receipt=%d", count)
	}
	return nil
}

type rowQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func replayCommission(ctx context.Context, q rowQueryer, userID string) (commissionState, error) {
	rows, err := q.QueryContext(ctx, `SELECT id,type,bucket,CAST(amount AS CHAR),CAST(pending_after AS CHAR),CAST(available_after AS CHAR),CAST(frozen_after AS CHAR),CAST(paid_after AS CHAR) FROM agent_commission_entries WHERE user_id=? ORDER BY created_at,id`, userID)
	if err != nil {
		return commissionState{}, err
	}
	defer rows.Close()
	var state commissionState
	for rows.Next() {
		var id, kind, bucket, amountRaw, pendingRaw, availableRaw, frozenRaw, paidRaw string
		if err = rows.Scan(&id, &kind, &bucket, &amountRaw, &pendingRaw, &availableRaw, &frozenRaw, &paidRaw); err != nil {
			return state, err
		}
		amount, e := wallet.ParseAmount(amountRaw)
		if e != nil || amount < 0 {
			return state, fmt.Errorf("invalid commission entry %s", id)
		}
		switch kind {
		case "release":
			if bucket != "available" || state.available > wallet.MaxAmount-amount {
				return state, fmt.Errorf("invalid release bucket %s", id)
			}
			state.available += amount
		case "freeze":
			if bucket != "available" || state.available < amount {
				return state, fmt.Errorf("invalid freeze %s", id)
			}
			state.available -= amount
			state.frozen += amount
		case "unfreeze":
			if bucket != "frozen" || state.frozen < amount || state.available > wallet.MaxAmount-amount {
				return state, fmt.Errorf("invalid unfreeze %s", id)
			}
			state.frozen -= amount
			state.available += amount
		case "payout":
			if bucket != "paid" || state.frozen < amount || state.paid > wallet.MaxAmount-amount {
				return state, fmt.Errorf("invalid payout %s", id)
			}
			state.frozen -= amount
			state.paid += amount
		case "migration":
			if bucket != "available" || state.available < amount {
				return state, fmt.Errorf("invalid migration %s", id)
			}
			state.available -= amount
		default:
			return state, fmt.Errorf("unsupported commission entry %s type %s", id, kind)
		}
		snapshot, e := parseCommissionState(pendingRaw, availableRaw, frozenRaw, paidRaw)
		if e != nil || snapshot != state {
			return state, fmt.Errorf("commission snapshot mismatch at %s", id)
		}
	}
	return state, rows.Err()
}

func parseCommissionState(raw ...string) (commissionState, error) {
	if len(raw) != 4 {
		return commissionState{}, errors.New("four commission amounts required")
	}
	values := make([]wallet.Amount, 4)
	for i := range raw {
		amount, err := wallet.ParseAmount(raw[i])
		if err != nil || amount < 0 {
			return commissionState{}, errors.New("invalid commission amount")
		}
		values[i] = amount
	}
	return commissionState{pending: values[0], available: values[1], frozen: values[2], paid: values[3]}, nil
}

func migrateOne(ctx context.Context, db *sql.DB, userID string) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 迁移先锁定未完成日结事实，再进入 wallet；禁止持有 wallet 后反向锁 daily。
	if err = ensureNoCommissionWork(ctx, tx, userID); err != nil {
		return err
	}
	var walletID string
	if err = tx.QueryRowContext(ctx, `SELECT id FROM wallets WHERE user_id=? FOR UPDATE`, userID).Scan(&walletID); err != nil {
		return err
	}
	var pendingRaw, availableRaw, frozenRaw, paidRaw, reversedRaw string
	if err = tx.QueryRowContext(ctx, `SELECT CAST(pending_amount AS CHAR),CAST(available_amount AS CHAR),CAST(frozen_amount AS CHAR),CAST(paid_amount AS CHAR),CAST(reversed_amount AS CHAR) FROM agent_commission_accounts WHERE user_id=? FOR UPDATE`, userID).Scan(&pendingRaw, &availableRaw, &frozenRaw, &paidRaw, &reversedRaw); err != nil {
		return err
	}
	current, err := parseCommissionState(pendingRaw, availableRaw, frozenRaw, paidRaw)
	if err != nil {
		return err
	}
	reversed, err := wallet.ParseAmount(reversedRaw)
	if err != nil || reversed != 0 {
		return errors.New("commission reversed amount cannot be proved")
	}
	var receiptAmount, receiptWalletTransactionID, receiptCommissionEntryID, receiptTransactionNo string
	receiptErr := tx.QueryRowContext(ctx, `SELECT CAST(amount AS CHAR),wallet_transaction_id,commission_entry_id,transaction_no FROM three_fund_commission_migrations WHERE user_id=? FOR UPDATE`, userID).Scan(&receiptAmount, &receiptWalletTransactionID, &receiptCommissionEntryID, &receiptTransactionNo)
	if receiptErr == nil {
		if current.pending != 0 || current.available != 0 || current.frozen != 0 {
			return errors.New("legacy commission owner changed after migration receipt")
		}
		if err = verifyMigrationReceipt(ctx, tx, userID, walletID, current, receiptAmount, receiptWalletTransactionID, receiptCommissionEntryID, receiptTransactionNo); err != nil {
			return err
		}
		return tx.Commit()
	}
	if !errors.Is(receiptErr, sql.ErrNoRows) {
		return receiptErr
	}
	if current.available == 0 {
		return tx.Commit()
	}
	replayed, err := replayCommission(ctx, tx, userID)
	if err != nil || replayed != current || current.pending != 0 || current.frozen != 0 || current.available <= 0 {
		return errors.New("commission ledger changed or is not migration-ready")
	}
	transactionNo := "commission-migration:" + userID
	at := time.Now().UTC()
	mutation := wallet.Mutation{
		WriteCommand:  wallet.WriteCommand{UserID: userID, TransactionNo: transactionNo, Type: wallet.TransactionPromoCredit, Amount: current.available, FundingSource: wallet.FundingSourceOther},
		TransactionID: stableID(transactionNo + ":transaction"), OutboxEventID: stableID(transactionNo + ":outbox"), CreatedAt: at,
	}
	result, err := walletmysql.New(db).ApplyMutationTx(ctx, tx, mutation)
	if err != nil {
		return err
	}
	if result.Idempotent {
		return errors.New("wallet migration transaction exists without migration receipt")
	}
	updated, err := tx.ExecContext(ctx, `UPDATE agent_commission_accounts SET available_amount=0,version=version+1,updated_at=? WHERE user_id=? AND available_amount=? AND pending_amount=0 AND frozen_amount=0`, at, userID, current.available.String())
	if err != nil {
		return err
	}
	changed, err := updated.RowsAffected()
	if err != nil || changed != 1 {
		return errors.New("commission owner changed concurrently")
	}
	entryID := stableID(transactionNo + ":commission-entry")
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_commission_entries(id,user_id,type,bucket,amount,pending_after,available_after,frozen_after,paid_after,transaction_no,created_at) VALUES(?,?,'migration','available',?,0,0,0,?,?,?)`, entryID, userID, current.available.String(), current.paid.String(), transactionNo, at)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO three_fund_commission_migrations(user_id,amount,wallet_transaction_id,commission_entry_id,transaction_no,migrated_at) VALUES(?,?,?,?,?,?)`, userID, current.available.String(), result.Transaction.ID, entryID, transactionNo, at)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func verifyMigrationReceipt(ctx context.Context, tx *sql.Tx, userID, walletID string, current commissionState, amountRaw, walletTransactionID, commissionEntryID, transactionNo string) error {
	amount, err := wallet.ParseAmount(amountRaw)
	if err != nil || amount <= 0 || transactionNo != "commission-migration:"+userID || walletTransactionID != stableID(transactionNo+":transaction") || commissionEntryID != stableID(transactionNo+":commission-entry") {
		return errors.New("invalid commission migration receipt")
	}
	replayed, err := replayCommission(ctx, tx, userID)
	if err != nil || replayed != current {
		return errors.New("commission ledger drift after migration receipt")
	}
	var transactionUserID, transactionWalletID, storedNo, kind, storedAmount, source string
	if err = tx.QueryRowContext(ctx, `SELECT user_id,wallet_id,transaction_no,type,CAST(amount AS CHAR),COALESCE(funding_source,'') FROM transactions WHERE id=? FOR UPDATE`, walletTransactionID).Scan(&transactionUserID, &transactionWalletID, &storedNo, &kind, &storedAmount, &source); err != nil {
		return fmt.Errorf("read migration wallet transaction: %w", err)
	}
	walletAmount, parseErr := wallet.ParseAmount(storedAmount)
	if parseErr != nil || transactionUserID != userID || transactionWalletID != walletID || storedNo != transactionNo || kind != string(wallet.TransactionPromoCredit) || source != string(wallet.FundingSourceOther) || walletAmount != amount {
		return errors.New("wallet transaction does not match commission migration receipt")
	}
	var entryUserID, entryKind, entryBucket, entryAmount, entryPending, entryAvailable, entryFrozen, entryPaid, entryNo string
	if err = tx.QueryRowContext(ctx, `SELECT user_id,type,bucket,CAST(amount AS CHAR),CAST(pending_after AS CHAR),CAST(available_after AS CHAR),CAST(frozen_after AS CHAR),CAST(paid_after AS CHAR),transaction_no FROM agent_commission_entries WHERE id=? FOR UPDATE`, commissionEntryID).Scan(&entryUserID, &entryKind, &entryBucket, &entryAmount, &entryPending, &entryAvailable, &entryFrozen, &entryPaid, &entryNo); err != nil {
		return fmt.Errorf("read migration commission entry: %w", err)
	}
	entryValue, entryErr := wallet.ParseAmount(entryAmount)
	snapshot, snapshotErr := parseCommissionState(entryPending, entryAvailable, entryFrozen, entryPaid)
	if entryErr != nil || snapshotErr != nil || entryUserID != userID || entryKind != "migration" || entryBucket != "available" || entryNo != transactionNo || entryValue != amount || snapshot != current {
		return errors.New("commission entry does not match migration receipt")
	}
	return nil
}

func ensureNoCommissionWork(ctx context.Context, tx *sql.Tx, userID string) error {
	var count int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_withdrawal_requests WHERE user_id=? AND status IN ('pending_review','approved') FOR UPDATE`, userID).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return errors.New("unresolved withdrawal")
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM referral_daily_settlements WHERE inviter_user_id=? AND status<>'settled' FOR UPDATE`, userID).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return errors.New("unresolved daily settlement")
	}
	return nil
}

func appendIssue(items []string, category, id string) []string {
	if len(items) < 20 {
		items = append(items, category+":"+id)
	}
	return items
}

func stableID(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:16])
}
