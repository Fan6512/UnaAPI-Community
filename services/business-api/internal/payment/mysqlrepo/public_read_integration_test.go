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

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
)

// Requires an isolated MySQL8 database with the original migrations applied.
func TestRechargeRecordsReadOnlyMySQL8(t *testing.T) {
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
	owner, other := randomOutflowTestHex(32), randomOutflowTestHex(32)
	for _, user := range []string{owner, other} {
		if _, err := db.ExecContext(ctx, "INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'user','active','ready')", user, user+"@test", "test"); err != nil {
			t.Fatal(err)
		}
		defer func(user string) {
			for _, query := range []string{
				"DELETE FROM outbox_events WHERE aggregate_id IN (SELECT id FROM wallets WHERE user_id=?)",
				"DELETE FROM transactions WHERE user_id=?", "DELETE FROM payment_order_funds WHERE user_id=?",
				"DELETE FROM payment_orders WHERE user_id=?", "DELETE FROM recharge_codes WHERE user_id=?",
				"DELETE FROM wallets WHERE user_id=?", "DELETE FROM users WHERE id=?",
			} {
				if _, err := db.ExecContext(ctx, query, user); err != nil {
					t.Errorf("fixture cleanup: %v", err)
				}
			}
		}(user)
		if _, err := db.ExecContext(ctx, "INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1)", randomOutflowTestHex(32), user); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Date(2026, 9, 20, 1, 2, 3, 123456000, time.UTC)
	first := seedCreditedOrder(t, db, owner, 1234, randomOutflowTestHex(16), at)
	second := seedCreditedOrder(t, db, owner, 100, randomOutflowTestHex(16), at)
	seedCreditedOrder(t, db, other, 7777, randomOutflowTestHex(16), at)
	code := seedRechargeCodeReadOrder(t, db, owner, 125, payment.StatusCredited, &at)
	olderAt := at.Add(-time.Second)
	olderCode := seedRechargeCodeReadOrder(t, db, owner, 213, payment.StatusCredited, &olderAt)
	seedRechargeCodeReadOrder(t, db, other, 888, payment.StatusCredited, &at)
	// All noncredited statuses, plus a credited order without fund facts, stay out.
	for _, status := range []payment.OrderStatus{payment.StatusPending, payment.StatusPaid, payment.StatusFailed, payment.StatusCancelled, payment.StatusExpired, payment.StatusCredited} {
		id := randomOutflowTestHex(32)
		if _, err := db.ExecContext(ctx, "INSERT INTO payment_orders(id,user_id,order_no,payment_method,payment_channel,amount,status,credited_at,expire_at,created_at,updated_at) VALUES(?,?,?,'alipay','alipay_main',9999,?,?,?, ?,?)", id, owner, id, status, at, at.Add(time.Hour), at.Add(-time.Hour), at); err != nil {
			t.Fatal(err)
		}
		if status != payment.StatusCredited {
			seedRechargeCodeReadOrder(t, db, owner, 9999, status, &at)
		}
	}
	seedRechargeCodeReadOrder(t, db, owner, 9999, payment.StatusCredited, nil)
	// A funded order with mismatched credit time is not a matching credited fact.
	mismatch := seedCreditedOrder(t, db, owner, 200, randomOutflowTestHex(16), at)
	if _, err := db.ExecContext(ctx, "UPDATE payment_orders SET credited_at=? WHERE id=?", at.Add(time.Second), mismatch.ID); err != nil {
		t.Fatal(err)
	}
	before := rechargeReadState(t, db, owner, other)
	repo := New(db)
	items, err := repo.ListCreditedRecharges(ctx, owner, 20, nil)
	if err != nil || len(items) != 4 {
		t.Fatalf("records=%#v err=%v", items, err)
	}
	ids := []string{first.ID, second.ID, code}
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	ids = append(ids, olderCode)
	for i, item := range items {
		expectedAt := at
		if item.OrderID == olderCode {
			expectedAt = olderAt
		}
		if item.OrderID != ids[i] || !item.CreditedAt.Equal(expectedAt) {
			t.Fatalf("order/time=%#v", items)
		}
		if item.OrderID == first.ID && item.Amount.String() != "12.3400" {
			t.Fatalf("money=%s", item.Amount.String())
		}
		expectedSource := "recharge"
		if item.OrderID == code || item.OrderID == olderCode {
			expectedSource = "recharge_code"
		}
		if item.Source != expectedSource || (item.OrderID == code && item.Amount.String() != "1.2500") || (item.OrderID == olderCode && item.Amount.String() != "2.1300") {
			t.Fatalf("source/amount=%#v", item)
		}
	}
	var cursor *payment.RechargeRecordCursor
	seen := make(map[string]bool)
	for _, expected := range items {
		page, err := repo.ListCreditedRecharges(ctx, owner, 1, cursor)
		if err != nil || len(page) != 1 || page[0].OrderID != expected.OrderID || seen[page[0].OrderID] {
			t.Fatalf("mixed cursor page=%#v err=%v", page, err)
		}
		seen[page[0].OrderID] = true
		cursor = &payment.RechargeRecordCursor{CreditedAt: page[0].CreditedAt, OrderID: page[0].OrderID}
	}
	if page, err := repo.ListCreditedRecharges(ctx, owner, 1, cursor); err != nil || len(page) != 0 {
		t.Fatalf("final cursor page=%#v err=%v", page, err)
	}
	empty, err := repo.ListCreditedRecharges(ctx, randomOutflowTestHex(32), 20, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty=%#v err=%v", empty, err)
	}
	if after := rechargeReadState(t, db, owner, other); !reflect.DeepEqual(before, after) {
		t.Fatalf("reads changed fixture rows: before=%v after=%v", before, after)
	}
	var codeFunds int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM payment_order_funds f JOIN payment_orders p ON p.id=f.order_id WHERE p.user_id IN (?,?) AND p.business_type='recharge_code'", owner, other).Scan(&codeFunds); err != nil || codeFunds != 0 {
		t.Fatalf("code read created refundable funds: count=%d err=%v", codeFunds, err)
	}
}

func seedRechargeCodeReadOrder(t *testing.T, db *sql.DB, userID string, cents int64, status payment.OrderStatus, creditedAt *time.Time) string {
	t.Helper()
	codeID, orderID := randomOutflowTestHex(32), randomOutflowTestHex(32)
	// 使用停用码保留多笔历史到账，不影响用户唯一活动码约束。
	if _, err := db.Exec("INSERT INTO recharge_codes(id,user_id,code,status,disabled_at) VALUES(?,?,?,'disabled',UTC_TIMESTAMP(6))", codeID, userID, randomOutflowTestHex(12)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO payment_orders(id,user_id,order_no,payment_method,payment_channel,amount,status,credited_at,expire_at,business_type,recharge_code_id,public_token_hash) VALUES(?,?,?,'alipay','alipay_main',?,?,?,UTC_TIMESTAMP(6),'recharge_code',?,?)", orderID, userID, orderID, cents, status, creditedAt, codeID, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	return orderID
}

func rechargeReadState(t *testing.T, db *sql.DB, users ...string) map[string][]string {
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
		"recharge_codes":      scopedReadRows(t, db, "SELECT * FROM recharge_codes WHERE user_id IN ("+placeholders+")", args...),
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
