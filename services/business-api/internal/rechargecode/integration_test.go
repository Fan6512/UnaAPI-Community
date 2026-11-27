package rechargecode_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	paymentmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/youqian"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/rechargecode"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	"github.com/gin-gonic/gin"
)

type queryGateway struct {
	payment.Gateway
	result payment.GatewayOrder
}

func (g *queryGateway) QueryOrder(context.Context, string) (payment.GatewayOrder, error) {
	return g.result, nil
}
func id() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// Synthetic fixtures remain in the explicitly isolated DB for independent reconciliation.
func TestPersistentRechargeCodeMySQL(t *testing.T) {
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
		t.Fatal("requires isolated unaapi_p0_ database", err)
	}
	owner := id()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'user','active','ready')`, owner, owner+"@synthetic.invalid", "synthetic")
	exec(`INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1)`, id(), owner)
	codes := rechargecode.New(db)
	var wg sync.WaitGroup
	results := make(chan string, 10)
	failures := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := codes.Change(ctx, owner, "create")
			if err != nil {
				failures <- err
				return
			}
			results <- c.Code
		}()
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	var generated string
	for c := range results {
		if generated != "" && generated != c {
			t.Fatal("concurrent creation produced different active codes")
		}
		generated = c
	}
	current, err := codes.Current(ctx, owner)
	if err != nil || current == nil {
		t.Fatal(err)
	}
	reopened, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := rechargecode.New(reopened).Current(ctx, owner)
	reopened.Close()
	if err != nil || persisted == nil || persisted.Code != generated {
		t.Fatal("code lost across repository/database connection restart", err)
	}
	cfg := youqian.Config{CashierURL: "https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=synthetic", MD5Key: "synthetic-key", AgentNo: "synthetic-agent", MchNo: "synthetic-merchant"}
	ali, _ := youqian.NewGateway(cfg, payment.MethodAlipay)
	wx, _ := youqian.NewGateway(cfg, payment.MethodWechat)
	a, w := &queryGateway{Gateway: ali, result: payment.GatewayOrder{State: payment.GatewayStatePending}}, &queryGateway{Gateway: wx, result: payment.GatewayOrder{State: payment.GatewayStatePending}}
	repo := paymentmysql.New(db)
	svc, err := payment.NewService(repo, map[payment.PaymentMethod]string{payment.MethodAlipay: payment.ChannelYouqianMain, payment.MethodWechat: payment.ChannelYouqianMain}, a, w)
	if err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	rechargecode.NewHandler(codes, svc).RegisterPublic(router.Group("/public"))
	request := func(path string, body any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", "/public/"+path, strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		var payload map[string]any
		if err = json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
			t.Fatal(err, res.Body.String())
		}
		return res.Code, payload
	}
	status, lookup := request("resolve", map[string]any{"code": current.Display()})
	if status != 200 || lookup["recipient"] == "" || strings.Contains(string(mustJSON(lookup)), "synthetic.invalid") || strings.Contains(string(mustJSON(lookup)), owner) {
		t.Fatal("public recipient privacy", status, lookup)
	}
	for _, amount := range []int64{99, payment.MaxOrderAmountCents + 1} {
		status, _ = request("orders", map[string]any{"code": generated, "amount": amount})
		if status != 400 {
			t.Fatal("amount accepted", status, amount)
		}
	}
	status, created := request("orders", map[string]any{"code": generated, "amount": 125})
	if status != 201 {
		t.Fatal(status, created)
	}
	publicOrder := created["order"].(map[string]any)
	orderNo := publicOrder["order_no"].(string)
	token := created["status_token"].(string)
	for _, forbidden := range []string{"user_id", "transaction_id", "callback_data", "payment_channel", "recharge_code_id", "public_token_hash"} {
		if _, ok := publicOrder[forbidden]; ok {
			t.Fatal("public order leaks", forbidden)
		}
	}
	order, err := repo.GetByOrderNo(ctx, orderNo)
	if err != nil || order.UserID != owner || order.BusinessType != "recharge_code" || order.PublicTokenHash == token {
		t.Fatal("missing persisted recipient/type/hashed token", order, err)
	}
	status, _ = request("status", map[string]any{"order_no": orderNo})
	if status != 403 {
		t.Fatal("missing token accepted", status)
	}
	status, _ = request("status", map[string]any{"order_no": orderNo, "status_token": strings.Repeat("0", 64)})
	if status != 403 {
		t.Fatal("bad token accepted", status)
	}
	if _, err = svc.QueryOrderStatus(ctx, id(), orderNo); !errors.Is(err, payment.ErrForbidden) {
		t.Fatal("ownedOrder expanded", err)
	}
	status, _ = request("status", map[string]any{"order_no": orderNo, "status_token": token})
	if status != 200 {
		t.Fatal("anonymous credential rejected", status)
	}
	second, secondToken, err := svc.CreateCodeOrder(ctx, owner, current.ID, payment.MethodScan, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.QueryCodeOrderStatus(ctx, second.OrderNo, token); !errors.Is(err, payment.ErrForbidden) {
		t.Fatal("cross order token accepted", err)
	}
	next, err := codes.Change(ctx, owner, "rotate")
	if err != nil || next.Code == generated {
		t.Fatal("rotate", err)
	}
	if _, _, err = codes.Resolve(ctx, generated); !errors.Is(err, rechargecode.ErrUnavailable) {
		t.Fatal("old code resolves", err)
	}
	if _, _, err = svc.CreateCodeOrder(ctx, owner, current.ID, payment.MethodScan, 100); !errors.Is(err, payment.ErrForbidden) {
		t.Fatal("stale resolved code can create", err)
	}
	if _, err = codes.Change(ctx, owner, "disable"); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE users SET status='suspended' WHERE id=?`, owner)
	if _, _, err = svc.CreateCodeOrder(ctx, owner, next.ID, payment.MethodScan, 100); !errors.Is(err, payment.ErrForbidden) {
		t.Fatal("inactive recipient accepted", err)
	}
	paidAt := time.Now().UTC().Truncate(time.Second)
	settle := func(o payment.Order, queryToken string) {
		t.Helper()
		params := map[string]string{"mchOrderNo": o.OrderNo, "payOrderId": id(), "agentNo": cfg.AgentNo, "mchNo": cfg.MchNo, "state": "2", "wayCode": "WX_JSAPI", "amount": fmtCents(o.Amount), "successTime": paidAt.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")}
		params["sign"], _ = youqian.SignMD5(params, cfg.MD5Key)
		raw, _ := json.Marshal(params)
		a.result = payment.GatewayOrder{State: payment.GatewayStatePaid, PaymentMethod: payment.MethodWechat, TransactionID: params["payOrderId"], Amount: o.Amount, PaidAt: paidAt}
		w.result = a.result
		errs := make(chan error, 6)
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				if i%2 == 0 {
					errs <- svc.HandleNotification(ctx, payment.ChannelYouqianMain, payment.MethodWechat, httptest.NewRequest("POST", "/", strings.NewReader(string(raw))))
				} else if queryToken != "" {
					_, err := svc.QueryCodeOrderStatus(ctx, o.OrderNo, queryToken)
					errs <- err
				} else {
					_, err := svc.QueryOrderStatus(ctx, owner, o.OrderNo)
					errs <- err
				}
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	settle(order, token)
	settle(second, secondToken)
	exec(`UPDATE users SET status='active' WHERE id=?`, owner)
	normal, err := svc.CreateOrder(ctx, owner, payment.MethodScan, 200)
	if err != nil {
		t.Fatal(err)
	}
	settle(normal, "")
	var balance, eligible string
	if err = db.QueryRow(`SELECT CAST(balance AS CHAR),CAST(rebate_eligible_balance AS CHAR) FROM wallets WHERE user_id=?`, owner).Scan(&balance, &eligible); err != nil || balance != "4.2500" || eligible != "2.0000" {
		t.Fatal("wallet reconciliation", balance, eligible, err)
	}
	var activity string
	var count int
	if err = db.QueryRow(`SELECT COUNT(*),CAST(SUM(amount) AS CHAR) FROM transactions WHERE user_id=? AND type='recharge' AND funding_source='redemption_code' AND CAST(JSON_UNQUOTE(JSON_EXTRACT(sources,'$.activity')) AS DECIMAL(12,4))=amount AND CAST(JSON_UNQUOTE(JSON_EXTRACT(sources,'$.recharge')) AS DECIMAL(12,4))=0 AND rebate_basis_delta=0 AND rebate_eligible_delta=0`, owner).Scan(&count, &activity); err != nil || count != 2 || activity != "2.2500" {
		t.Fatal("activity ledger reconciliation", count, activity, err)
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM payment_order_funds WHERE user_id=?`, owner).Scan(&count); err != nil || count != 1 {
		t.Fatal("code order created refundable funds", count, err)
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM payment_orders p JOIN transactions t ON t.transaction_no=CONCAT('payment:',p.order_no) AND t.related_order_id=p.id AND t.user_id=p.user_id AND t.amount=p.amount/100 WHERE p.user_id=? AND p.status='credited'`, owner).Scan(&count); err != nil || count != 3 {
		t.Fatal("order/ledger reconciliation", count, err)
	}
	reads, err := svc.ListRechargeRecords(ctx, owner, "", 20)
	if err != nil || len(reads.Records) != 3 {
		t.Fatal("unified recharge records missing credited orders", reads, err)
	}
	var total wallet.Amount
	var codeRecords int
	for _, record := range reads.Records {
		total += record.Amount
		if record.Source == "recharge_code" {
			codeRecords++
		} else if record.Source != "recharge" || record.Amount != 20000 {
			t.Fatal("unexpected ordinary recharge", record)
		}
	}
	if total != 42500 || codeRecords != 2 {
		t.Fatal("unified recharge source/amount mismatch", total, codeRecords)
	}
	records, err := codes.Records(ctx, owner)
	if err != nil || len(records) != 2 {
		t.Fatal("received records", records, err)
	}
	// Code orders cannot reserve original-payment refunds; activity cannot fund agent withdrawals.
	refund := payment.Outflow{ID: id(), UserID: owner, Kind: payment.OutflowRefund, OrderID: order.ID, Amount: wallet.Amount(order.Amount) * 100, CreatedAt: time.Now().UTC()}
	if _, err = repo.ReserveOutflow(ctx, refund); err == nil {
		t.Fatal("code refund accepted")
	}
	exec(`INSERT INTO referral_profiles(user_id,referral_code,role,agent_status) VALUES(?,?,'agent','active')`, owner, id())
	if _, err = repo.ReserveOutflow(ctx, payment.Outflow{ID: id(), UserID: owner, Kind: payment.OutflowWithdrawal, Amount: 30000, CreatedAt: time.Now().UTC()}); !errors.Is(err, wallet.ErrInsufficientBalance) {
		t.Fatal("activity funded withdrawal", err)
	}
	t.Logf("SYNTHETIC owner=%s code=%s code_orders=2 normal_orders=1 balance=%s activity=2.2500 recharge=%s ledger=3 funds=1", owner, generated, balance, eligible)
}
func fmtCents(n int64) string { b, _ := json.Marshal(n); return string(b) }
func mustJSON(v any) []byte   { b, _ := json.Marshal(v); return b }
