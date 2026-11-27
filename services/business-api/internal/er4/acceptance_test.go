package er4

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	paymentmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/youqian"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache"
	cachemysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/mysqlrepo"
	cacheredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/redisrepo"
	"github.com/redis/go-redis/v9"
)

const user = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const credential = "er4-synthetic-machine-credential-000000000000"

var ctx = context.Background()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func guard(t *testing.T) {
	t.Helper()
	if os.Getenv("UNA_E_R4") != "1" {
		t.Skip("E-R4 opt-in only")
	}
	if runtime.GOOS != "linux" || os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Fatal("GitHub Ubuntu only")
	}
}
func open(t *testing.T, name string) *sql.DB {
	t.Helper()
	if !regexp.MustCompile(`^er4_[a-z0-9_]+$`).MatchString(name) {
		t.Fatal("isolated schema guard")
	}
	db, e := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/"+name+"?multiStatements=true&parseTime=true&loc=UTC")
	must(t, e)
	t.Cleanup(func() { db.Close() })
	return db
}
func query(t *testing.T, db *sql.DB, q string, args ...any) string {
	t.Helper()
	var s string
	must(t, db.QueryRow(q, args...).Scan(&s))
	return s
}
func execute(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	_, e := db.Exec(q, args...)
	must(t, e)
}
func fresh(t *testing.T, suffix string) (string, *sql.DB) {
	t.Helper()
	name := fmt.Sprintf("er4_%s_%d", suffix, time.Now().UnixNano())
	admin, e := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/?multiStatements=true")
	must(t, e)
	defer admin.Close()
	execute(t, admin, "CREATE DATABASE "+name)
	db := open(t, name)
	files, e := filepath.Glob("../../migrations/*.sql")
	must(t, e)
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("no migrations")
	}
	for _, p := range files {
		b, e := os.ReadFile(p)
		must(t, e)
		execute(t, db, string(b))
	}
	execute(t, db, "INSERT INTO users(id,email,password_hash,provisioning_status) VALUES(?,?,'synthetic','ready')", user, name+"@example.invalid")
	execute(t, db, "INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1)", strings.Repeat("b", 32), user)
	return name, db
}
func kill() { p, _ := os.FindProcess(os.Getpid()); _ = p.Kill(); select {} }

type crashIngest struct{ ingest.Repository }

func (r crashIngest) StoreResolved(c context.Context, l billing.RequestLog, at time.Time) (bool, error) {
	ok, e := r.Repository.StoreResolved(c, l, at)
	if e == nil {
		kill()
	}
	return ok, e
}

type crashComplete struct{ outbox.Store }

func (r crashComplete) Complete(context.Context, outbox.Lease) error { kill(); return nil }

func gateways(t *testing.T) payment.Service {
	t.Helper()
	db := open(t, os.Getenv("ER4_DB"))
	var g []payment.Gateway
	for _, m := range []payment.PaymentMethod{payment.MethodAlipay, payment.MethodWechat} {
		v, e := youqian.NewGateway(youqian.Config{CashierURL: "https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=synthetic", MD5Key: "synthetic-md5-key", AgentNo: "fake-agent", MchNo: "fake-merchant"}, m)
		must(t, e)
		g = append(g, v)
	}
	s, e := payment.NewService(paymentmysql.New(db), map[payment.PaymentMethod]string{payment.MethodAlipay: payment.ChannelYouqianMain, payment.MethodWechat: payment.ChannelYouqianMain}, g...)
	must(t, e)
	return s
}

