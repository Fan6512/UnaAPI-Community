package mysqlrepo

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
)

// Requires an isolated MySQL8 database with the original migrations applied.
func TestDailySettlementsReadOnlyMySQL8(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	var version string
	if err := db.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(version, "8.") {
		t.Fatalf("requires MySQL8; got %s", version)
	}
	t.Logf("MySQL version=%s; original migrations required", version)
	owner, other := dailyIntegrationHex(32), dailyIntegrationHex(32)
	users := []string{owner, other, dailyIntegrationHex(32), dailyIntegrationHex(32), dailyIntegrationHex(32)}
	for _, user := range users {
		if _, err := db.ExecContext(ctx, "INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'user','active','ready')", user, user+"@test", "test"); err != nil {
			t.Fatal(err)
		}
		defer func(user string) {
			if _, err := db.ExecContext(ctx, "DELETE FROM users WHERE id=?", user); err != nil {
				t.Errorf("fixture cleanup: %v", err)
			}
		}(user)
	}
	at := time.Date(2026, 9, 20, 1, 2, 3, 123456000, time.UTC)
	ruleVersion := "b4-" + dailyIntegrationHex(20)
	if _, err := db.ExecContext(ctx, `INSERT INTO referral_rules(id,version,user_rebate_rate_bps,agent_rebate_rate_bps,promo_max_discount_bps,withdraw_min_amount,withdraw_fee_type,withdraw_fee_fixed,withdraw_fee_rate_bps,default_payout_method,settlement_delay_days,daily_withdraw_count_limit,daily_withdraw_amount_limit,manual_review_threshold,status,effective_from,created_at,updated_at) VALUES(?,?,9000,9000,10000,0,'none',0,0,'alipay_manual',0,0,0,0,'active',?,?,?)`, dailyIntegrationHex(32), ruleVersion, at, at, at); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.ExecContext(ctx, "DELETE FROM referral_rules WHERE version=?", ruleVersion); err != nil {
			t.Errorf("fixture cleanup: %v", err)
		}
	}()
	defer func() {
		if _, err := db.ExecContext(ctx, "DELETE FROM referral_daily_settlements WHERE rule_version_snapshot=?", ruleVersion); err != nil {
			t.Errorf("fixture cleanup: %v", err)
		}
	}()
	ids := []string{dailyIntegrationHex(32), dailyIntegrationHex(32), dailyIntegrationHex(32)}
	for i, id := range ids {
		inviter := owner
		if i == 2 {
			inviter = other
		}
		status := "manual_review"
		applied := "2.0000"
		if i == 1 {
			status, applied = "retryable_failed", "0.0000"
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO referral_daily_settlements(id,invited_user_id,inviter_user_id,business_date,role_snapshot,destination,rule_version_snapshot,rate_bps_snapshot,basis_total,rebate_target,rebate_applied,status,created_at,updated_at) VALUES(?,?,?,'2026-09-19','user','promo',?,1250,12.3456,1.5432,?,?,?,?)`, id, users[i+2], inviter, ruleVersion, applied, status, at, at); err != nil {
			t.Fatal(err)
		}
	}
	before := dailyReadState(t, db, users...)
	repo := New(db)
	items, err := repo.ListDailySettlements(ctx, owner, 20, nil)
	if err != nil || len(items) != 2 {
		t.Fatalf("snapshots=%#v err=%v", items, err)
	}
	wantIDs := []string{ids[0], ids[1]}
	sort.Sort(sort.Reverse(sort.StringSlice(wantIDs)))
	for i, item := range items {
		if item.ID != wantIDs[i] || item.Date != "2026-09-19" || item.RateBPS != 1250 || item.Basis.String() != "12.3456" || item.Target.String() != "1.5432" || !item.UpdatedAt.Equal(at) {
			t.Fatalf("snapshot=%#v", item)
		}
		if item.ID == ids[0] && (item.Status != referral.DailyManualReview || item.Applied.String() != "2.0000") {
			t.Fatalf("manual review facts changed: %#v", item)
		}
		if item.ID == ids[1] && item.Status != referral.DailyRetryableFailed {
			t.Fatalf("retry status=%s", item.Status)
		}
	}
	page, err := repo.ListDailySettlements(ctx, owner, 1, &referral.DailySettlementCursor{BusinessDate: items[0].Date, ID: items[0].ID})
	if err != nil || len(page) != 1 || page[0].ID != items[1].ID {
		t.Fatalf("cursor=%#v err=%v", page, err)
	}
	empty, err := repo.ListDailySettlements(ctx, dailyIntegrationHex(32), 20, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty=%#v err=%v", empty, err)
	}
	if after := dailyReadState(t, db, users...); !reflect.DeepEqual(before, after) {
		t.Fatalf("reads changed fixture rows: before=%v after=%v", before, after)
	}
}

func dailyReadState(t *testing.T, db *sql.DB, users ...string) map[string][]string {
	t.Helper()
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(users)), ",")
	args := make([]any, len(users))
	for i, user := range users {
		args[i] = user
	}
	state := map[string][]string{
		"wallets":             scopedReadRows(t, db, "SELECT * FROM wallets WHERE user_id IN ("+placeholders+")", args...),
		"transactions":        scopedReadRows(t, db, "SELECT * FROM transactions WHERE user_id IN ("+placeholders+")", args...),
		"payment_orders":      scopedReadRows(t, db, "SELECT * FROM payment_orders WHERE user_id IN ("+placeholders+")", args...),
		"payment_order_funds": scopedReadRows(t, db, "SELECT * FROM payment_order_funds WHERE user_id IN ("+placeholders+")", args...),
		"outbox_events":       scopedReadRows(t, db, "SELECT * FROM outbox_events WHERE aggregate_id IN (SELECT id FROM wallets WHERE user_id IN ("+placeholders+"))", args...),
	}
	dailyArgs := append(append([]any{}, args...), args...)
	state["referral_daily_settlements"] = scopedReadRows(t, db, "SELECT * FROM referral_daily_settlements WHERE inviter_user_id IN ("+placeholders+") OR invited_user_id IN ("+placeholders+")", dailyArgs...)
	return state
}

func scopedReadRows(t *testing.T, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	result := make([]string, 0)
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(values))
		for i, value := range values {
			if bytes, ok := value.([]byte); ok {
				parts[i] = string(bytes)
			} else {
				parts[i] = fmt.Sprintf("%v", value)
			}
		}
		result = append(result, strings.Join(parts, "\x00"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(result)
	return result
}
