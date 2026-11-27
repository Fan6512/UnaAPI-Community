package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/youqian"
)

type crossscanQueryGateway struct {
	payment.Gateway
	result payment.GatewayOrder
}

func (g *crossscanQueryGateway) QueryOrder(context.Context, string) (payment.GatewayOrder, error) {
	return g.result, nil
}

func TestCrossMethodMySQLCreditsOnce(t *testing.T) {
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
	if err := db.QueryRow("SELECT DATABASE()").Scan(&name); err != nil || !strings.HasPrefix(name, "unaapi_crossscan_verify_") {
		t.Fatal("requires dedicated crossscan verification database")
	}
	ctx := context.Background()
	repo := New(db)
	cfg := youqian.Config{CashierURL: "https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=test-only", MD5Key: "test-key", AgentNo: "test-agent", MchNo: "test-merchant"}
	ali, _ := youqian.NewGateway(cfg, payment.MethodAlipay)
	wx, _ := youqian.NewGateway(cfg, payment.MethodWechat)
	a, w := &crossscanQueryGateway{Gateway: ali}, &crossscanQueryGateway{Gateway: wx}
	svc, _ := payment.NewService(repo, map[payment.PaymentMethod]string{payment.MethodAlipay: payment.ChannelYouqianMain, payment.MethodWechat: payment.ChannelYouqianMain}, a, w)
	for _, actual := range []payment.PaymentMethod{payment.MethodAlipay, payment.MethodWechat} {
		t.Run(string(actual), func(t *testing.T) {
			user := randomOutflowTestHex(32)
			if _, err := db.Exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'user','active','ready')", user, user+"@test", "test"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1)", randomOutflowTestHex(32), user); err != nil {
				t.Fatal(err)
			}
			selected, code := payment.MethodWechat, "ALI_QR"
			if actual == payment.MethodWechat {
				selected, code = payment.MethodAlipay, "WX_JSAPI"
			}
			order, err := svc.CreateOrder(ctx, user, payment.MethodScan, 100)
			if err != nil {
				t.Fatal(err)
			}
			params := map[string]string{"mchOrderNo": order.OrderNo, "payOrderId": randomOutflowTestHex(32), "agentNo": cfg.AgentNo, "mchNo": cfg.MchNo, "state": "2", "wayCode": code, "amount": "100", "successTime": "2026-10-10 15:00:00"}
			params["sign"], _ = youqian.SignMD5(params, cfg.MD5Key)
			raw, _ := json.Marshal(params)
			paidAt, _ := time.ParseInLocation("2006-01-02 15:04:05", params["successTime"], time.FixedZone("Asia/Shanghai", 8*60*60))
			a.result = payment.GatewayOrder{State: payment.GatewayStatePaid, TransactionID: params["payOrderId"], Amount: 100, PaymentMethod: actual, PaidAt: paidAt.UTC()}
			w.result = a.result
			var wg sync.WaitGroup
			failures := make(chan error, 6)
			for i := 0; i < 6; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					if i%2 == 0 {
						_, err := svc.QueryOrderStatus(ctx, user, order.OrderNo)
						failures <- err
					} else {
						failures <- svc.HandleNotification(ctx, payment.ChannelYouqianMain, actual, httptest.NewRequest("POST", "/", strings.NewReader(string(raw))))
					}
				}(i)
			}
			wg.Wait()
			close(failures)
			for err := range failures {
				if err != nil {
					t.Fatal(err)
				}
			}
			got, err := repo.GetByOrderNo(ctx, order.OrderNo)
			if err != nil || got.Status != payment.StatusCredited || got.PaymentMethod != actual {
				t.Fatalf("order=%+v err=%v", got, err)
			}
			var balance string
			var count int
			if err := db.QueryRow("SELECT CAST(balance AS CHAR) FROM wallets WHERE user_id=?", user).Scan(&balance); err != nil || balance != "1.0000" {
				t.Fatalf("balance=%s err=%v", balance, err)
			}
			if err := db.QueryRow("SELECT COUNT(*) FROM transactions WHERE user_id=?", user).Scan(&count); err != nil || count != 1 {
				t.Fatalf("credits=%d err=%v", count, err)
			}
			if err := repo.MarkPaid(ctx, order.OrderNo, params["payOrderId"], time.Now(), "", selected); err == nil {
				t.Fatal("settled method rewritten")
			}
		})
	}
}