// This helper is compiled independently against fixed E-R2 and S1 archives.
func TestER4Child(t *testing.T) {
	if os.Getenv("ER4_ACTION") == "" {
		t.Skip("subprocess only")
	}
	guard(t)
	db := open(t, os.Getenv("ER4_DB"))
	action := os.Getenv("ER4_ACTION")
	switch action {
	case "ingest", "ingest-kill", "decode-old":
		source, e := newapi.NewLogHTTPAdapter(newapi.LogHTTPAdapterConfig{BaseURL: os.Getenv("ER4_FAKE"), MachineCredential: credential})
		must(t, e)
		if action == "decode-old" {
			_, e = source.ListBillingLogs(ctx, ingest.PageRequest{Start: time.Now().Add(-24 * time.Hour), End: time.Now(), Limit: 2})
			if !errors.Is(e, newapi.ErrInvalidResponse) {
				t.Fatalf("expected old decoder rejection: %v", e)
			}
			return
		}
		var repo ingest.Repository = ingestmysql.New(db)
		if action == "ingest-kill" {
			repo = crashIngest{repo}
		}
		s, e := ingest.NewService(source, repo, ingest.Config{Overlap: 24 * time.Hour, PageSize: 2, HoldMaxRetry: 3})
		must(t, e)
		r, e := s.RunOnce(ctx)
		must(t, e)
		t.Logf("ingest report %+v", r)
	case "settle":
		w, e := wallet.NewService(walletmysql.New(db))
		must(t, e)
		s, e := billing.NewSettlement(billingmysql.New(db), w)
		must(t, e)
		for i := 0; i < 100; i++ {
			n, skipped, e := s.SettleUnbilled(ctx, 100)
			must(t, e)
			if skipped != 0 {
				t.Fatal("unexpected insufficient balance")
			}
			if n == 0 {
				return
			}
		}
		t.Fatal("settlement failed to converge")
	case "create":
		s := gateways(t)
		o, e := s.CreateOrder(ctx, user, payment.MethodScan, 100)
		must(t, e)
		must(t, os.WriteFile(os.Getenv("ER4_ORDER_FILE"), []byte(o.OrderNo), 0600))
	case "callback":
		s := gateways(t)
		data := paidData(os.Getenv("ER4_ORDER"))
		sign, e := youqian.SignMD5(data, "synthetic-md5-key")
		must(t, e)
		data["sign"] = sign
		b, e := json.Marshal(data)
		must(t, e)
		req := httptest.NewRequest("POST", "/fake-callback", strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		must(t, s.HandleNotification(ctx, payment.ChannelYouqianMain, payment.MethodAlipay, req))
	case "credit":
		w, e := wallet.NewService(walletmysql.New(db))
		must(t, e)
		_, e = w.CreditIneligible(ctx, wallet.WriteCommand{UserID: user, TransactionNo: os.Getenv("ER4_TX"), Amount: 10000, FundingSource: wallet.FundingSourceOther})
		must(t, e)
	case "dispatch", "dispatch-kill", "dispatch-invalid":
		client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
		defer client.Close()
		store := cacheredis.New(client, "er4:"+os.Getenv("ER4_DB")+":", 2*time.Second)
		// Match S1 startup order: rebuild authoritative MySQL snapshots before dispatch.
		if action != "dispatch-invalid" {
			_, e := (walletcache.Reconciler{Source: cachemysql.New(db), Store: store}).RunOnce(ctx)
			must(t, e)
		}
		var repo outbox.Store = outboxmysql.New(db)
		if action == "dispatch-kill" {
			repo = crashComplete{repo}
		}
		d := outbox.Dispatcher{Store: repo, Handlers: map[string]outbox.Handler{walletcache.EventTypeBalanceChanged: walletcache.Consumer{Store: store}}, WorkerID: fmt.Sprint(os.Getpid()), BatchSize: 100, MaxAttempts: 2, LockTimeout: time.Second, BaseBackoff: time.Second, Now: func() time.Time { return time.Now() }}
		_, e := d.ProcessOnce(ctx)
		must(t, e)
	default:
		t.Fatal("unknown child action")
	}
}
func child(t *testing.T, binary, name, action string, extra ...string) {
	t.Helper()
	c := exec.Command(binary, "-test.run=^TestER4Child$", "-test.v")
	c.Env = append(os.Environ(), "ER4_DB="+name, "ER4_ACTION="+action)
	c.Env = append(c.Env, extra...)
	b, e := c.CombinedOutput()
	if strings.HasSuffix(action, "-kill") {
		var x *exec.ExitError
		if !errors.As(e, &x) || x.ProcessState.String() != "signal: killed" {
			t.Fatalf("expected SIGKILL: %v %s", e, b)
		}
	} else if e != nil {
		t.Fatalf("%s: %v %s", action, e, b)
	}
	t.Logf("%s: %s", action, b)
}
func paidData(order string) map[string]string {
	return map[string]string{"mchOrderNo": order, "mchNo": "fake-merchant", "agentNo": "fake-agent", "amount": "100", "state": "2", "wayCode": "ALI_QR", "payOrderId": "tx-" + order, "successTime": "2026-10-14 10:00:00"}
}

func TestER4Logs(t *testing.T) {
	guard(t)
	name, db := fresh(t, "logs")
	rollback := os.Getenv("ER4_ROLLBACK_BINARY")
	current := os.Args[0]
	execute(t, db, "INSERT INTO api_keys(id,user_id,name,provision_operation_id,key_hash_secure,key_hash_lookup,hmac_version,newapi_token_id) VALUES(?,?,'key',?,? ,?,'v1','1')", strings.Repeat("c", 32), user, strings.Repeat("2", 32), "synthetic", strings.Repeat("d", 64))
	execute(t, db, "INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,cost_input_price,cost_output_price,cost_cache_hit_ratio) VALUES(?,'task-model','Task','fake','text','per_token',1,2,0.5,1,1)", strings.Repeat("e", 32))
	execute(t, db, "INSERT INTO model_capabilities(id,model,max_context) VALUES(?,'task-model',4096)", strings.Repeat("f", 32))
	execute(t, db, "INSERT INTO channel_mappings(id,model,channel_name,newapi_channel_id,upstream_model,synced_version) VALUES(?,'task-model','fake',1,'fake-model',1)", strings.Repeat("1", 32))
	child(t, current, name, "credit", "ER4_TX=seed")
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second).Unix()
	rows := []map[string]any{}
	for i := 1; i <= 5; i++ {
		r := map[string]any{"id": fmt.Sprintf("%03d", i), "created_at": at + int64(i), "token_id": "1", "model_name": "fake-model", "channel_id": 1, "channel_name": "fake", "is_stream": false, "prompt_tokens": 100, "completion_tokens": 50, "status": "success"}
		if i > 1 {
			r["request_id"] = "same-correlation-id"
		}
		rows = append(rows, r)
	}
	path := filepath.Join(t.TempDir(), "durable-logs.json")
	b, e := json.Marshal(rows)
	must(t, e)
	must(t, os.WriteFile(path, b, 0600))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/una/internal/logs" || r.Header.Get("Authorization") != "Bearer "+credential {
			w.WriteHeader(403)
			return
		}
		raw, e := os.ReadFile(path)
		if e != nil {
			t.Error(e)
			return
		}
		var durable []map[string]any
		if json.Unmarshal(raw, &durable) != nil {
			t.Error("fixture decode")
			return
		}
		start, _ := strconv.ParseInt(r.URL.Query().Get("start_timestamp"), 10, 64)
		end, _ := strconv.ParseInt(r.URL.Query().Get("end_timestamp"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		selected := []map[string]any{}
		for _, item := range durable {
			ts := int64(item["created_at"].(float64))
			id := item["id"].(string)
			if ts >= start && ts <= end && (r.URL.Query().Get("after_id") == "" || id > r.URL.Query().Get("after_id")) {
				selected = append(selected, item)
			}
		}
		more := len(selected) > limit
		if more {
			selected = selected[:limit]
		}
		var next any
		if more {
			last := selected[len(selected)-1]
			next = map[string]any{"created_at": last["created_at"], "id": last["id"]}
		}
		var history any
		if len(durable) > 0 {
			history = map[string]any{"created_at": durable[0]["created_at"], "id": durable[0]["id"]}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"contract_version": "una-billing-logs.v1", "data": selected, "has_more": more, "next_cursor": next, "history_start": history})
	}))
	defer server.Close()
	env := "ER4_FAKE=" + server.URL
	child(t, os.Getenv("ER4_S1_BINARY"), name, "decode-old", env)
	child(t, current, name, "ingest-kill", env)
	if query(t, db, "SELECT COUNT(*) FROM request_logs") != "1" {
		t.Fatal("kill boundary did not persist exactly one row")
	}
	child(t, rollback, name, "ingest", env)
	child(t, rollback, name, "settle")
	// New producer now emits only the old shape; earlier durable new rows remain unchanged.
	rows = append(rows, map[string]any{"id": "006", "created_at": at + 6, "token_id": "1", "model_name": "fake-model", "channel_id": 1, "channel_name": "fake", "is_stream": false, "prompt_tokens": 100, "completion_tokens": 50, "status": "success"})
	b, e = json.Marshal(rows)
	must(t, e)
	must(t, os.WriteFile(path, b, 0600))
	child(t, rollback, name, "ingest", env)
	child(t, rollback, name, "settle")
	// Controlled cursor-only restore simulates rewind; financial facts are retained, never deleted.
	execute(t, db, "UPDATE billing_ingest_state SET watermark_created_at=FROM_UNIXTIME(?),watermark_id='001',last_sweep_at=NULL WHERE source='newapi'", at+1)
	child(t, rollback, name, "ingest", env)
	child(t, rollback, name, "settle")
	child(t, current, name, "ingest", env)
	child(t, current, name, "settle")
	if query(t, db, "SELECT COUNT(*) FROM request_logs") != "6" || query(t, db, "SELECT COUNT(*) FROM transactions WHERE transaction_no LIKE 'bill:%'") != "6" || query(t, db, "SELECT balance FROM wallets WHERE user_id=?", user) != "0.9988" {
		t.Fatal("durable backlog/replay duplicated or lost settlement")
	}
	if query(t, db, "SELECT COUNT(*) FROM outbox_events e JOIN transactions tr ON JSON_UNQUOTE(JSON_EXTRACT(e.payload,'$.transaction_id'))=tr.id WHERE tr.transaction_no LIKE 'bill:%'") != "6" {
		t.Fatal("settlement outbox mismatch")
	}
	t.Log("PASS: mixed durable log pages, mid-ingest SIGKILL, E-R2 rollback, producer old-output switch, cursor rewind and duplicate settlement; source log ID remains identity. Window: retained logs within 24 hours only.")
}

