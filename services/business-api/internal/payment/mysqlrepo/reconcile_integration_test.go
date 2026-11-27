package mysqlrepo

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/youqian"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/rechargecode"
)

func TestReconcileMySQLCodeAndRechargeAfterRestart(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var name string
	if err = db.QueryRow("SELECT DATABASE()").Scan(&name); err != nil || !strings.HasPrefix(name, "unaapi_p0_") {
		t.Fatal("requires isolated unaapi_p0_ database")
	}
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"recharge", "recharge_code"} {
		t.Run(kind, func(t *testing.T) {
			user := randomOutflowTestHex(32)
			exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'user','active','ready')", user, user+"@synthetic.invalid", "synthetic")
			exec("INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1)", randomOutflowTestHex(32), user)
			cfg := youqian.Config{CashierURL: "https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=test-only", MD5Key: "test-key", AgentNo: "test-agent", MchNo: "test-merchant"}
			ali, _ := youqian.NewGateway(cfg, payment.MethodAlipay)
			wx, _ := youqian.NewGateway(cfg, payment.MethodWechat)
			a := &crossscanQueryGateway{Gateway: ali, result: payment.GatewayOrder{State: payment.GatewayStatePending}}
			w := &crossscanQueryGateway{Gateway: wx}
			newService := func() payment.CodeService {
				svc, err := payment.NewService(New(db), map[payment.PaymentMethod]string{payment.MethodAlipay: payment.ChannelYouqianMain, payment.MethodWechat: payment.ChannelYouqianMain}, a, w)
				if err != nil {
					t.Fatal(err)
				}
				return svc
			}
			svc := newService()
			var order payment.Order
			var err error
			if kind == "recharge_code" {
				code, codeErr := rechargecode.New(db).Change(ctx, user, "create")
				if codeErr != nil {
					t.Fatal(codeErr)
				}
				order, _, err = svc.CreateCodeOrder(ctx, user, code.ID, payment.MethodScan, 100)
				if err == nil {
					_, err = rechargecode.New(db).Change(ctx, user, "disable")
				}
			} else {
				order, err = svc.CreateOrder(ctx, user, payment.MethodScan, 100)
			}
			if err != nil {
				t.Fatal(err)
			}
			exec("UPDATE users SET status='suspended' WHERE id=?", user)
			exec("UPDATE payment_orders SET expire_at=? WHERE id=?", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), order.ID)
			scan := func() payment.Order {
				t.Helper()
				cursor := ""
				for {
					orders, err := New(db).ScanUncredited(ctx, cursor, 100)
					if err != nil {
						t.Fatal(err)
					}
					for _, got := range orders {
						if got.ID == order.ID {
							return got
						}
					}
					if len(orders) < 100 {
						t.Fatal("old pending order missing from sweep")
					}
					cursor = orders[len(orders)-1].OrderNo
				}
			}
			pending := scan()
			if pending.BusinessType != kind || pending.RechargeCodeID != order.RechargeCodeID || pending.PublicTokenHash != order.PublicTokenHash {
				t.Fatal("scanner lost persisted business identity")
			}
			if checked, credited, failed := payment.ReconcileOrders(ctx, svc, []payment.Order{pending}); checked != 1 || credited != 0 || failed != 0 {
				t.Fatal("provider pending must remain retryable beyond local TTL")
			}
			a.result = payment.GatewayOrder{}
			if _, credited, failed := payment.ReconcileOrders(ctx, svc, []payment.Order{scan()}); credited != 0 || failed != 1 {
				t.Fatal("unknown provider result must remain uncredited and retryable")
			}
			pending = scan()
			a.result = payment.GatewayOrder{State: payment.GatewayStatePaid, PaymentMethod: payment.MethodWechat, Amount: 100, TransactionID: "synthetic:" + order.ID, PaidAt: time.Now().UTC()}
			w.result = a.result
			// Recreate service/repository over persisted orders; race the same payment.
			var wg sync.WaitGroup
			failures := make(chan int, 4)
			for i := 0; i < 4; i++ {
				restarted := newService()
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, _, failed := payment.ReconcileOrders(ctx, restarted, []payment.Order{pending})
					failures <- failed
				}()
			}
			wg.Wait()
			close(failures)
			for failed := range failures {
				if failed != 0 {
					t.Fatal("concurrent reconciliation failed")
				}
			}
			got, err := New(db).GetByOrderNo(ctx, order.OrderNo)
			if err != nil || got.Status != payment.StatusCredited || got.BusinessType != kind || got.UserID != user {
				t.Fatalf("order=%+v err=%v", got, err)
			}
			var source, activity, recharge, balance, promo, eligible string
			var transactions, outbox, funds int
			if err := db.QueryRow("SELECT funding_source,JSON_UNQUOTE(JSON_EXTRACT(sources,'$.activity')),JSON_UNQUOTE(JSON_EXTRACT(sources,'$.recharge')) FROM transactions WHERE transaction_no=? AND user_id=?", "payment:"+order.OrderNo, user).Scan(&source, &activity, &recharge); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT CAST(balance AS CHAR),CAST(promo_balance AS CHAR),CAST(rebate_eligible_balance AS CHAR) FROM wallets WHERE user_id=?", user).Scan(&balance, &promo, &eligible); err != nil {
				t.Fatal(err)
			}
			for _, check := range []struct {
				query string
				arg   string
				count *int
			}{
				{"SELECT COUNT(*) FROM transactions WHERE user_id=?", user, &transactions},
				{"SELECT COUNT(*) FROM outbox_events o JOIN wallets w ON w.id=o.aggregate_id WHERE w.user_id=? AND o.event_type='wallet.balance.changed'", user, &outbox},
				{"SELECT COUNT(*) FROM payment_order_funds WHERE order_id=?", order.ID, &funds},
			} {
				if err := db.QueryRow(check.query, check.arg).Scan(check.count); err != nil {
					t.Fatal(err)
				}
			}
			if transactions != 1 || outbox != 1 || balance != "1.0000" || promo != "0.0000" {
				t.Fatalf("transactions=%d outbox=%d balance=%s promo=%s", transactions, outbox, balance, promo)
			}
			if kind == "recharge_code" {
				if source != "redemption_code" || activity != "1.0000" || recharge != "0.0000" || eligible != "0.0000" || funds != 0 {
					t.Fatalf("code source=%s activity=%s recharge=%s eligible=%s funds=%d", source, activity, recharge, eligible, funds)
				}
			} else if source != "payment" || activity != "0.0000" || recharge != "1.0000" || eligible != "1.0000" || funds != 1 {
				t.Fatalf("recharge source=%s activity=%s recharge=%s eligible=%s funds=%d", source, activity, recharge, eligible, funds)
			}
		})
	}
}
