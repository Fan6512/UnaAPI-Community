package mysqlrepo

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/rechargecode"
)

func TestCommittedCodeRecoveryMySQL(t *testing.T) {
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
	var name string
	if err = db.QueryRow(`SELECT DATABASE()`).Scan(&name); err != nil || !strings.HasPrefix(name, "unaapi_p0_") {
		t.Fatal("requires isolated unaapi_p0_ database")
	}
	exec := func(t *testing.T, q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	user := randomOutflowTestHex(32)
	exec(t, `INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'user','active','ready')`, user, user+"@synthetic.invalid", "synthetic")
	exec(t, `INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1)`, randomOutflowTestHex(32), user)
	code, err := rechargecode.New(db).Change(ctx, user, "create")
	if err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	for _, kind := range []string{"recharge", "recharge_code"} {
		t.Run(kind, func(t *testing.T) {
			at := time.Now().UTC().Truncate(time.Microsecond)
			o := payment.Order{ID: randomOutflowTestHex(32), UserID: user, OrderNo: randomOutflowTestHex(32), PaymentMethod: payment.MethodAlipay, PaymentChannel: payment.ChannelAlipayMain, Amount: 100, Status: payment.StatusPending, ExpireAt: at.Add(time.Hour), CreatedAt: at, UpdatedAt: at, BusinessType: kind}
			if kind == "recharge_code" {
				o.RechargeCodeID = code.ID
				o.PublicTokenHash = strings.Repeat("a", 64)
			}
			if err := repo.Create(ctx, o); err != nil {
				t.Fatal(err)
			}
			if err := repo.MarkPaid(ctx, o.OrderNo, "synthetic:"+o.ID, at, "", payment.MethodAlipay); err != nil {
				t.Fatal(err)
			}
			credited, err := repo.CreditPaidOrder(ctx, payment.CreditPaidOrderCommand{OrderNo: o.OrderNo, At: at})
			if err != nil {
				t.Fatal(err)
			}
			mutation, err := payment.PaidOrderMutation(credited, at)
			if err != nil {
				t.Fatal(err)
			}
			verify := func(wantSuccess bool) {
				t.Helper()
				_, err := repo.readCommittedPaidOrder(ctx, credited, mutation)
				if (err == nil) != wantSuccess {
					t.Fatalf("recovery success=%v want=%v err=%v", err == nil, wantSuccess, err)
				}
			}
			verify(true)
			// Recovery must not accept a matching transaction number with the wrong funds provenance.
			exec(t, `UPDATE transactions SET funding_source='other' WHERE transaction_no=?`, mutation.TransactionNo)
			verify(false)
			exec(t, `UPDATE transactions SET funding_source=? WHERE transaction_no=?`, mutation.FundingSource, mutation.TransactionNo)
			verify(true)
			var sources string
			if err = db.QueryRow(`SELECT sources FROM transactions WHERE transaction_no=?`, mutation.TransactionNo).Scan(&sources); err != nil {
				t.Fatal(err)
			}
			exec(t, `UPDATE transactions SET sources=JSON_OBJECT('activity','0.0000','recharge','0.0000','rebate','1.0000') WHERE transaction_no=?`, mutation.TransactionNo)
			verify(false)
			if _, err = repo.CreditPaidOrder(ctx, payment.CreditPaidOrderCommand{OrderNo: o.OrderNo, At: at}); err == nil {
				t.Fatal("credited replay accepted corrupt source projection")
			}
			exec(t, `UPDATE transactions SET sources=? WHERE transaction_no=?`, sources, mutation.TransactionNo)
			verify(true)
			exec(t, `UPDATE transactions SET rebate_basis_delta=1,rebate_business_date=DATE(?) WHERE transaction_no=?`, at, mutation.TransactionNo)
			verify(false)
			exec(t, `UPDATE transactions SET rebate_basis_delta=0,rebate_business_date=NULL WHERE transaction_no=?`, mutation.TransactionNo)
			verify(true)
			if kind == "recharge_code" {
				exec(t, `INSERT INTO payment_order_funds(order_id,user_id,credited_amount,available_amount,credited_at) VALUES(?,?,1,1,?)`, o.ID, user, at)
				verify(false)
				exec(t, `DELETE FROM payment_order_funds WHERE order_id=?`, o.ID)
				verify(true)
			} else {
				exec(t, `DELETE FROM payment_order_funds WHERE order_id=?`, o.ID)
				verify(false)
				exec(t, `INSERT INTO payment_order_funds(order_id,user_id,credited_amount,available_amount,credited_at) VALUES(?,?,1,1,?)`, o.ID, user, at)
				verify(true)
			}
			exec(t, `UPDATE outbox_events SET event_type='synthetic.hidden' WHERE id=?`, mutation.OutboxEventID)
			verify(false)
			exec(t, `UPDATE outbox_events SET event_type='wallet.balance.changed' WHERE id=?`, mutation.OutboxEventID)
			verify(true)
		})
	}
}