func TestER4Payment(t *testing.T) {
	guard(t)
	name, db := fresh(t, "payment")
	current := os.Args[0]
	rollback := os.Getenv("ER4_ROLLBACK_BINARY")
	file := filepath.Join(t.TempDir(), "order")
	child(t, current, name, "create", "ER4_ORDER_FILE="+file)
	raw, e := os.ReadFile(file)
	must(t, e)
	order := string(raw)
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	var once sync.Once
	var failNext atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var raw map[string]any
		decoder := json.NewDecoder(r.Body)
		decoder.UseNumber()
		if decoder.Decode(&raw) != nil {
			w.WriteHeader(400)
			return
		}
		body := map[string]string{}
		for k, v := range raw {
			body[k] = fmt.Sprint(v)
		}
		if youqian.VerifyMD5(body, "synthetic-md5-key") != nil {
			w.WriteHeader(403)
			return
		}
		if failNext.Swap(false) {
			w.WriteHeader(504)
			return
		}
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		data := paidData(body["mchOrderNo"])
		sign, e := youqian.SignMD5(data, "synthetic-md5-key")
		if e != nil {
			t.Error(e)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data, "sign": sign})
	}))
	defer func() { once.Do(func() { close(release) }); server.Close() }()
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	cashier := filepath.Join(dir, "cashier")
	must(t, os.WriteFile(key, []byte("synthetic-md5-key"), 0600))
	must(t, os.WriteFile(cashier, []byte("https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=synthetic"), 0600))
	var running *exec.Cmd
	stop := func() {
		if running != nil {
			must(t, running.Process.Kill())
			e := running.Wait()
			var x *exec.ExitError
			if !errors.As(e, &x) || x.ProcessState.String() != "signal: killed" {
				t.Fatalf("worker not killed: %v", e)
			}
			running = nil
		}
	}
	defer stop()
	start := func() {
		if running != nil {
			t.Fatal("second scheduler forbidden")
		}
		running = exec.Command(os.Getenv("ER4_PAYMENT_BINARY"), "-test.run=^TestER4PaymentRun$")
		running.Env = append(os.Environ(), "ER4_PAYMENT_RUN=1", "MYSQL_DSN=root@tcp(127.0.0.1:33414)/"+name+"?parseTime=true&loc=UTC", "YOUQIAN_CASHIER_URL_FILE="+cashier, "YOUQIAN_MD5_KEY_FILE="+key, "YOUQIAN_AGENT_NO=fake-agent", "YOUQIAN_MCH_NO=fake-merchant", "D_R1_FAKE_QUERY="+server.URL)
		running.Stdout = os.Stdout
		running.Stderr = os.Stderr
		must(t, running.Start())
	}
	start()
	select {
	case <-entered:
	case <-time.After(15 * time.Second):
		t.Fatal("historical worker did not read candidate-created order")
	}
	stop()
	start()
	select {
	case <-entered:
	case <-time.After(15 * time.Second):
		t.Fatal("query did not resume after SIGKILL")
	}
	// Callback commits while the historical query is in flight; its repeated response must be harmless.
	child(t, current, name, "callback", "ER4_ORDER="+order)
	child(t, rollback, name, "callback", "ER4_ORDER="+order)
	once.Do(func() { close(release) })
	time.Sleep(time.Second)
	stop()
	// A new pending order survives stopping candidate Business and a query-process SIGKILL.
	child(t, current, name, "create", "ER4_ORDER_FILE="+file)
	raw, e = os.ReadFile(file)
	must(t, e)
	second := string(raw)
	failNext.Store(true)
	start()
	deadline := time.Now().Add(80 * time.Second)
	for query(t, db, "SELECT status FROM payment_orders WHERE order_no=?", second) != "credited" {
		if time.Now().After(deadline) {
			t.Fatal("historical worker failed second order automatic retry")
		}
		time.Sleep(100 * time.Millisecond)
	}
	stop()
	child(t, rollback, name, "callback", "ER4_ORDER="+second)
	if query(t, db, "SELECT COUNT(*) FROM transactions WHERE type='recharge'") != "2" || query(t, db, "SELECT balance FROM wallets WHERE user_id=?", user) != "2.0000" {
		t.Fatal("duplicate/missing payment credit")
	}
	if query(t, db, "SELECT COUNT(*) FROM payment_order_funds f JOIN transactions tr ON tr.related_order_id=f.order_id WHERE f.credited_amount=tr.amount AND tr.amount=1") != "2" || query(t, db, "SELECT COUNT(*) FROM outbox_events e JOIN transactions tr ON JSON_UNQUOTE(JSON_EXTRACT(e.payload,'$.transaction_id'))=tr.id WHERE tr.type='recharge'") != "2" {
		t.Fatal("Ledger/funds/outbox mismatch")
	}
	// Full post-candidate data snapshot, restored into a different isolated schema.
	dump := exec.Command("docker", "exec", os.Getenv("ER4_MYSQL_CONTAINER"), "mysqldump", "-uroot", "--single-transaction", "--set-gtid-purged=OFF", name)
	snapshot, e := dump.Output()
	must(t, e)
	t.Logf("synthetic post-write snapshot bytes=%d sha256=%x", len(snapshot), sha256.Sum256(snapshot))
	restored := name + "_restored"
	admin, e := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/?multiStatements=true")
	must(t, e)
	defer admin.Close()
	execute(t, admin, "CREATE DATABASE "+restored)
	copy := open(t, restored)
	execute(t, copy, string(snapshot))
	child(t, rollback, restored, "callback", "ER4_ORDER="+order)
	child(t, rollback, restored, "callback", "ER4_ORDER="+second)
	if query(t, copy, "SELECT COUNT(*) FROM transactions") != query(t, db, "SELECT COUNT(*) FROM transactions") || query(t, copy, "SELECT balance FROM wallets WHERE user_id=?", user) != "2.0000" {
		t.Fatal("snapshot rollback changed funds")
	}
	t.Log("PASS: historical scheduler + candidate Business + E-R2 rollback callbacks on same MySQL; two one-credit orders and restored post-write snapshot. Historical source is NOT an attestation of production image.")
}

