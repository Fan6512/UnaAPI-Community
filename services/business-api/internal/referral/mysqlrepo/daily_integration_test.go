package mysqlrepo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletrepo "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	_ "github.com/go-sql-driver/mysql"
)

func dailyIntegrationHex(n int) string {
	b := make([]byte, (n+1)/2)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)[:n]
}

func cleanupDailyRetryTriggers(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	rows, err := db.QueryContext(ctx, `SELECT TRIGGER_NAME FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA=DATABASE() AND TRIGGER_NAME LIKE 'b3_retry_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if _, err := db.ExecContext(ctx, "DROP TRIGGER "+name); err != nil {
			t.Fatal(err)
		}
	}
}

// This test intentionally requires a migrated, disposable database. It is
// skipped in ordinary unit runs and must be run with MYSQL_TEST_DSN on MySQL 8.
func TestDailySettlementAtomicMySQL8(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.PingContext(context.Background()); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	cleanupDailyRetryTriggers(t, ctx, db)
	invited, inviter := "u"+dailyIntegrationHex(30), "i"+dailyIntegrationHex(30)
	walletInvited, walletInviter := "w"+dailyIntegrationHex(30), "w"+dailyIntegrationHex(30)
	ruleID, linkID := "r"+dailyIntegrationHex(30), "l"+dailyIntegrationHex(30)
	ruleVersion := "b3-" + dailyIntegrationHex(20)
	at := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	date := referral.BusinessDate("2026-09-10")
	sourceTxID := "t" + dailyIntegrationHex(30)

	if _, err = db.ExecContext(ctx, `INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'user','active','ready'),(?,?,?,'user','active','ready')`, invited, invited+"@test", "test", inviter, inviter+"@test", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1),(?,?,0,0,0,0,1)`, walletInvited, invited, walletInviter, inviter); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO referral_rules(id,version,user_rebate_rate_bps,agent_rebate_rate_bps,promo_max_discount_bps,withdraw_min_amount,withdraw_fee_type,withdraw_fee_fixed,withdraw_fee_rate_bps,default_payout_method,settlement_delay_days,daily_withdraw_count_limit,daily_withdraw_amount_limit,manual_review_threshold,status,effective_from,created_at,updated_at) VALUES(?,?,1000,1000,10000,0,'none',0,0,'alipay_manual',0,0,0,0,'active',?,?,?)`, ruleID, ruleVersion, at, at, at); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO referral_links(id,invited_user_id,inviter_user_id,inviter_role_snapshot,referral_code_snapshot,source,status,bound_at,updated_at) VALUES(?,?,?,'user',?,'register','active',?,?)`, linkID, invited, inviter, "b3-code", at, at); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO transactions(id,user_id,wallet_id,transaction_no,type,balance_scope,amount,balance_after,freeze_balance_after,promo_balance_after,rebate_eligible_balance_after,funding_source,rebate_eligible_delta,rebate_basis_delta,rebate_business_date,created_at) VALUES(?,?,?,?,'consume','available',70,0,0,0,0,'payment',0,70,?,?)`, sourceTxID, invited, walletInvited, "bill:b3-"+dailyIntegrationHex(48), date, at); err != nil {
		t.Fatal(err)
	}

	repo := New(db)
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- repo.SettleDailyAtomic(ctx, date, invited, at)
		}()
	}
	wg.Wait()
	close(results)
	for e := range results {
		if e != nil {
			t.Fatal(e)
		}
	}

	var promo, applied string
	if err := db.QueryRowContext(ctx, `SELECT promo_balance FROM wallets WHERE user_id=?`, inviter).Scan(&promo); err != nil {
		t.Fatal(err)
	}
	if promo != "7.0000" {
		t.Fatalf("promo=%s", promo)
	}
	if err := db.QueryRowContext(ctx, `SELECT rebate_applied FROM referral_daily_settlements WHERE invited_user_id=? AND business_date=?`, invited, date).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != "7.0000" {
		t.Fatalf("applied=%s", applied)
	}
	var credits int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM transactions WHERE user_id=? AND type='promo_credit'`, inviter).Scan(&credits); err != nil {
		t.Fatal(err)
	}
	if credits != 1 {
		t.Fatalf("credits=%d", credits)
	}

	// A competing worker must wait on the daily row lock and then observe the
	// already-applied target without creating another wallet effect.
	lockTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var settlementID string
	if err := lockTx.QueryRowContext(ctx, `SELECT id FROM referral_daily_settlements WHERE invited_user_id=? AND business_date=? FOR UPDATE`, invited, date).Scan(&settlementID); err != nil {
		t.Fatal(err)
	}
	settleDone := make(chan error, 1)
	go func() { settleDone <- repo.SettleDailyAtomic(ctx, date, invited, at) }()
	select {
	case e := <-settleDone:
		t.Fatalf("settlement bypassed FOR UPDATE: %v", e)
	case <-time.After(100 * time.Millisecond):
	}
	if err := lockTx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-settleDone; err != nil {
		t.Fatal(err)
	}

	// A wallet outbox failure rolls the wallet row and ledger insert back as a
	// single mutation transaction.
	collisionOutbox := "o" + dailyIntegrationHex(31)
	now := time.Now().UTC()
	if _, err = db.ExecContext(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,created_at) VALUES(?,?,?,'test.rollback',JSON_OBJECT(),'pending',0,?,?)`, collisionOutbox, "wallet", walletInviter, now, now); err != nil {
		t.Fatal(err)
	}
	beforePromo := promo
	_, err = walletrepo.New(db).ApplyMutation(ctx, wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: inviter, TransactionNo: "b3-rollback-" + dailyIntegrationHex(48), Type: wallet.TransactionPromoCredit, Amount: 10000, FundingSource: wallet.FundingSourceOther}, TransactionID: "t" + dailyIntegrationHex(31), OutboxEventID: collisionOutbox, CreatedAt: now})
	if err == nil {
		t.Fatal("expected outbox collision rollback")
	}
	var afterPromo string
	if err := db.QueryRowContext(ctx, `SELECT promo_balance FROM wallets WHERE user_id=?`, inviter).Scan(&afterPromo); err != nil {
		t.Fatal(err)
	}
	if afterPromo != beforePromo {
		t.Fatalf("rollback changed promo: before=%s after=%s", beforePromo, afterPromo)
	}
	// Commit succeeds but the caller receives an error. Independent recovery must
	// verify the daily row, stable wallet transaction, and its outbox as one fact.
	ambiguousBasisTx := "t" + dailyIntegrationHex(30)
	if _, err = db.ExecContext(ctx, `INSERT INTO transactions(id,user_id,wallet_id,transaction_no,type,balance_scope,amount,balance_after,freeze_balance_after,promo_balance_after,rebate_eligible_balance_after,funding_source,rebate_eligible_delta,rebate_basis_delta,rebate_business_date,created_at) VALUES(?,?,?,?,'consume','available',10,0,0,0,0,'payment',0,10,?,?)`, ambiguousBasisTx, invited, walletInvited, "bill:b3-ambiguous-"+dailyIntegrationHex(36), date, at); err != nil {
		t.Fatal(err)
	}
	repo.commitDailyHook = func(tx *sql.Tx) error {
		if err := tx.Commit(); err != nil {
			return err
		}
		return errors.New("injected ambiguous commit result")
	}
	if err = repo.SettleDailyAtomic(ctx, date, invited, at.Add(time.Hour)); err != nil {
		t.Fatalf("independent commit recovery: %v", err)
	}
	repo.commitDailyHook = nil
	var ambiguousSettlementID string
	if err = db.QueryRowContext(ctx, `SELECT id FROM referral_daily_settlements WHERE invited_user_id=? AND business_date=?`, invited, date).Scan(&ambiguousSettlementID); err != nil {
		t.Fatal(err)
	}
	ambiguousNo := "referral:credit:" + ambiguousSettlementID + ":8.0000"
	var recoveredEffects int
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM transactions t JOIN outbox_events o ON o.aggregate_type='wallet' AND o.aggregate_id=t.wallet_id AND JSON_UNQUOTE(JSON_EXTRACT(o.payload,'$.transaction_id'))=t.id WHERE t.user_id=? AND t.transaction_no=?`, inviter, ambiguousNo).Scan(&recoveredEffects); err != nil {
		t.Fatal(err)
	}
	if recoveredEffects != 1 {
		t.Fatalf("ambiguous commit evidence=%d", recoveredEffects)
	}

	// A later negative recomputation preserves the negative basis and lower
	// target, leaves the paid rebate untouched, and enters manual review.
	if _, err = db.ExecContext(ctx, `UPDATE transactions SET rebate_basis_delta=-90 WHERE id=?`, ambiguousBasisTx); err != nil {
		t.Fatal(err)
	}
	if err = repo.SettleDailyAtomic(ctx, date, invited, at.Add(90*time.Minute)); err == nil {
		t.Fatal("expected negative basis manual review")
	}
	var reviewStatus, reviewError, reviewBasis, reviewTarget, reviewApplied string
	if err = db.QueryRowContext(ctx, `SELECT status,last_error_code,CAST(basis_total AS CHAR),CAST(rebate_target AS CHAR),CAST(rebate_applied AS CHAR) FROM referral_daily_settlements WHERE invited_user_id=? AND business_date=?`, invited, date).Scan(&reviewStatus, &reviewError, &reviewBasis, &reviewTarget, &reviewApplied); err != nil {
		t.Fatal(err)
	}
	if reviewStatus != string(referral.DailyManualReview) || reviewError != referral.DailyErrorNegativeBasis || reviewBasis != "-20.0000" || reviewTarget != "8.0000" || reviewApplied != "8.0000" {
		t.Fatalf("manual review facts status=%s error=%s basis=%s target=%s applied=%s", reviewStatus, reviewError, reviewBasis, reviewTarget, reviewApplied)
	}
	var dailyRiskID, riskOriginalTransactionID string
	if err = db.QueryRowContext(ctx, `SELECT id,JSON_UNQUOTE(JSON_EXTRACT(reason,'$.original_transaction_id')) FROM referral_risk_events WHERE target_type='daily_settlement' AND target_id=? AND JSON_UNQUOTE(JSON_EXTRACT(reason,'$.risk_code'))=? ORDER BY created_at DESC LIMIT 1`, ambiguousSettlementID, referral.DailyErrorNegativeBasis).Scan(&dailyRiskID, &riskOriginalTransactionID); err != nil {
		t.Fatal(err)
	}
	if riskOriginalTransactionID != ambiguousBasisTx {
		t.Fatalf("risk original transaction=%s want=%s", riskOriginalTransactionID, ambiguousBasisTx)
	}

	// Releasing a daily risk must recompute after daily -> wallet -> risk locks.
	// A nonnegative basis whose target is below the amount already paid remains
	// in review and creates no reversal or outbox effect.
	if _, err = db.ExecContext(ctx, `UPDATE transactions SET rebate_basis_delta=-10 WHERE id=?`, ambiguousBasisTx); err != nil {
		t.Fatal(err)
	}
	var beforeNegativeEffects, beforeOutbox int
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM transactions WHERE user_id=? AND (amount<0 OR type='rebate_reverse')`, inviter).Scan(&beforeNegativeEffects); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox_events WHERE aggregate_type='wallet' AND aggregate_id=?`, walletInviter).Scan(&beforeOutbox); err != nil {
		t.Fatal(err)
	}
	resolvedRisk, err := repo.ResolveRiskEvent(ctx, dailyRiskID, "release", inviter, "recompute", at.Add(100*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if resolvedRisk.Status != referral.RiskEventReviewRequired {
		t.Fatalf("unsafe risk status=%s", resolvedRisk.Status)
	}
	if err = db.QueryRowContext(ctx, `SELECT status,last_error_code,CAST(basis_total AS CHAR),CAST(rebate_target AS CHAR),CAST(rebate_applied AS CHAR) FROM referral_daily_settlements WHERE id=?`, ambiguousSettlementID).Scan(&reviewStatus, &reviewError, &reviewBasis, &reviewTarget, &reviewApplied); err != nil {
		t.Fatal(err)
	}
	if reviewStatus != string(referral.DailyManualReview) || reviewError != referral.DailyErrorTargetBelowApplied || reviewBasis != "60.0000" || reviewTarget != "6.0000" || reviewApplied != "8.0000" {
		t.Fatalf("lower target facts status=%s error=%s basis=%s target=%s applied=%s", reviewStatus, reviewError, reviewBasis, reviewTarget, reviewApplied)
	}
	var reasonTarget, reasonApplied, reasonOverage string
	if err = db.QueryRowContext(ctx, `SELECT JSON_UNQUOTE(JSON_EXTRACT(reason,'$.rebate_target')),JSON_UNQUOTE(JSON_EXTRACT(reason,'$.rebate_applied')),JSON_UNQUOTE(JSON_EXTRACT(reason,'$.overage')) FROM referral_risk_events WHERE id=?`, dailyRiskID).Scan(&reasonTarget, &reasonApplied, &reasonOverage); err != nil {
		t.Fatal(err)
	}
	if reasonTarget != "6.0000" || reasonApplied != "8.0000" || reasonOverage != "2.0000" {
		t.Fatalf("risk facts target=%s applied=%s overage=%s", reasonTarget, reasonApplied, reasonOverage)
	}
	var afterNegativeEffects, afterOutbox int
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM transactions WHERE user_id=? AND (amount<0 OR type='rebate_reverse')`, inviter).Scan(&afterNegativeEffects); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox_events WHERE aggregate_type='wallet' AND aggregate_id=?`, walletInviter).Scan(&afterOutbox); err != nil {
		t.Fatal(err)
	}
	if afterNegativeEffects != beforeNegativeEffects || afterOutbox != beforeOutbox {
		t.Fatalf("unsafe release wrote money: negative/reversal %d->%d outbox %d->%d", beforeNegativeEffects, afterNegativeEffects, beforeOutbox, afterOutbox)
	}

	// Settlement and risk release take the same lock order. Under unsafe current
	// facts they must finish without deadlock and cannot leave risk released.
	concurrentCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	startConcurrent := make(chan struct{})
	concurrentResults := make(chan error, 2)
	go func() {
		<-startConcurrent
		concurrentResults <- repo.SettleDailyAtomic(concurrentCtx, date, invited, at.Add(110*time.Minute))
	}()
	go func() {
		<-startConcurrent
		_, resolveErr := repo.ResolveRiskEvent(concurrentCtx, dailyRiskID, "release", inviter, "concurrent recompute", at.Add(110*time.Minute))
		concurrentResults <- resolveErr
	}()
	close(startConcurrent)
	for i := 0; i < 2; i++ {
		select {
		case concurrentErr := <-concurrentResults:
			if concurrentErr != nil {
				t.Fatalf("concurrent daily/risk: %v", concurrentErr)
			}
		case <-concurrentCtx.Done():
			t.Fatalf("concurrent daily/risk deadlock: %v", concurrentCtx.Err())
		}
	}
	var finalDailyStatus, finalRiskStatus string
	if err = db.QueryRowContext(ctx, `SELECT d.status,e.status FROM referral_daily_settlements d JOIN referral_risk_events e ON e.target_type='daily_settlement' AND e.target_id=d.id WHERE d.id=? AND e.id=?`, ambiguousSettlementID, dailyRiskID).Scan(&finalDailyStatus, &finalRiskStatus); err != nil {
		t.Fatal(err)
	}
	if finalDailyStatus != string(referral.DailyManualReview) || finalRiskStatus != string(referral.RiskEventReviewRequired) {
		t.Fatalf("unsafe concurrent final daily=%s risk=%s", finalDailyStatus, finalRiskStatus)
	}
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM transactions WHERE user_id=? AND (amount<0 OR type='rebate_reverse')`, inviter).Scan(&afterNegativeEffects); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox_events WHERE aggregate_type='wallet' AND aggregate_id=?`, walletInviter).Scan(&afterOutbox); err != nil {
		t.Fatal(err)
	}
	if afterNegativeEffects != beforeNegativeEffects || afterOutbox != beforeOutbox {
		t.Fatalf("unsafe concurrency wrote money: negative/reversal %d->%d outbox %d->%d", beforeNegativeEffects, afterNegativeEffects, beforeOutbox, afterOutbox)
	}
	// A wallet failure rolls every money write back, but the settlement itself
	// must remain retryable with its original idempotency key. The disposable
	// MySQL8 database lets this test inject the failure at the outbox boundary.
	retryInvited, retryWallet, retryLink, retrySource := "u"+dailyIntegrationHex(30), "w"+dailyIntegrationHex(30), "l"+dailyIntegrationHex(30), "t"+dailyIntegrationHex(30)
	if _, err = db.ExecContext(ctx, `INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'user','active','ready')`, retryInvited, retryInvited+"@test", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1)`, retryWallet, retryInvited); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO referral_links(id,invited_user_id,inviter_user_id,inviter_role_snapshot,referral_code_snapshot,source,status,bound_at,updated_at) VALUES(?,?,?,'user',?,'register','active',?,?)`, retryLink, retryInvited, inviter, "b3-retry", at, at); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO transactions(id,user_id,wallet_id,transaction_no,type,balance_scope,amount,balance_after,freeze_balance_after,promo_balance_after,rebate_eligible_balance_after,funding_source,rebate_eligible_delta,rebate_basis_delta,rebate_business_date,created_at) VALUES(?,?,?,?,'consume','available',70,0,0,0,0,'payment',0,70,?,?)`, retrySource, retryInvited, retryWallet, "bill:b3-retry-"+dailyIntegrationHex(42), date, at); err != nil {
		t.Fatal(err)
	}
	trigger := "b3_retry_" + dailyIntegrationHex(16)
	if _, err = db.ExecContext(ctx, "CREATE TRIGGER "+trigger+" BEFORE INSERT ON outbox_events FOR EACH ROW BEGIN IF NEW.aggregate_type = 'wallet' AND NEW.aggregate_id = '"+walletInviter+"' AND NEW.event_type = 'wallet.balance.changed' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'b3 injected outbox failure'; END IF; END"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DROP TRIGGER IF EXISTS " + trigger) })
	if err = repo.SettleDailyAtomic(ctx, date, retryInvited, at.Add(2*time.Hour)); err == nil {
		t.Fatal("expected injected wallet failure")
	}
	var retryStatus, retryNo string
	if err = db.QueryRowContext(ctx, `SELECT status,COALESCE(pending_transaction_no,'') FROM referral_daily_settlements WHERE invited_user_id=? AND business_date=?`, retryInvited, date).Scan(&retryStatus, &retryNo); err != nil {
		t.Fatal(err)
	}
	if retryStatus != string(referral.DailyRetryableFailed) || retryNo == "" {
		t.Fatalf("retry state status=%s transaction=%q", retryStatus, retryNo)
	}
	if _, err = db.ExecContext(ctx, "DROP TRIGGER "+trigger); err != nil {
		t.Fatal(err)
	}
	if err = repo.SettleDailyAtomic(ctx, date, retryInvited, at.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var settledStatus, settledNo string
	if err = db.QueryRowContext(ctx, `SELECT status,COALESCE(pending_transaction_no,'') FROM referral_daily_settlements WHERE invited_user_id=? AND business_date=?`, retryInvited, date).Scan(&settledStatus, &settledNo); err != nil {
		t.Fatal(err)
	}
	if settledStatus != string(referral.DailySettled) || settledNo != "" {
		t.Fatalf("retry did not settle and clear pending transaction: status=%s first=%q final=%q", settledStatus, retryNo, settledNo)
	}
	var retryCredits int
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM transactions WHERE user_id=? AND transaction_no=?`, inviter, retryNo).Scan(&retryCredits); err != nil {
		t.Fatal(err)
	}
	if retryCredits != 1 {
		t.Fatalf("retry credits=%d", retryCredits)
	}

	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM transactions WHERE user_id=?`, retryInvited)
		_, _ = db.Exec(`DELETE FROM referral_daily_settlements WHERE invited_user_id=?`, retryInvited)
		_, _ = db.Exec(`DELETE FROM referral_links WHERE id=?`, retryLink)
		_, _ = db.Exec(`DELETE FROM wallets WHERE user_id=?`, retryInvited)
		_, _ = db.Exec(`DELETE FROM users WHERE id=?`, retryInvited)
		_, _ = db.Exec(`DELETE FROM outbox_events WHERE id=?`, collisionOutbox)
		_, _ = db.Exec(`DELETE FROM outbox_events WHERE aggregate_id=?`, walletInviter)
		_, _ = db.Exec(`DELETE FROM transactions WHERE user_id IN (?,?)`, invited, inviter)
		_, _ = db.Exec(`DELETE FROM referral_risk_events WHERE target_type='daily_settlement' AND target_id=?`, ambiguousSettlementID)
		_, _ = db.Exec(`DELETE FROM referral_daily_settlements WHERE invited_user_id=?`, invited)
		_, _ = db.Exec(`DELETE FROM referral_links WHERE id=?`, linkID)
		_, _ = db.Exec(`DELETE FROM referral_rules WHERE id=?`, ruleID)
		_, _ = db.Exec(`DELETE FROM wallets WHERE user_id IN (?,?)`, invited, inviter)
		_, _ = db.Exec(`DELETE FROM users WHERE id IN (?,?)`, invited, inviter)
	})
}
