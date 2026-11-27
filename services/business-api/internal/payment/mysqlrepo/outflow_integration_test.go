package mysqlrepo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
	referralmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
)

type integrationOutflowGateway struct {
	queryResult        payment.OutflowResult
	submitResult       payment.OutflowResult
	supportsIdempotent bool
	queryCalls         int
	submitCalls        int
	lastSubmitted      payment.Outflow
}

func (g *integrationOutflowGateway) Submit(_ context.Context, outflow payment.Outflow) (payment.OutflowResult, error) {
	g.submitCalls++
	g.lastSubmitted = outflow
	return g.submitResult, nil
}

func (g *integrationOutflowGateway) Query(_ context.Context, _ payment.Outflow) (payment.OutflowResult, error) {
	g.queryCalls++
	return g.queryResult, nil
}

func (g *integrationOutflowGateway) SupportsIdempotentSubmit() bool { return g.supportsIdempotent }

func TestOutflowMySQL8AtomicAccountingAndRecovery(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	ctx := context.Background()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		t.Fatal(err)
	}
	var databaseName, version string
	if err := db.QueryRowContext(ctx, "SELECT DATABASE(), VERSION()").Scan(&databaseName, &version); err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Logf("mysql database=%s version=%s", databaseName, version)
	if databaseName == "" || len(version) < 2 || version[0] != '8' {
		db.Close()
		t.Fatalf("expected authenticated MySQL 8 test database, got database=%q version=%q", databaseName, version)
	}

	userID := randomOutflowTestHex(32)
	walletID := randomOutflowTestHex(32)
	inviterID, inviterWalletID := randomOutflowTestHex(32), randomOutflowTestHex(32)
	linkID, ruleID := randomOutflowTestHex(32), randomOutflowTestHex(32)
	ruleVersion := "b53-" + randomOutflowTestHex(20)
	createdAt := time.Date(2026, 9, 15, 1, 2, 3, 0, time.UTC)
	if _, err := db.ExecContext(ctx, "INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'user','active','ready')", userID, userID+"@una.test", "integration-only"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version,recharge_frozen_balance,promo_frozen_balance) VALUES(?,?,0.0000,0.0000,0.0000,0.0000,1,0.0000,0.0000)", walletID, userID); err != nil {
		_, _ = db.ExecContext(ctx, "DELETE FROM users WHERE id=?", userID)
		db.Close()
		t.Fatal(err)
	}
	cleanup := func() {
		for _, item := range []struct {
			query string
			id    string
		}{
			{"DELETE FROM outbox_events WHERE aggregate_id=?", inviterWalletID},
			{"DELETE FROM transactions WHERE user_id=?", inviterID},
			{"DELETE FROM referral_daily_settlements WHERE invited_user_id=?", userID},
			{"DELETE FROM referral_links WHERE id=?", linkID},
			{"DELETE FROM referral_rules WHERE id=?", ruleID},
		} {
			if _, err := db.ExecContext(ctx, item.query, item.id); err != nil {
				t.Errorf("synthetic referral cleanup: %v", err)
			}
		}
		_, _ = db.ExecContext(ctx, "DELETE FROM outbox_events WHERE aggregate_id=?", walletID)
		_, _ = db.ExecContext(ctx, "DELETE FROM payment_outflows WHERE user_id=?", userID)
		_, _ = db.ExecContext(ctx, "DELETE FROM transactions WHERE user_id=?", userID)
		_, _ = db.ExecContext(ctx, "DELETE FROM payment_fund_allocations WHERE order_id IN (SELECT id FROM payment_orders WHERE user_id=?)", userID)
		_, _ = db.ExecContext(ctx, "DELETE FROM payment_order_funds WHERE user_id=?", userID)
		_, _ = db.ExecContext(ctx, "DELETE FROM payment_orders WHERE user_id=?", userID)
		_, _ = db.ExecContext(ctx, "DELETE FROM wallets WHERE id=? AND user_id=?", walletID, userID)
		_, _ = db.ExecContext(ctx, "DELETE FROM users WHERE id=?", userID)
		if _, err := db.ExecContext(ctx, "DELETE FROM wallets WHERE id=?", inviterWalletID); err != nil {
			t.Errorf("synthetic inviter wallet cleanup: %v", err)
		}
		if _, err := db.ExecContext(ctx, "DELETE FROM users WHERE id=?", inviterID); err != nil {
			t.Errorf("synthetic inviter cleanup: %v", err)
		}
		_ = db.Close()
	}
	t.Cleanup(cleanup)
	if _, err := db.ExecContext(ctx, "INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'user','active','ready')", inviterID, inviterID+"@una.test", "integration-only"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1)", inviterWalletID, inviterID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO referral_links(id,invited_user_id,inviter_user_id,inviter_role_snapshot,referral_code_snapshot,source,status,bound_at,updated_at) VALUES(?,?,?,'user',?,'register','active',?,?)", linkID, userID, inviterID, linkID, createdAt.Add(-24*time.Hour), createdAt.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO referral_rules(id,version,user_rebate_rate_bps,agent_rebate_rate_bps,promo_max_discount_bps,withdraw_min_amount,withdraw_fee_type,withdraw_fee_fixed,withdraw_fee_rate_bps,default_payout_method,settlement_delay_days,daily_withdraw_count_limit,daily_withdraw_amount_limit,manual_review_threshold,status,effective_from,created_at,updated_at) VALUES(?,?,1000,1000,10000,0,'none',0,0,'alipay_manual',0,0,0,0,'active',?,?,?)`, ruleID, ruleVersion, createdAt.Add(-24*time.Hour), createdAt.Add(-24*time.Hour), createdAt.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}

	orders := make([]payment.Order, 0, 8)
	for i, cents := range []int64{500, 500, 300, 300, 400, 400, 400, 100} {
		order := seedCreditedOrder(t, db, userID, cents, fmt.Sprintf("%d", i), createdAt.Add(time.Duration(i)*time.Minute))
		orders = append(orders, order)
	}
	day := createdAt
	walletService, err := wallet.NewService(walletmysql.New(db))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := walletService.CreditIneligible(ctx, wallet.WriteCommand{UserID: userID, TransactionNo: "integration-activity-" + randomOutflowTestHex(32), Amount: 10000, FundingSource: wallet.FundingSourceOther}); err != nil {
		t.Fatal(err)
	}
	consumed, err := walletService.Consume(ctx, wallet.WriteCommand{UserID: userID, TransactionNo: "integration-consume-" + randomOutflowTestHex(32), Amount: 30000, RelatedOrderID: &orders[0].ID, RebateBusinessDate: &day})
	if err != nil || consumed.Transaction.Sources != (wallet.SourceAmounts{Activity: 10000, Recharge: 20000}) || consumed.Transaction.RebateBasisDelta != 20000 {
		t.Fatalf("consume original recharge=%+v err=%v", consumed.Transaction, err)
	}
	daily := referralmysql.New(db)
	if err := daily.SettleDailyAtomic(ctx, referral.BusinessDate("2026-09-15"), userID, createdAt.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var rebate, dailyBasis, applied string
	if err := db.QueryRowContext(ctx, "SELECT CAST(promo_balance AS CHAR) FROM wallets WHERE id=?", inviterWalletID).Scan(&rebate); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT CAST(basis_total AS CHAR),CAST(rebate_applied AS CHAR) FROM referral_daily_settlements WHERE invited_user_id=? AND business_date='2026-09-15'", userID).Scan(&dailyBasis, &applied); err != nil {
		t.Fatal(err)
	}
	if rebate != "0.2000" || dailyBasis != "2.0000" || applied != "0.2000" {
		t.Fatalf("daily rebate balance=%s basis=%s applied=%s", rebate, dailyBasis, applied)
	}
	inviterWallet, err := wallet.NewService(walletmysql.New(db))
	if err != nil {
		t.Fatal(err)
	}
	rebateSpend, err := inviterWallet.Consume(ctx, wallet.WriteCommand{UserID: inviterID, TransactionNo: "integration-rebate-spend-" + randomOutflowTestHex(32), Amount: 1000, RebateBusinessDate: &day})
	if err != nil || rebateSpend.Transaction.Sources != (wallet.SourceAmounts{Rebate: 1000}) || rebateSpend.Transaction.RebateBasisDelta != 0 {
		t.Fatalf("rebate spending attribution=%+v err=%v", rebateSpend.Transaction, err)
	}
	repo := New(db)

	success := reserveOutflow(t, ctx, repo, userID, orders[7], 10000, createdAt.Add(10*time.Minute))
	successUnknown, claimed, err := repo.ClaimOutflow(ctx, success.ID, createdAt.Add(11*time.Minute))
	if err != nil || !claimed || successUnknown.State != payment.OutflowUnknown {
		t.Fatalf("claim success outflow=%+v claimed=%v err=%v", successUnknown, claimed, err)
	}
	successResult, err := repo.ResolveOutflow(ctx, success.ID, payment.ResultForOutflow(successUnknown, payment.OutflowResultSucceeded), createdAt.Add(12*time.Minute))
	if err != nil || successResult.State != payment.OutflowSucceeded {
		t.Fatalf("resolve success=%+v err=%v", successResult, err)
	}
	assertCommittedOutflowRead(t, repo, successResult, payment.OutflowSucceeded)

	failure := reserveOutflow(t, ctx, repo, userID, orders[1], 50000, createdAt.Add(20*time.Minute))
	failureUnknown, claimed, err := repo.ClaimOutflow(ctx, failure.ID, createdAt.Add(21*time.Minute))
	if err != nil || !claimed || failureUnknown.State != payment.OutflowUnknown {
		t.Fatalf("claim failure outflow=%+v claimed=%v err=%v", failureUnknown, claimed, err)
	}
	failureResult, err := repo.ResolveOutflow(ctx, failure.ID, payment.ResultForOutflow(failureUnknown, payment.OutflowResultDefinitivelyFailed), createdAt.Add(22*time.Minute))
	if err != nil || failureResult.State != payment.OutflowFailed {
		t.Fatalf("resolve failure=%+v err=%v", failureResult, err)
	}
	assertCommittedOutflowRead(t, repo, failureResult, payment.OutflowFailed)

	assertLedger(t, db, userID, success.ID, "freeze", "-1.0000", "transfer", "", 1)
	assertLedger(t, db, userID, success.ID, "outflow", "-1.0000", "frozen", successUnknown.FreezeTransactionID, 1)
	assertLedger(t, db, userID, failure.ID, "freeze", "-5.0000", "transfer", "", 1)
	assertLedger(t, db, userID, failure.ID, "unfreeze", "5.0000", "transfer", failureUnknown.FreezeTransactionID, 1)
	var balance, frozen, available, reserved, withdrawn, refunded string
	if err := db.QueryRowContext(ctx, "SELECT CAST(balance AS CHAR),CAST(freeze_balance AS CHAR) FROM wallets WHERE id=?", walletID).Scan(&balance, &frozen); err != nil {
		t.Fatal(err)
	}
	if balance != "26.0000" || frozen != "0.0000" {
		t.Fatalf("wallet after success/failure balance=%s frozen=%s", balance, frozen)
	}
	if err := db.QueryRowContext(ctx, "SELECT CAST(available_amount AS CHAR),CAST(reserved_amount AS CHAR),CAST(withdrawn_amount AS CHAR),CAST(refunded_amount AS CHAR) FROM payment_order_funds WHERE order_id=?", orders[7].ID).Scan(&available, &reserved, &withdrawn, &refunded); err != nil {
		t.Fatal(err)
	}
	if available != "0.0000" || reserved != "0.0000" || withdrawn != "0.0000" || refunded != "1.0000" {
		t.Fatalf("success order funds available=%s reserved=%s withdrawn=%s refunded=%s", available, reserved, withdrawn, refunded)
	}
	var basis, consumedFunds string
	if err := db.QueryRowContext(ctx, "SELECT CAST(rebate_basis_delta AS CHAR) FROM transactions WHERE id=?", consumed.Transaction.ID).Scan(&basis); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT CAST(consumed_amount AS CHAR) FROM payment_order_funds WHERE order_id=?", orders[0].ID).Scan(&consumedFunds); err != nil {
		t.Fatal(err)
	}
	if basis != "2.0000" || consumedFunds != "2.0000" {
		t.Fatalf("refund changed consumed recharge basis=%s consumed_funds=%s", basis, consumedFunds)
	}
	if err := daily.SettleDailyAtomic(ctx, referral.BusinessDate("2026-09-15"), userID, createdAt.Add(25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var credits int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE user_id=? AND type='promo_credit'", inviterID).Scan(&credits); err != nil {
		t.Fatal(err)
	}
	if credits != 1 {
		t.Fatalf("refund or replay duplicated daily rebate: credits=%d", credits)
	}
	var rebateOutbox int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM outbox_events WHERE aggregate_type='wallet' AND aggregate_id=?", inviterWalletID).Scan(&rebateOutbox); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT CAST(basis_total AS CHAR),CAST(rebate_applied AS CHAR) FROM referral_daily_settlements WHERE invited_user_id=? AND business_date='2026-09-15'", userID).Scan(&dailyBasis, &applied); err != nil {
		t.Fatal(err)
	}
	if dailyBasis != "2.0000" || applied != "0.2000" || rebateOutbox != 2 {
		t.Fatalf("refund or replay changed daily facts basis=%s applied=%s outbox=%d", dailyBasis, applied, rebateOutbox)
	}
	if err := db.QueryRowContext(ctx, "SELECT CAST(available_amount AS CHAR),CAST(reserved_amount AS CHAR),CAST(withdrawn_amount AS CHAR),CAST(refunded_amount AS CHAR) FROM payment_order_funds WHERE order_id=?", orders[1].ID).Scan(&available, &reserved, &withdrawn, &refunded); err != nil {
		t.Fatal(err)
	}
	if available != "5.0000" || reserved != "0.0000" || withdrawn != "0.0000" || refunded != "0.0000" {
		t.Fatalf("failure order funds available=%s reserved=%s withdrawn=%s refunded=%s", available, reserved, withdrawn, refunded)
	}
	var outboxCount int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=? AND event_type='wallet.balance.changed' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.transaction_id')) IN (?,?,?,?)", walletID, payment.OutflowID(success.ID, "freeze"), payment.OutflowID(success.ID, "resolve"), payment.OutflowID(failure.ID, "freeze"), payment.OutflowID(failure.ID, "resolve")).Scan(&outboxCount); err != nil {
		t.Fatal(err)
	}
	if outboxCount != 4 {
		t.Fatalf("wallet outbox count=%d, want 4", outboxCount)
	}

	ambiguousSuccessRequest := payment.Outflow{ID: randomOutflowTestHex(32), UserID: userID, Kind: payment.OutflowRefund, OrderID: orders[5].ID, Amount: 40000, CreatedAt: createdAt.Add(24 * time.Minute), UpdatedAt: createdAt.Add(24 * time.Minute)}
	ambiguousReserveCtx, cancelAmbiguousReserve := context.WithCancel(ctx)
	repo.commitOutflowHook = commitThenCancelAndReturnAmbiguousError(cancelAmbiguousReserve)
	ambiguousSuccess, err := repo.ReserveOutflow(ambiguousReserveCtx, ambiguousSuccessRequest)
	repo.commitOutflowHook = nil
	if err != nil || ambiguousSuccess.State != payment.OutflowReserved || ambiguousSuccess.ID != ambiguousSuccessRequest.ID {
		t.Fatalf("ambiguous reserve=%+v err=%v", ambiguousSuccess, err)
	}
	assertOutflowEffectOnce(t, db, userID, ambiguousSuccess.ID, "freeze", wallet.TransactionFreeze, "-4.0000", "transfer", "")
	retriedReserve, err := repo.ReserveOutflow(ctx, ambiguousSuccessRequest)
	if err != nil || retriedReserve.ID != ambiguousSuccess.ID {
		t.Fatalf("retry ambiguous reserve=%+v err=%v", retriedReserve, err)
	}
	assertOutflowEffectOnce(t, db, userID, ambiguousSuccess.ID, "freeze", wallet.TransactionFreeze, "-4.0000", "transfer", "")
	ambiguousSuccessUnknown, claimed, err := repo.ClaimOutflow(ctx, ambiguousSuccess.ID, createdAt.Add(25*time.Minute))
	if err != nil || !claimed {
		t.Fatalf("claim ambiguous success=%+v claimed=%v err=%v", ambiguousSuccessUnknown, claimed, err)
	}
	ambiguousSuccessCtx, cancelAmbiguousSuccess := context.WithCancel(ctx)
	repo.commitOutflowHook = commitThenCancelAndReturnAmbiguousError(cancelAmbiguousSuccess)
	ambiguousSuccessResult, err := repo.ResolveOutflow(ambiguousSuccessCtx, ambiguousSuccess.ID, payment.ResultForOutflow(ambiguousSuccessUnknown, payment.OutflowResultSucceeded), createdAt.Add(26*time.Minute))
	repo.commitOutflowHook = nil
	if err != nil || ambiguousSuccessResult.State != payment.OutflowSucceeded {
		t.Fatalf("ambiguous success resolve=%+v err=%v", ambiguousSuccessResult, err)
	}
	assertOutflowEffectOnce(t, db, userID, ambiguousSuccess.ID, "resolve", wallet.TransactionOutflow, "-4.0000", "frozen", ambiguousSuccess.FreezeTransactionID)
	if _, err = repo.ResolveOutflow(ctx, ambiguousSuccess.ID, payment.ResultForOutflow(ambiguousSuccessUnknown, payment.OutflowResultSucceeded), createdAt.Add(27*time.Minute)); err != nil {
		t.Fatalf("retry ambiguous success resolve: %v", err)
	}
	assertOutflowEffectOnce(t, db, userID, ambiguousSuccess.ID, "resolve", wallet.TransactionOutflow, "-4.0000", "frozen", ambiguousSuccess.FreezeTransactionID)

	ambiguousFailure := reserveOutflow(t, ctx, repo, userID, orders[6], 40000, createdAt.Add(28*time.Minute))
	ambiguousFailureUnknown, claimed, err := repo.ClaimOutflow(ctx, ambiguousFailure.ID, createdAt.Add(29*time.Minute))
	if err != nil || !claimed {
		t.Fatalf("claim ambiguous failure=%+v claimed=%v err=%v", ambiguousFailureUnknown, claimed, err)
	}
	ambiguousFailureCtx, cancelAmbiguousFailure := context.WithCancel(ctx)
	repo.commitOutflowHook = commitThenCancelAndReturnAmbiguousError(cancelAmbiguousFailure)
	ambiguousFailureResult, err := repo.ResolveOutflow(ambiguousFailureCtx, ambiguousFailure.ID, payment.ResultForOutflow(ambiguousFailureUnknown, payment.OutflowResultDefinitivelyFailed), createdAt.Add(30*time.Minute))
	repo.commitOutflowHook = nil
	if err != nil || ambiguousFailureResult.State != payment.OutflowFailed {
		t.Fatalf("ambiguous failure resolve=%+v err=%v", ambiguousFailureResult, err)
	}
	assertOutflowEffectOnce(t, db, userID, ambiguousFailure.ID, "resolve", wallet.TransactionUnfreeze, "4.0000", "transfer", ambiguousFailure.FreezeTransactionID)
	if _, err = repo.ResolveOutflow(ctx, ambiguousFailure.ID, payment.ResultForOutflow(ambiguousFailureUnknown, payment.OutflowResultDefinitivelyFailed), createdAt.Add(31*time.Minute)); err != nil {
		t.Fatalf("retry ambiguous failure resolve: %v", err)
	}
	assertOutflowEffectOnce(t, db, userID, ambiguousFailure.ID, "resolve", wallet.TransactionUnfreeze, "4.0000", "transfer", ambiguousFailure.FreezeTransactionID)

	identity := reserveOutflow(t, ctx, repo, userID, orders[2], 30000, createdAt.Add(30*time.Minute))
	identityUnknown, claimed, err := repo.ClaimOutflow(ctx, identity.ID, createdAt.Add(31*time.Minute))
	if err != nil || !claimed {
		t.Fatalf("claim identity outflow=%+v claimed=%v err=%v", identityUnknown, claimed, err)
	}
	for _, mutate := range []func(*payment.OutflowResult){
		func(result *payment.OutflowResult) { result.RequestID = "wrong-request" },
		func(result *payment.OutflowResult) { result.Amount++ },
		func(result *payment.OutflowResult) { result.OrderID = "wrong-order" },
		func(result *payment.OutflowResult) { result.PaymentTransactionID = "wrong-payment" },
	} {
		result := payment.ResultForOutflow(identityUnknown, payment.OutflowResultSucceeded)
		mutate(&result)
		gateway := &integrationOutflowGateway{queryResult: result}
		service, err := payment.NewOutflowService(repo, gateway)
		if err != nil {
			t.Fatal(err)
		}
		got, err := service.Process(ctx, identity.ID)
		if !errors.Is(err, payment.ErrValidation) || got.State != payment.OutflowUnknown {
			t.Fatalf("identity result=%+v err=%v, want unknown validation failure", got, err)
		}
		if gateway.queryCalls != 1 || gateway.submitCalls != 0 {
			t.Fatalf("identity gateway query=%d submit=%d", gateway.queryCalls, gateway.submitCalls)
		}
	}
	assertNoResolve(t, db, userID, identity.ID)

	nonIdempotent := reserveOutflow(t, ctx, repo, userID, orders[3], 30000, createdAt.Add(40*time.Minute))
	nonIdempotentUnknown, claimed, err := repo.ClaimOutflow(ctx, nonIdempotent.ID, createdAt.Add(41*time.Minute))
	if err != nil || !claimed {
		t.Fatalf("claim non-idempotent outflow=%+v claimed=%v err=%v", nonIdempotentUnknown, claimed, err)
	}
	nonIdempotentGateway := &integrationOutflowGateway{queryResult: payment.ResultForOutflow(nonIdempotentUnknown, payment.OutflowResultNotFound)}
	nonIdempotentService, err := payment.NewOutflowService(repo, nonIdempotentGateway)
	if err != nil {
		t.Fatal(err)
	}
	got, err := nonIdempotentService.Process(ctx, nonIdempotent.ID)
	if !errors.Is(err, payment.ErrOutflowManualReview) || got.State != payment.OutflowUnknown {
		t.Fatalf("non-idempotent not_found result=%+v err=%v", got, err)
	}
	if nonIdempotentGateway.queryCalls != 1 || nonIdempotentGateway.submitCalls != 0 {
		t.Fatalf("non-idempotent gateway query=%d submit=%d", nonIdempotentGateway.queryCalls, nonIdempotentGateway.submitCalls)
	}
	assertNoResolve(t, db, userID, nonIdempotent.ID)

	idempotent := reserveOutflow(t, ctx, repo, userID, orders[4], 40000, createdAt.Add(50*time.Minute))
	idempotentUnknown, claimed, err := repo.ClaimOutflow(ctx, idempotent.ID, createdAt.Add(51*time.Minute))
	if err != nil || !claimed {
		t.Fatalf("claim idempotent outflow=%+v claimed=%v err=%v", idempotentUnknown, claimed, err)
	}
	idempotentGateway := &integrationOutflowGateway{
		queryResult:        payment.ResultForOutflow(idempotentUnknown, payment.OutflowResultNotFound),
		submitResult:       payment.ResultForOutflow(idempotentUnknown, payment.OutflowResultSucceeded),
		supportsIdempotent: true,
	}
	idempotentService, err := payment.NewOutflowService(repo, idempotentGateway)
	if err != nil {
		t.Fatal(err)
	}
	got, err = idempotentService.Process(ctx, idempotent.ID)
	if err != nil || got.State != payment.OutflowSucceeded {
		t.Fatalf("idempotent not_found result=%+v err=%v", got, err)
	}
	if idempotentGateway.queryCalls != 1 || idempotentGateway.submitCalls != 1 || idempotentGateway.lastSubmitted.ID != idempotent.ID {
		t.Fatalf("idempotent gateway query=%d submit=%d submitted=%+v", idempotentGateway.queryCalls, idempotentGateway.submitCalls, idempotentGateway.lastSubmitted)
	}
	assertNoDuplicateFreeze(t, db, userID, idempotent.ID)
}

func seedCreditedOrder(t *testing.T, db *sql.DB, userID string, cents int64, suffix string, at time.Time) payment.Order {
	t.Helper()
	order := payment.Order{
		ID: randomOutflowTestHex(32), UserID: userID, OrderNo: "integration-payment-" + suffix,
		PaymentChannel: payment.ChannelAlipayMain, PaymentMethod: payment.MethodAlipay, Amount: cents, Status: payment.StatusCredited,
		ExpireAt: at.Add(time.Hour), CreatedAt: at, UpdatedAt: at,
	}
	txID := "integration-payment-tx-" + suffix
	order.TransactionID = &txID
	order.PaidAt = ptrTime(at)
	order.CreditedAt = ptrTime(at)
	if _, err := db.ExecContext(context.Background(), "INSERT INTO payment_orders(id,user_id,order_no,payment_method,payment_channel,amount,status,transaction_id,paid_at,credited_at,expire_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)", order.ID, order.UserID, order.OrderNo, order.PaymentMethod, order.PaymentChannel, order.Amount, order.Status, txID, at, at, order.ExpireAt, order.CreatedAt, order.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	mutation, err := payment.PaidOrderMutation(order, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := walletmysql.New(db).ApplyMutation(context.Background(), mutation); err != nil {
		t.Fatal(err)
	}
	return order
}

func reserveOutflow(t *testing.T, ctx context.Context, repo *Repository, userID string, order payment.Order, amount wallet.Amount, at time.Time) payment.Outflow {
	t.Helper()
	request := payment.Outflow{ID: randomOutflowTestHex(32), UserID: userID, Kind: payment.OutflowRefund, OrderID: order.ID, Amount: amount, CreatedAt: at, UpdatedAt: at}
	reserved, err := repo.ReserveOutflow(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if reserved.State != payment.OutflowReserved || reserved.PaymentMethod != payment.MethodAlipay || reserved.PaymentOrderNo != order.OrderNo || reserved.PaymentTransactionID == "" {
		t.Fatalf("reserved outflow=%+v", reserved)
	}
	return reserved
}

func assertCommittedOutflowRead(t *testing.T, repo *Repository, expected payment.Outflow, state payment.OutflowState) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := repo.readCommittedOutflow(ctx, expected, state); err != nil {
		t.Fatalf("independent committed read state=%s: %v", state, err)
	}
}

func assertLedger(t *testing.T, db *sql.DB, userID, outflowID, kind, amount, scope, related string, want int) {
	t.Helper()
	var count int
	err := db.QueryRow("SELECT COUNT(*) FROM transactions WHERE user_id=? AND transaction_no=? AND type=? AND CAST(amount AS CHAR)=? AND balance_scope=? AND COALESCE(related_transaction_id,'')=?", userID, "outflow:"+outflowID+":resolve", kind, amount, scope, related).Scan(&count)
	if kind == "freeze" {
		err = db.QueryRow("SELECT COUNT(*) FROM transactions WHERE user_id=? AND transaction_no=? AND type=? AND CAST(amount AS CHAR)=? AND balance_scope=? AND COALESCE(related_transaction_id,'')=?", userID, "outflow:"+outflowID+":freeze", kind, amount, scope, related).Scan(&count)
	}
	if err != nil {
		t.Fatal(err)
	}
	if count != want {
		t.Fatalf("ledger outflow=%s type=%s count=%d want=%d", outflowID, kind, count, want)
	}
}

func assertNoResolve(t *testing.T, db *sql.DB, userID, outflowID string) {
	t.Helper()
	var transactions, outbox int
	if err := db.QueryRow("SELECT COUNT(*) FROM transactions WHERE user_id=? AND transaction_no=?", userID, "outflow:"+outflowID+":resolve").Scan(&transactions); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=(SELECT id FROM wallets WHERE user_id=?) AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.transaction_no'))=?", userID, "outflow:"+outflowID+":resolve").Scan(&outbox); err != nil {
		t.Fatal(err)
	}
	if transactions != 0 || outbox != 0 {
		t.Fatalf("outflow=%s unexpectedly resolved transactions=%d outbox=%d", outflowID, transactions, outbox)
	}
}

func assertNoDuplicateFreeze(t *testing.T, db *sql.DB, userID, outflowID string) {
	t.Helper()
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM transactions WHERE user_id=? AND transaction_no=?", userID, "outflow:"+outflowID+":freeze").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("outflow=%s freeze transaction count=%d want=1", outflowID, count)
	}
}

func commitThenCancelAndReturnAmbiguousError(cancel context.CancelFunc) func(*sql.Tx) error {
	return func(tx *sql.Tx) error {
		if err := tx.Commit(); err != nil {
			return err
		}
		cancel()
		return errors.New("injected ambiguous commit result")
	}
}

func assertOutflowEffectOnce(t *testing.T, db *sql.DB, userID, outflowID, step string, kind wallet.TransactionType, amount, scope, related string) {
	t.Helper()
	transactionID := payment.OutflowID(outflowID, step)
	transactionNo := "outflow:" + outflowID + ":" + step
	var transactions, outbox int
	if err := db.QueryRow(`SELECT COUNT(*) FROM transactions WHERE id=? AND user_id=? AND transaction_no=? AND type=? AND CAST(amount AS CHAR)=? AND balance_scope=? AND COALESCE(related_transaction_id,'')=?`, transactionID, userID, transactionNo, kind, amount, scope, related).Scan(&transactions); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=(SELECT id FROM wallets WHERE user_id=?) AND event_type='wallet.balance.changed' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.transaction_id'))=?`, userID, transactionID).Scan(&outbox); err != nil {
		t.Fatal(err)
	}
	if transactions != 1 || outbox != 1 {
		t.Fatalf("outflow=%s step=%s transactions=%d outbox=%d want 1/1", outflowID, step, transactions, outbox)
	}
}

func ptrTime(value time.Time) *time.Time { return &value }

func randomOutflowTestHex(length int) string {
	bytes := make([]byte, (length+1)/2)
	if _, err := rand.Read(bytes); err != nil {
		panic(err)
	}
	return hex.EncodeToString(bytes)[:length]
}