func TestER4Outbox(t *testing.T) {
	guard(t)
	name, db := fresh(t, "outbox")
	s1 := os.Getenv("ER4_S1_BINARY")
	rollback := os.Getenv("ER4_ROLLBACK_BINARY")
	child(t, os.Args[0], name, "credit", "ER4_TX=before-rollback")
	time.Sleep(2200 * time.Millisecond) // MySQL TIMESTAMP has second precision.
	child(t, s1, name, "dispatch-kill")
	if query(t, db, "SELECT COUNT(*) FROM outbox_events WHERE status='processing'") != "1" {
		t.Fatal("no sent/uncommitted event")
	}
	time.Sleep(2200 * time.Millisecond)
	child(t, s1, name, "dispatch")
	child(t, rollback, name, "credit", "ER4_TX=after-rollback")
	time.Sleep(2200 * time.Millisecond)
	child(t, s1, name, "dispatch")
	if query(t, db, "SELECT COUNT(*) FROM outbox_events WHERE status='completed'") != "2" || query(t, db, "SELECT COUNT(*) FROM transactions") != "2" {
		t.Fatal("rollback event or repeated side effect")
	}
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
	defer client.Close()
	store := cacheredis.New(client, "er4:"+name+":", 2*time.Second)
	snapshots, e := cachemysql.New(db).ListWalletSnapshots(ctx, "", 10)
	must(t, e)
	if len(snapshots) != 1 {
		t.Fatal("snapshot count")
	}
	latest := snapshots[0]
	stale := latest
	stale.Version--
	stale.Balance = "1.0000"
	outcome, e := store.Apply(ctx, stale, "delayed")
	must(t, e)
	if outcome != walletcache.OutcomeStale {
		t.Fatal("stale overwrote live cache")
	}
	// Actual expiry, no FLUSHDB/DEL/cursor reset. Rebuild is the S1 startup prerequisite.
	deadline := time.Now().Add(5 * time.Second)
	for client.Exists(ctx, store.Key(user)).Val() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("TTL did not expire")
		}
		time.Sleep(100 * time.Millisecond)
	}
	child(t, s1, name, "dispatch")
	v, e := client.HGet(ctx, store.Key(user), "version").Result()
	must(t, e)
	if v != fmt.Sprint(latest.Version) {
		t.Fatal("startup rebuild version regressed")
	}
	// Invalid future payload must retry then dead-letter, never disappear or mutate money.
	execute(t, db, "INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,available_at,created_at) VALUES(?,'wallet',?,'wallet.balance.changed','{}','pending',NOW(),NOW())", strings.Repeat("7", 32), user)
	child(t, s1, name, "dispatch-invalid")
	if query(t, db, "SELECT status FROM outbox_events WHERE id=?", strings.Repeat("7", 32)) != "retry" {
		t.Fatal("invalid payload not retry")
	}
	time.Sleep(2200 * time.Millisecond)
	child(t, s1, name, "dispatch-invalid")
	if query(t, db, "SELECT status FROM outbox_events WHERE id=?", strings.Repeat("7", 32)) != "dead_letter" {
		t.Fatal("invalid payload not retained dead-letter")
	}
	if query(t, db, "SELECT COUNT(*) FROM transactions") != "2" {
		t.Fatal("Outbox retry changed ledger")
	}
	t.Log("PASS: wallet.balance.changed candidate/rollback payload, S1 dispatcher SIGKILL after Redis send before completion, lock reclaim, TTL expiry with startup rebuild, retry/dead-letter preservation. Other five event types remain UNVERIFIED for cross-version sent/uncommitted replay.")
}

