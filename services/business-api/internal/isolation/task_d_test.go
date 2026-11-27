package isolation

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	processexec "os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	outboxmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/gopay"
	paymentmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache"
	cachemysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/mysqlrepo"
	cacheredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/redisrepo"
	"github.com/redis/go-redis/v9"
)

// Fixed loopback endpoint and opt-in prevent accidentally exercising a real database.
func TestTaskDIsolated(t *testing.T) {
	if os.Getenv("UNA_TASK_D_ISOLATED") != "1" {
		t.Skip("task-owned MySQL on 127.0.0.1:33414 required")
	}
	if runtime.GOOS != "linux" || os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Fatal("formal D-R1 acceptance requires GitHub Actions Linux")
	}
	ctx := context.Background()
	admin, err := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/?multiStatements=true&parseTime=true")
	must(t, err)
	defer admin.Close()
	database := fmt.Sprintf("task_d_isolated_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + database)
	must(t, err)
	db, err := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/"+database+"?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer db.Close()
	files, err := filepath.Glob("../../migrations/*.sql")
	must(t, err)
	sort.Strings(files)
	for _, file := range files {
		raw, err := os.ReadFile(file)
		must(t, err)
		_, err = db.Exec(string(raw))
		if err != nil {
			t.Fatalf("migration %s: %v", filepath.Base(file), err)
		}
	}
	t.Logf("applied %d original migrations to fresh task-only database", len(files))
	user := strings.Repeat("a", 32)
	exec := func(q string, args ...any) { t.Helper(); _, err := db.Exec(q, args...); must(t, err) }
	exec("INSERT INTO users(id,email,password_hash,provisioning_status) VALUES(?,?,?,'ready')", user, "task-d@example.invalid", "synthetic")
	exec("INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1)", strings.Repeat("b", 32), user)
	exec("INSERT INTO api_keys(id,user_id,name,provision_operation_id,key_hash_secure,key_hash_lookup,hmac_version,newapi_token_id) VALUES(?,?,'task-key',?, ?,?,'v1','1')", strings.Repeat("c", 32), user, strings.Repeat("2", 32), "synthetic", strings.Repeat("d", 64))
	exec("INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,cost_input_price,cost_output_price,cost_cache_hit_ratio) VALUES(?,'task-model','Task','fake','text','per_token',1,2,0.5,1,1)", strings.Repeat("e", 32))
	exec("INSERT INTO model_capabilities(id,model,max_context) VALUES(?,'task-model',4096)", strings.Repeat("f", 32))
	exec("INSERT INTO channel_mappings(id,model,channel_name,newapi_channel_id,upstream_model,synced_version) VALUES(?,'task-model','fake',1,'fake-model',1)", strings.Repeat("1", 32))
	wallets, err := wallet.NewService(walletmysql.New(db))
	must(t, err)
	_, err = wallets.CreditIneligible(ctx, wallet.WriteCommand{UserID: user, TransactionNo: "task-seed", Amount: 10000, FundingSource: wallet.FundingSourceOther})
	must(t, err)
	logs := billingmysql.New(db)
	now := time.Now().UTC().Truncate(time.Second)
	row := map[string]any{"id": "101", "created_at": now.Add(-time.Hour).Unix(), "token_id": "1", "model_name": "fake-model", "channel_id": 1, "channel_name": "fake", "request_path": "/v1/chat/completions", "is_stream": true, "prompt_tokens": 100, "completion_tokens": 50, "status": "success"}
	unavailable := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/una/internal/logs" || r.URL.Query().Get("type") != "2" {
			t.Error("wrong log contract")
		}
		if unavailable {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"contract_version": "una-billing-logs.v1", "data": []any{row}, "has_more": false, "history_start": map[string]any{"created_at": row["created_at"], "id": row["id"]}})
	}))
	defer server.Close()
	source, err := newapi.NewLogHTTPAdapter(newapi.LogHTTPAdapterConfig{BaseURL: server.URL, MachineCredential: strings.Repeat("task-d-fake-", 4), Timeout: time.Second})
	must(t, err)
	makeIngest := func() *ingest.Service {
		s, e := ingest.NewService(source, ingestmysql.New(db), ingest.Config{Overlap: time.Hour, PageSize: 10, HoldMaxRetry: 3, Now: func() time.Time { return now }})
		must(t, e)
		return s
	}
	settlement, err := billing.NewSettlement(logs, wallets)
	must(t, err)
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		must(t, db.QueryRow(q, args...).Scan(&n))
		return n
	}
	t.Run("same_second_concurrent_state_and_errors", func(t *testing.T) {
		repo := ingestmysql.New(db)
		_, e := repo.LoadState(ctx, "d-state-concurrent", time.Hour)
		must(t, e)
		state := ingest.State{Source: "d-state-concurrent", Watermark: &ingest.Cursor{CreatedAt: now, ID: "20"}}
		must(t, repo.SaveState(ctx, state, now, true))
		must(t, repo.SaveState(ctx, state, now, true))
		var wg sync.WaitGroup
		failures := make(chan error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); failures <- repo.SaveState(ctx, state, now, true) }()
		}
		wg.Wait()
		close(failures)
		for e := range failures {
			must(t, e)
		}
		newer := state
		newer.Watermark = &ingest.Cursor{CreatedAt: now.Add(time.Second), ID: "21"}
		must(t, repo.SaveState(ctx, newer, now.Add(time.Second), true))
		if e = repo.SaveState(ctx, state, now, true); !errors.Is(e, ingest.ErrSourceDrift) {
			t.Fatalf("stale state accepted: %v", e)
		}
		persisted, e := repo.ReadState(ctx, state.Source)
		must(t, e)
		if persisted.Watermark.ID != "21" {
			t.Fatal("cursor regressed")
		}
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if e = repo.SaveState(cancelled, state, now, false); !errors.Is(e, context.Canceled) {
			t.Fatalf("DB context error lost: %v", e)
		}
		if e = repo.SaveState(ctx, ingest.State{Source: "missing-state"}, now, false); !errors.Is(e, billing.ErrNotFound) {
			t.Fatal("missing state accepted")
		}
	})
	t.Run("A_B_C_E_billing", func(t *testing.T) {
		r, e := makeIngest().RunOnce(ctx)
		must(t, e)
		if r.Inserted != 1 {
			t.Fatalf("report %+v", r)
		}
		r, e = makeIngest().RunOnce(ctx)
		must(t, e)
		if r.Duplicate != 1 {
			t.Fatalf("report %+v", r)
		}
		pending, e := logs.ListUnbilled(ctx, 10)
		must(t, e)
		if len(pending) != 1 || pending[0].Cost != 200 || *pending[0].InputPriceSnapshot != 1000000 {
			t.Fatalf("usage/snapshot mismatch: %+v", pending)
		}
		exec("UPDATE model_pricing SET input_price=9 WHERE model='task-model'")
		_, e = settlement.Settle(ctx, pending[0])
		must(t, e)
		_, e = settlement.Settle(ctx, pending[0])
		must(t, e)
		b, e := wallets.Get(ctx, user)
		must(t, e)
		if b.Balance != 9998 || count("SELECT COUNT(*) FROM transactions WHERE transaction_no='bill:101'") != 1 {
			t.Fatal("duplicate or wrong debit")
		}
	})
	t.Run("D_timeout_crash_recovery", func(t *testing.T) {
		unavailable = true
		_, e := makeIngest().RunOnce(ctx)
		if e == nil {
			t.Fatal("source timeout accepted")
		}
		unavailable = false
		row["id"] = "102"
		row["created_at"] = now.Add(-59 * time.Minute).Unix()
		_, e = makeIngest().RunOnce(ctx)
		must(t, e)
		pending, e := logs.ListUnbilled(ctx, 10)
		must(t, e)
		if len(pending) != 1 {
			t.Fatal("missing new fact")
		}
		broken, e := billing.NewSettlement(&failBilled{RequestLogRepository: logs}, wallets)
		must(t, e)
		_, e = broken.Settle(ctx, pending[0])
		if e == nil {
			t.Fatal("expected post-debit failure")
		}
		findings, e := logs.LocalFindings(ctx, now, 100)
		must(t, e)
		if len(findings) == 0 {
			t.Fatal("inconsistent state not audited")
		}
		recovered, e := billing.NewSettlement(billingmysql.New(db), wallets)
		must(t, e)
		_, e = recovered.Settle(ctx, pending[0])
		must(t, e)
		if count("SELECT COUNT(*) FROM transactions WHERE transaction_no='bill:102'") != 1 {
			t.Fatal("recovery charged twice")
		}
		findings, e = logs.LocalFindings(ctx, now, 100)
		must(t, e)
		if len(findings) != 0 {
			t.Fatalf("recovery findings: %+v", findings)
		}
	})
	t.Run("F_missing_usage", func(t *testing.T) {
		row["id"] = "103"
		row["created_at"] = now.Add(-58 * time.Minute).Unix()
		row["prompt_tokens"] = nil
		row["completion_tokens"] = nil
		r, e := makeIngest().RunOnce(ctx)
		must(t, e)
		if r.Held != 1 || count("SELECT COUNT(*) FROM request_logs WHERE newapi_log_id='103'") != 0 {
			t.Fatal("unsupported success charged")
		}
		row["id"] = "104"
		row["created_at"] = now.Add(-57 * time.Minute).Unix()
		row["status"] = "timeout"
		_, e = makeIngest().RunOnce(ctx)
		must(t, e)
		n, _, e := settlement.SettleUnbilled(ctx, 10)
		must(t, e)
		if n != 1 || count("SELECT COUNT(*) FROM transactions WHERE transaction_no='bill:104'") != 0 {
			t.Fatal("missing usage fabricated debit")
		}
	})
	t.Run("insufficient_balance", func(t *testing.T) {
		row["id"] = "105"
		row["created_at"] = now.Add(-56 * time.Minute).Unix()
		row["status"] = "success"
		row["prompt_tokens"] = 10000000
		row["completion_tokens"] = 10000000
		_, e := makeIngest().RunOnce(ctx)
		must(t, e)
		_, skipped, e := settlement.SettleUnbilled(ctx, 10)
		must(t, e)
		if skipped != 1 || count("SELECT COUNT(*) FROM transactions WHERE transaction_no='bill:105'") != 0 {
			t.Fatal("insufficient debit")
		}
	})
	t.Run("linux_process_kill_recovery", func(t *testing.T) {
		killChild := func(phase, identifier string) {
			t.Helper()
			command := processexec.Command(os.Args[0], "-test.run=^TestLinuxCrashHelper$")
			command.Env = append(os.Environ(), "UNA_D_PHASE="+phase, "UNA_D_DATABASE="+database, "UNA_D_IDENTIFIER="+identifier, "UNA_D_FAKE_URL="+server.URL, "UNA_D_NOW="+now.Format(time.RFC3339))
			output, err := command.CombinedOutput()
			var exited *processexec.ExitError
			if !errors.As(err, &exited) || exited.ProcessState.String() != "signal: killed" {
				t.Fatalf("child %s: %v %s", phase, err, output)
			}
			t.Logf("actual Linux SIGKILL at %s; pid %d", phase, command.Process.Pid)
		}
		row["id"] = "106"
		row["created_at"] = now.Add(-55 * time.Minute).Unix()
		row["prompt_tokens"] = 100
		row["completion_tokens"] = 50
		killChild("ingested", "")
		r, e := makeIngest().RunOnce(ctx)
		must(t, e)
		if r.Duplicate != 1 {
			t.Fatal("ingest restart duplicate")
		}
		pending, e := logs.ListByUser(ctx, user, 100, nil)
		must(t, e)
		var target billing.RequestLog
		for _, l := range pending {
			if l.NewAPILogID == "106" {
				target = l
			}
		}
		if target.ID == "" {
			t.Fatal("crash lost ingested log")
		}
		killChild("debited", target.ID)
		_, e = settlement.Settle(ctx, target)
		must(t, e)
		if count("SELECT COUNT(*) FROM transactions WHERE transaction_no='bill:106'") != 1 {
			t.Fatal("SIGKILL recovery duplicated debit")
		}
		for _, phase := range []string{"paid", "credited"} {
			repo := paymentmysql.New(db)
			order := payment.Order{ID: strings.Repeat("7", 31) + fmt.Sprint(len(phase)), UserID: user, OrderNo: "process-" + phase, PaymentMethod: payment.MethodAlipay, PaymentChannel: payment.ChannelAlipayMain, Amount: 100, Status: payment.StatusPending, ExpireAt: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now}
			must(t, repo.Create(ctx, order))
			killChild(phase, order.OrderNo)
			// Restarted repository reuses atomic crediting; actual unattended worker is verified on its own immutable source.
			_, e = paymentmysql.New(db).CreditPaidOrder(ctx, payment.CreditPaidOrderCommand{OrderNo: order.OrderNo, At: now})
			must(t, e)
			if count("SELECT COUNT(*) FROM transactions WHERE transaction_no=?", "payment:"+order.OrderNo) != 1 {
				t.Fatal("SIGKILL duplicated credit")
			}
		}
	})
	t.Run("G_H_I_J_payment", func(t *testing.T) {
		key, e := rsa.GenerateKey(rand.Reader, 2048)
		must(t, e)
		pub, e := x509.MarshalPKIXPublicKey(&key.PublicKey)
		must(t, e)
		verifier, e := gopay.NewAlipayGateway(gopay.AlipayConfig{AppID: "task-app", PrivateKey: base64.StdEncoding.EncodeToString(x509.MarshalPKCS1PrivateKey(key)), AlipayPublicKey: base64.StdEncoding.EncodeToString(pub), NotifyURL: "https://example.invalid/callback"})
		must(t, e)
		gw := &signedGateway{Gateway: verifier}
		repo := paymentmysql.New(db)
		svc, e := payment.NewService(repo, map[payment.PaymentMethod]string{payment.MethodAlipay: gw.Channel()}, gw)
		must(t, e)
		o, e := svc.CreateOrder(ctx, user, payment.MethodAlipay, 100)
		must(t, e)
		if count("SELECT COUNT(*) FROM transactions WHERE transaction_no=?", "payment:"+o.OrderNo) != 0 {
			t.Fatal("pending credited")
		}
		request := func(status string, tamper bool) *http.Request {
			v := url.Values{"app_id": {"task-app"}, "out_trade_no": {o.OrderNo}, "trade_no": {"fake-" + o.OrderNo}, "total_amount": {"1.00"}, "gmt_payment": {"2026-10-14 10:00:00"}, "trade_status": {status}, "sign_type": {"RSA2"}}
			keys := []string{}
			for k := range v {
				if k != "sign_type" {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			parts := []string{}
			for _, k := range keys {
				parts = append(parts, k+"="+v.Get(k))
			}
			hash := sha256.Sum256([]byte(strings.Join(parts, "&")))
			sig, e := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
			must(t, e)
			v.Set("sign", base64.StdEncoding.EncodeToString(sig))
			if tamper {
				v.Set("total_amount", "2.00")
			}
			r := httptest.NewRequest("POST", "/", strings.NewReader(v.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			return r
		}
		if e = svc.HandleNotification(ctx, gw.Channel(), payment.MethodAlipay, request("TRADE_SUCCESS", true)); e == nil {
			t.Fatal("bad signature accepted")
		}
		if e = svc.HandleNotification(ctx, gw.Channel(), payment.MethodAlipay, request("WAIT_BUYER_PAY", false)); e == nil {
			t.Fatal("unpaid accepted")
		}
		broken, e := payment.NewService(&failCredit{Repository: repo}, map[payment.PaymentMethod]string{payment.MethodAlipay: gw.Channel()}, gw)
		must(t, e)
		if e = broken.HandleNotification(ctx, gw.Channel(), payment.MethodAlipay, request("TRADE_SUCCESS", false)); e == nil {
			t.Fatal("expected credit failure")
		}
		t.Logf("injected callback failure: %v", e)
		stored, e := repo.GetByOrderNo(ctx, o.OrderNo)
		must(t, e)
		if stored.Status != payment.StatusPaid || count("SELECT COUNT(*) FROM transactions WHERE transaction_no=?", "payment:"+o.OrderNo) != 0 {
			t.Fatalf("failed credit state: %s", stored.Status)
		}
		before, e := wallets.Get(ctx, user)
		must(t, e)
		restarted, e := payment.NewService(paymentmysql.New(db), map[payment.PaymentMethod]string{payment.MethodAlipay: gw.Channel()}, gw)
		must(t, e)
		stored, e = restarted.QueryOrderStatus(ctx, user, o.OrderNo)
		must(t, e)
		if stored.Status != payment.StatusCredited {
			t.Fatal("paid retry not credited")
		}
		must(t, restarted.HandleNotification(ctx, gw.Channel(), payment.MethodAlipay, request("TRADE_SUCCESS", false)))
		must(t, restarted.HandleNotification(ctx, gw.Channel(), payment.MethodAlipay, request("TRADE_FINISHED", false)))
		if e = restarted.HandleNotification(ctx, gw.Channel(), payment.MethodAlipay, request("WAIT_BUYER_PAY", false)); e == nil {
			t.Fatal("late unpaid accepted")
		}
		after, e := wallets.Get(ctx, user)
		must(t, e)
		if after.Balance-before.Balance != 10000 || count("SELECT COUNT(*) FROM transactions WHERE transaction_no=?", "payment:"+o.OrderNo) != 1 {
			t.Fatal("wrong or duplicate recharge")
		}
		o, e = svc.CreateOrder(ctx, user, payment.MethodAlipay, 100)
		must(t, e)
		unknown, e := payment.NewService(&lostCreditReply{Repository: repo}, map[payment.PaymentMethod]string{payment.MethodAlipay: gw.Channel()}, gw)
		must(t, e)
		if e = unknown.HandleNotification(ctx, gw.Channel(), payment.MethodAlipay, request("TRADE_SUCCESS", false)); e == nil {
			t.Fatal("expected lost commit acknowledgement")
		}
		must(t, restarted.HandleNotification(ctx, gw.Channel(), payment.MethodAlipay, request("TRADE_SUCCESS", false)))
		final, e := wallets.Get(ctx, user)
		must(t, e)
		if final.Balance-after.Balance != 10000 || count("SELECT COUNT(*) FROM transactions WHERE transaction_no=?", "payment:"+o.OrderNo) != 1 {
			t.Fatal("unknown commit replay duplicated credit")
		}
		if count("SELECT COUNT(*) FROM payment_orders p JOIN payment_order_funds f ON f.order_id=p.id JOIN transactions tr ON tr.transaction_no=CONCAT('payment:',p.order_no) WHERE p.status='credited' AND tr.type='recharge' AND tr.funding_source='payment' AND tr.related_order_id=p.id AND tr.amount=p.amount/100 AND f.credited_amount=tr.amount") != 4 {
			t.Fatal("payment funds/ledger reconciliation failed")
		}
		if count("SELECT COUNT(*) FROM transactions tr WHERE NOT EXISTS (SELECT 1 FROM outbox_events e WHERE e.event_type='wallet.balance.changed' AND JSON_UNQUOTE(JSON_EXTRACT(e.payload,'$.transaction_id'))=tr.id)") != 0 {
			t.Fatal("wallet outbox fact missing")
		}
		t.Log("offline RSA2 verification, tamper rejection, unpaid rejection, paid retry and duplicate callbacks passed")
	})
	t.Run("temporary_redis_projection", func(t *testing.T) {
		address := os.Getenv("UNA_TASK_D_REDIS_ADDR")
		if address != "127.0.0.1:33415" {
			t.Fatal("task-owned real Redis required")
		}
		client := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
		defer client.Close()
		snapshots, e := cachemysql.New(db).ListWalletSnapshots(ctx, "", 10)
		must(t, e)
		if len(snapshots) != 1 {
			t.Fatal("snapshot count")
		}
		cache := cacheredis.New(client, "task-d:", time.Minute)
		dispatcher := &outbox.Dispatcher{Store: outboxmysql.New(db), Handlers: map[string]outbox.Handler{walletcache.EventTypeBalanceChanged: walletcache.Consumer{Store: cache}}, WorkerID: "task-d", BatchSize: 100, Now: func() time.Time { return time.Now().Add(time.Second) }}
		_, e = dispatcher.ProcessOnce(ctx)
		must(t, e)
		if count("SELECT COUNT(*) FROM outbox_events WHERE event_type='wallet.balance.changed' AND status<>'completed'") != 0 {
			t.Fatal("outbox did not converge")
		}
		_, e = cache.Apply(ctx, snapshots[0], "task-event")
		must(t, e)
		_, e = cache.Apply(ctx, snapshots[0], "task-event")
		must(t, e)
		got, e := client.HGet(ctx, cache.Key(user), "balance").Result()
		must(t, e)
		if got != snapshots[0].Balance {
			t.Fatal("cache balance mismatch")
		}
		stale := snapshots[0]
		stale.Version--
		_, e = cache.Apply(ctx, stale, "stale-event")
		must(t, e)
		got, e = client.HGet(ctx, cache.Key(user), "version").Result()
		must(t, e)
		if got != fmt.Sprint(snapshots[0].Version) {
			t.Fatal("stale version overwrote cache")
		}
		must(t, client.FlushDB(ctx).Err())
		snapshots, e = cachemysql.New(db).ListWalletSnapshots(ctx, "", 10)
		must(t, e)
		_, e = cache.Apply(ctx, snapshots[0], "rebuild-event")
		must(t, e)
		got, e = client.HGet(ctx, cache.Key(user), "balance").Result()
		must(t, e)
		if got != snapshots[0].Balance {
			t.Fatal("rebuild mismatch")
		}
	})
	t.Run("E_real_newapi_log_to_wallet", func(t *testing.T) {
		path := os.Getenv("UNA_E_NEWAPI_LOGS_FILE")
		if path == "" {
			t.Skip("E-R1 NewAPI log capture required")
		}
		raw, e := os.ReadFile(path)
		must(t, e)
		var captured struct {
			ContractVersion string           `json:"contract_version"`
			Data            []map[string]any `json:"data"`
		}
		must(t, json.Unmarshal(raw, &captured))
		if captured.ContractVersion != "una-billing-logs.v1" || len(captured.Data) != 1 {
			t.Fatal("expected one real NewAPI billing row")
		}
		row = captured.Data[0]
		id, token, model := fmt.Sprint(row["id"]), fmt.Sprint(row["token_id"]), fmt.Sprint(row["model_name"])
		channel, ok := row["channel_id"].(float64)
		if !ok || id == "" || token == "" || model == "" || count("SELECT COUNT(*) FROM request_logs WHERE newapi_log_id=?", id) != 0 {
			t.Fatal("real NewAPI log collides with test facts or lacks identifiers")
		}
		exec("UPDATE api_keys SET newapi_token_id=? WHERE user_id=?", token, user)
		exec("UPDATE channel_mappings SET upstream_model=?,newapi_channel_id=?,channel_name='fake-cmcc' WHERE model='task-model'", model, uint64(channel))
		r, e := makeIngest().RunOnce(ctx)
		must(t, e)
		if r.Inserted != 1 {
			t.Fatalf("real NewAPI row not ingested: %+v", r)
		}
		facts, e := logs.ListByUser(ctx, user, 100, nil)
		must(t, e)
		var fact billing.RequestLog
		for _, item := range facts {
			if item.NewAPILogID == id {
				fact = item
			}
		}
		if fact.ID == "" {
			t.Fatal("real NewAPI row missing from Business ledger")
		}
		_, e = settlement.Settle(ctx, fact)
		must(t, e)
		_, e = makeIngest().RunOnce(ctx)
		must(t, e)
		_, e = settlement.Settle(ctx, fact)
		must(t, e)
		if count("SELECT COUNT(*) FROM request_logs WHERE newapi_log_id=?", id) != 1 || count("SELECT COUNT(*) FROM transactions WHERE transaction_no=?", "bill:"+id) != 1 {
			t.Fatal("real NewAPI log replay duplicated debit")
		}
	})
	t.Log("real Redis projection/rebuild verified; container restarts tested separately by workflow")
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type failBilled struct{ billing.RequestLogRepository }

func (*failBilled) MarkBilled(context.Context, string, time.Time) error {
	return errors.New("synthetic crash after wallet commit")
}

type failCredit struct{ payment.Repository }

func (*failCredit) CreditPaidOrder(context.Context, payment.CreditPaidOrderCommand) (payment.Order, error) {
	return payment.Order{}, errors.New("synthetic failure before credit")
}

type signedGateway struct{ payment.Gateway }

type lostCreditReply struct{ payment.Repository }

func (r *lostCreditReply) CreditPaidOrder(ctx context.Context, c payment.CreditPaidOrderCommand) (payment.Order, error) {
	o, e := r.Repository.CreditPaidOrder(ctx, c)
	if e != nil {
		return o, e
	}
	return o, errors.New("synthetic lost commit acknowledgement")
}

func (*signedGateway) CreatePayment(context.Context, payment.Order) (payment.PaymentIntent, error) {
	return payment.PaymentIntent{PaymentURL: "https://example.invalid/fake-qr"}, nil
}
func (*signedGateway) QueryOrder(context.Context, string) (payment.GatewayOrder, error) {
	return payment.GatewayOrder{}, fmt.Errorf("unexpected provider query")
}
func (*signedGateway) CloseOrder(context.Context, string) error { return nil }
