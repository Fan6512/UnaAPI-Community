package metrics

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
	referralrepo "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral/mysqlrepo"
	_ "github.com/go-sql-driver/mysql"
)

// TestBusinessSnapshotEligibilityMatrixMySQL8 requires an isolated MySQL 8
// database with all original migrations applied.
func TestBusinessSnapshotEligibilityMatrixMySQL8(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ctx := context.Background()
	var version string
	if err := db.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(version, "8.4.10") && !strings.HasPrefix(version, "8.4.11") {
		t.Fatalf("requires MySQL 8.4.10 or 8.4.11; got %s", version)
	}

	id := func(value string) string { return strings.Repeat(value, 32) }
	users := map[string]string{
		"inviter": id("1"), "missing_rule": id("2"), "no_link": id("3"),
		"late_link": id("4"), "valid_rule": id("5"), "pending": id("6"),
		"retry": id("7"), "manual": id("8"), "settled": id("9"),
	}
	ruleVersion := "batch5-matrix-rule"
	t.Cleanup(func() {
		for _, query := range []string{
			"DELETE FROM referral_risk_events WHERE reason LIKE 'batch5-matrix-%'",
			"DELETE FROM referral_daily_settlements WHERE invited_user_id IN (SELECT id FROM users WHERE email LIKE 'batch5-matrix-%@test.invalid')",
			"DELETE FROM transactions WHERE transaction_no LIKE 'batch5-matrix-%'",
			"DELETE FROM referral_links WHERE referral_code_snapshot LIKE 'batch5-matrix-%'",
			"DELETE FROM referral_rules WHERE version='batch5-matrix-rule'",
			"DELETE FROM wallets WHERE user_id IN (SELECT id FROM users WHERE email LIKE 'batch5-matrix-%@test.invalid')",
			"DELETE FROM users WHERE email LIKE 'batch5-matrix-%@test.invalid'",
		} {
			if _, err := db.ExecContext(ctx, query); err != nil {
				t.Errorf("fixture cleanup: %v", err)
			}
		}
	})

	index := 0
	for name, userID := range users {
		index++
		if _, err := db.ExecContext(ctx, `INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'user','active','ready')`, userID, "batch5-matrix-"+name+"@test.invalid", "test"); err != nil {
			t.Fatal(err)
		}
		walletID := id(string(rune('a' + index - 1)))
		if _, err := db.ExecContext(ctx, `INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1)`, walletID, userID); err != nil {
			t.Fatal(err)
		}
	}
	walletID := func(userID string) string {
		var value string
		if err := db.QueryRowContext(ctx, "SELECT id FROM wallets WHERE user_id=?", userID).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	insertTransaction := func(name, txID, userID string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `INSERT INTO transactions(id,user_id,wallet_id,transaction_no,type,balance_scope,amount,balance_after,freeze_balance_after,promo_balance_after,rebate_eligible_balance_after,funding_source,rebate_eligible_delta,rebate_basis_delta,rebate_business_date,created_at) VALUES(?,?,?,?,'consume','available',1,0,0,0,0,'payment',0,1,'2026-09-21','2026-09-21 01:00:00')`, txID, userID, walletID(userID), "batch5-matrix-"+name); err != nil {
			t.Fatal(err)
		}
	}
	insertLink := func(linkID, name, invitedID, boundAt string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `INSERT INTO referral_links(id,invited_user_id,inviter_user_id,inviter_role_snapshot,referral_code_snapshot,source,status,bound_at,updated_at) VALUES(?,?,?,'user',?,'register','active',?,?)`, linkID, invitedID, users["inviter"], "batch5-matrix-"+name, boundAt, boundAt); err != nil {
			t.Fatal(err)
		}
	}
	setClock := func(hour, minute, second int) {
		t.Helper()
		at := time.Date(2026, 9, 22, hour, minute, second, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
		if _, err := db.ExecContext(ctx, "SET timestamp=?", at.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	provider := NewBusinessSnapshotProvider(db, 10*time.Second)

	setClock(0, 30, 0)
	empty, err := provider(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if empty.ReferralIncomplete != 0 || empty.PreviousDayIncompleteAfter0030 != 0 {
		t.Fatalf("no-work day fabricated backlog: %+v", empty)
	}
	var defaultRule string
	if err := db.QueryRowContext(ctx, "SELECT version FROM referral_rules ORDER BY effective_from DESC LIMIT 1").Scan(&defaultRule); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO referral_daily_settlements(id,invited_user_id,inviter_user_id,business_date,role_snapshot,destination,rule_version_snapshot,rate_bps_snapshot,basis_total,rebate_target,rebate_applied,status,created_at,updated_at) VALUES(?,?,?,'2026-09-21','user','promo',?,1000,1,0,0,'manual_review','2026-09-21 01:00:00','2026-09-21 01:00:00')`, id("2"), users["manual"], users["inviter"], defaultRule); err != nil {
		t.Fatal(err)
	}
	manualOnly, err := provider(ctx)
	if err != nil || manualOnly.ReferralIncomplete != 0 || manualOnly.PreviousDayIncompleteAfter0030 != 0 || manualOnly.ReferralManualReview != 1 {
		t.Fatalf("manual-review-only snapshot=%+v err=%v", manualOnly, err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM referral_daily_settlements WHERE id=?", id("2")); err != nil {
		t.Fatal(err)
	}

	insertTransaction("missing-rule", id("b"), users["missing_rule"])
	insertLink(id("c"), "missing-rule", users["missing_rule"], "2026-09-20 00:00:00")
	start, end, err := referral.BusinessDateBounds("2026-09-21")
	if err != nil {
		t.Fatal(err)
	}
	bases, err := referralrepo.New(db).EligibleBasis(ctx, start, end)
	if err != nil || len(bases) != 1 || bases[0].InvitedUserID != users["missing_rule"] {
		t.Fatalf("worker candidates=%+v err=%v", bases, err)
	}
	if err := referralrepo.New(db).SettleDailyAtomic(ctx, "2026-09-21", users["missing_rule"], time.Date(2026, 9, 22, 1, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	var missingRows int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM referral_daily_settlements WHERE invited_user_id=? AND business_date='2026-09-21'", users["missing_rule"]).Scan(&missingRows); err != nil {
		t.Fatal(err)
	}
	if missingRows != 0 {
		t.Fatalf("missing historical rule unexpectedly created %d daily rows", missingRows)
	}
	setClock(0, 29, 59)
	before, err := provider(ctx)
	if err != nil || before.ReferralIncomplete != 1 || before.PreviousDayIncompleteAfter0030 != 0 {
		t.Fatalf("00:29:59 snapshot=%+v err=%v", before, err)
	}
	setClock(0, 30, 0)
	atBoundary, err := provider(ctx)
	if err != nil || atBoundary.ReferralIncomplete != 1 || atBoundary.PreviousDayIncompleteAfter0030 != 1 {
		t.Fatalf("missing-rule obligation hidden at 00:30: %+v err=%v", atBoundary, err)
	}

	if _, err := db.ExecContext(ctx, `INSERT INTO referral_rules(id,version,user_rebate_rate_bps,agent_rebate_rate_bps,promo_max_discount_bps,withdraw_min_amount,withdraw_fee_type,withdraw_fee_fixed,withdraw_fee_rate_bps,default_payout_method,settlement_delay_days,daily_withdraw_count_limit,daily_withdraw_amount_limit,manual_review_threshold,status,effective_from,created_at,updated_at) VALUES(?,?,1000,1000,10000,0,'none',0,0,'alipay_manual',0,0,0,0,'active','2026-09-20','2026-09-20','2026-09-20')`, id("d"), ruleVersion); err != nil {
		t.Fatal(err)
	}
	insertTransaction("no-link", id("e"), users["no_link"])
	insertTransaction("late-link", id("f"), users["late_link"])
	insertTransaction("valid-rule", id("0"), users["valid_rule"])
	insertLink(id("a"), "late-link", users["late_link"], "2026-09-21 16:00:00")
	insertLink(id("3"), "valid-rule", users["valid_rule"], "2026-09-20 00:00:00")
	valid, err := provider(ctx)
	if err != nil || valid.ReferralIncomplete != 2 || valid.PreviousDayIncompleteAfter0030 != 2 {
		t.Fatalf("link/rule qualification snapshot=%+v err=%v", valid, err)
	}

	insertLink(id("4"), "pending", users["pending"], "2026-09-20 00:00:00")
	for index, item := range []struct {
		userID string
		status string
	}{
		{users["pending"], "pending"},
		{users["retry"], "retryable_failed"},
		{users["manual"], "manual_review"},
		{users["settled"], "settled"},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO referral_daily_settlements(id,invited_user_id,inviter_user_id,business_date,role_snapshot,destination,rule_version_snapshot,rate_bps_snapshot,basis_total,rebate_target,rebate_applied,status,created_at,updated_at) VALUES(?,?,?,'2026-09-21','user','promo',?,1000,1,0,0,?,'2026-09-21 01:00:00','2026-09-21 01:00:00')`, id(string(rune('5'+index))), item.userID, users["inviter"], ruleVersion, item.status); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, "UPDATE referral_links SET status='voided',voided_at='2026-09-22 00:00:00',void_reason='batch5 matrix' WHERE invited_user_id=?", users["pending"]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE referral_rules SET status='retired' WHERE version=?", ruleVersion); err != nil {
		t.Fatal(err)
	}
	for index, event := range []struct {
		targetID string
		reason   string
		status   string
	}{
		{id("7"), "batch5-matrix-primary", "review_required"},
		{id("7"), "batch5-matrix-duplicate-reason", "released"},
		{id("8"), "batch5-matrix-second-target", "rejected"},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO referral_risk_events(id,target_type,target_id,rule_version,reason,status,created_at) VALUES(?,'daily_settlement',?,?,?,?, '2026-09-21 02:00:00')`, id(string(rune('j'+index))), event.targetID, ruleVersion, event.reason, event.status); err != nil {
			t.Fatal(err)
		}
	}
	final, err := provider(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if final.ReferralIncomplete != 4 || final.PreviousDayIncompleteAfter0030 != 4 || final.ReferralRetryBacklog != 1 || final.ReferralManualReview != 1 || final.ReferralManualReviewTotal != 2 || final.WalletInvariantFailures != 0 {
		t.Fatalf("final eligibility/status matrix=%+v", final)
	}
	jsonPlan := explainBusinessSnapshot(t, ctx, db, "EXPLAIN FORMAT=JSON ")
	analyzePlan := explainBusinessSnapshot(t, ctx, db, "EXPLAIN ANALYZE ")
	if !strings.Contains(jsonPlan, "idx_transactions_rebate_business_date") || !strings.Contains(jsonPlan, "uk_referral_daily_settlement_user_date") || !strings.Contains(jsonPlan, "idx_referral_risk_events_target") {
		t.Fatalf("snapshot plan omitted intended referral indexes: %s", jsonPlan)
	}
	if !strings.Contains(analyzePlan, "actual time=") {
		t.Fatalf("snapshot EXPLAIN ANALYZE omitted runtime timing: %s", analyzePlan)
	}
	t.Logf("MySQL=%s incomplete=%d overdue=%d retry=%d manual=%d manual_total=%d wallet_invariants=%d", version, final.ReferralIncomplete, final.PreviousDayIncompleteAfter0030, final.ReferralRetryBacklog, final.ReferralManualReview, final.ReferralManualReviewTotal, final.WalletInvariantFailures)
	t.Logf("EXPLAIN FORMAT=JSON %s", jsonPlan)
	t.Logf("EXPLAIN ANALYZE %s", analyzePlan)
}

func explainBusinessSnapshot(t *testing.T, ctx context.Context, db *sql.DB, prefix string) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, prefix+businessSnapshotSQL)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}