func TestER4ExpiryGap(t *testing.T) {
	guard(t)
	_, db := fresh(t, "expiry")
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
	defer client.Close()
	prefix := "er4:expiry:" + fmt.Sprint(time.Now().UnixNano()) + ":"
	store := cacheredis.New(client, prefix, time.Second)
	w, e := wallet.NewService(walletmysql.New(db))
	must(t, e)
	for _, tx := range []string{"expiry-first", "expiry-newest"} {
		_, e = w.CreditIneligible(ctx, wallet.WriteCommand{UserID: user, TransactionNo: tx, Amount: 10000, FundingSource: wallet.FundingSourceOther})
		must(t, e)
	}
	snapshots, e := cachemysql.New(db).ListWalletSnapshots(ctx, "", 10)
	must(t, e)
	latest := snapshots[0]
	old := latest
	old.Version--
	old.Balance = "1.0000"
	_, e = store.Apply(ctx, latest, "newest")
	must(t, e)
	deadline := time.Now().Add(4 * time.Second)
	for client.Exists(ctx, store.Key(user)).Val() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("expiry required")
		}
		time.Sleep(100 * time.Millisecond)
	}
	payload, e := json.Marshal(old)
	must(t, e)
	must(t, (walletcache.Consumer{Store: store}).Handle(ctx, outbox.Event{ID: "delayed-after-expiry", EventType: walletcache.EventTypeBalanceChanged, Payload: payload}))
	version, e := client.HGet(ctx, store.Key(user), "version").Result()
	must(t, e)
	if version != fmt.Sprint(old.Version) {
		t.Fatal("blocker expectation changed; reassess expiry contract")
	}
	t.Logf("BLOCKED: expired Redis key accepted delayed snapshot version %d while authoritative MySQL is %d; S1 startup rebuild covers restart only, not arbitrary expiry-before-reconcile delivery. No data was deleted or cache flushed.", old.Version, latest.Version)
}
