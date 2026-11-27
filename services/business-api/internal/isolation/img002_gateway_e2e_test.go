package isolation

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	"github.com/redis/go-redis/v9"
)

// Runs only inside the task-owned network-none MySQL/Fork/Redis/OpenResty namespace.
func TestIMG002GatewayImageBillingWalletE2E(t *testing.T) {
	if os.Getenv("UNA_AB_ISOLATED") != "1" {
		t.Skip("requires isolated IMG-002 runtime")
	}
	const machine = "una-ab-isolated-internal-token-20261021"
	const forkURL = "http://127.0.0.1:3008"
	const gatewayURL = "http://127.0.0.1:8080/v1/images/generations"
	const secret = "0123456789abcdef0123456789abcdef"
	var calls atomic.Int32
	var pngBytes bytes.Buffer
	must(t, png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	listener, err := net.Listen("tcp", "127.0.0.1:80")
	must(t, err)
	provider := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"sensenova-u1.5-lite"}]}`)
			return
		}
		if r.URL.Path != "/v1/images/generations" || r.Header.Get("Authorization") != "Bearer isolated-p22-key" {
			t.Error("unexpected synthetic supplier route or credential")
			http.Error(w, "synthetic route", 400)
			return
		}
		var body struct {
			Model string `json:"model"`
			N     int    `json:"n"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "sensenova-u1.5-lite" || body.N != 1 {
			t.Error("supplier received unsupported model/count")
			http.Error(w, "synthetic body", 400)
			return
		}
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"created": 1, "data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(pngBytes.Bytes())}}})
	}))
	provider.Listener = listener
	provider.Start()
	t.Cleanup(provider.Close)
	f := newP22FixtureTarget(t, "0.300000", nil, "http://127.0.0.1", "sensenova-u1.5-lite")
	_, err = f.prices.SetServing(f.ctx, f.actor, f.input.Model, f.published.Revision, true, "isolated IMG-002 serving", "img002-serving-0001")
	var convergence *billing.ServingConvergenceError
	if err != nil && !errors.As(err, &convergence) {
		t.Fatal(err)
	}
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	must(t, err)
	adapter, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: forkURL, MachineCredential: machine})
	must(t, err)
	mappings, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
	must(t, err)
	payload, err := json.Marshal(channelmirror.Requested{MappingID: mappings[0].ID, DesiredVersion: mappings[0].DesiredVersion})
	must(t, err)
	handler := channelmirror.Handler{Repository: f.repo, Adapter: adapter, Keyring: ring}
	must(t, handler.Handle(f.ctx, outbox.Event{AggregateType: "channel_mapping", AggregateID: mappings[0].ID, EventType: channelmirror.EventTypeRequested, Payload: payload}))
	forkDB, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/una_ab_fork?parseTime=true")
	must(t, err)
	t.Cleanup(func() { _ = forkDB.Close() })
	red := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379", DB: 1})
	t.Cleanup(func() { _ = red.Close() })
	must(t, red.Set(f.ctx, "una:gateway_cache:epoch", "1", 0).Err())
	must(t, red.Set(f.ctx, "una:gateway_cache:ready", "ready", 0).Err())
	wallets, err := wallet.NewService(walletmysql.New(f.db))
	must(t, err)
	type account struct{ user, key, token, raw, log string }
	accounts := make([]account, 2)
	for i := range accounts {
		user := f.actor.UserID
		if i > 0 {
			user, err = billing.NewID()
			must(t, err)
			_, err = f.db.ExecContext(f.ctx, "INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,'synthetic','admin','active','ready')", user, user+"@example.invalid")
			must(t, err)
		}
		result, err := forkDB.ExecContext(f.ctx, "INSERT INTO users(username,password,display_name,role,status,quota,`group`,aff_code,setting) VALUES(?,?,?,1,1,10000000,'default',?,'{}')", user[:16], "synthetic-password", user, user[:12])
		must(t, err)
		owner, err := result.LastInsertId()
		must(t, err)
		tokens, err := newapi.NewHTTPAdapter(newapi.HTTPAdapterConfig{BaseURL: forkURL, MachineCredential: machine, OwnerUserID: int(owner)})
		must(t, err)
		token, err := tokens.CreateToken(f.ctx, newapi.CreateTokenCommand{IdempotencyKey: "img002-token-" + user, UnaUserID: user, Name: "img002-synthetic", Quota: 1000000})
		must(t, err)
		key, err := billing.NewID()
		must(t, err)
		mac := hmac.New(sha256.New, []byte(secret))
		_, err = mac.Write([]byte(token.RawKey))
		must(t, err)
		digest := hex.EncodeToString(mac.Sum(nil))
		_, err = f.db.ExecContext(f.ctx, "INSERT INTO api_keys(id,user_id,name,provision_operation_id,key_hash_secure,key_hash_lookup,hmac_version,newapi_token_id) VALUES(?,?,'synthetic',?,?,?,'v1',?)", key, user, key, "synthetic", digest, token.ExternalID)
		must(t, err)
		_, err = f.db.ExecContext(f.ctx, "INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES(?,?,0,0,1)", user, user)
		must(t, err)
		_, err = wallets.CreditIneligible(f.ctx, wallet.WriteCommand{UserID: user, TransactionNo: "img002-seed-" + user, Amount: 100000, FundingSource: wallet.FundingSourceOther})
		must(t, err)
		lookup, err := json.Marshal(map[string]string{"api_key_id": key, "user_id": user, "status": "active"})
		must(t, err)
		must(t, red.Set(f.ctx, "una:{apikey}:lookup:v1:"+digest, lookup, 0).Err())
		must(t, red.HSet(f.ctx, "una:user_status:"+user, "user_id", user, "status", "active", "provisioning_status", "ready", "version", "1").Err())
		must(t, red.HSet(f.ctx, "una:wallet_balance:"+user, "user_id", user, "wallet_id", user, "balance", "10.0000", "freeze_balance", "0.0000", "version", "1").Err())
		accounts[i] = account{user: user, key: key, token: token.ExternalID, raw: token.RawKey}
	}
	client := &http.Client{Timeout: 20 * time.Second}
	request := func(raw, body string, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(f.ctx, http.MethodPost, gatewayURL, strings.NewReader(body))
		must(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+raw)
		req.Header.Set("X-Una-User-ID", accounts[1].user)
		resp, err := client.Do(req)
		must(t, err)
		data, err := io.ReadAll(io.LimitReader(resp.Body, 65536))
		resp.Body.Close()
		must(t, err)
		if resp.StatusCode != want {
			t.Fatalf("gateway status=%d want=%d body=%s", resp.StatusCode, want, data)
		}
		if want == 200 {
			var output struct {
				Data []map[string]string `json:"data"`
			}
			must(t, json.Unmarshal(data, &output))
			if len(output.Data) != 1 || output.Data[0]["b64_json"] == "" {
				t.Fatal("single image payload missing")
			}
		}
	}
	body := `{"model":"sensenova-u1.5-lite","prompt":"synthetic","n":1,"response_format":"b64_json","watermark":false}`
	request("sk-una-invalid-synthetic-key", body, 401)
	must(t, red.HSet(f.ctx, "una:wallet_balance:"+accounts[0].user, "balance", "0.0000").Err())
	request(accounts[0].raw, body, 402)
	must(t, red.HSet(f.ctx, "una:wallet_balance:"+accounts[0].user, "balance", "10.0000").Err())
	request(accounts[0].raw, `{"model":`, 400)
	if calls.Load() != 0 {
		t.Fatal("rejected key/balance/JSON request reached supplier")
	}
	for i := range accounts {
		request(accounts[i].raw, body, 200)
		deadline := time.Now().Add(10 * time.Second)
		for {
			err = forkDB.QueryRowContext(f.ctx, "SELECT LPAD(id,20,'0') FROM logs WHERE token_id=? AND type=2 ORDER BY id DESC LIMIT 1", accounts[i].token).Scan(&accounts[i].log)
			if err == nil {
				break
			}
			if !errors.Is(err, sql.ErrNoRows) || time.Now().After(deadline) {
				t.Fatalf("Fork terminal log: %v", err)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("supplier calls=%d", calls.Load())
	}
	source, err := newapi.NewLogHTTPAdapter(newapi.LogHTTPAdapterConfig{BaseURL: forkURL, MachineCredential: machine})
	must(t, err)
	worker, err := ingest.NewService(source, ingestmysql.New(f.db), ingest.Config{Overlap: 5 * time.Minute, PageSize: 100, HoldMaxRetry: 1, Now: func() time.Time { return time.Now().Add(2 * time.Second) }})
	must(t, err)
	report, err := worker.RunOnce(f.ctx)
	must(t, err)
	if report.Inserted != 2 || report.Held != 0 {
		t.Fatalf("ingest=%+v", report)
	}
	for _, a := range accounts {
		var user, key string
		var count int64
		var cost string
		must(t, f.db.QueryRowContext(f.ctx, "SELECT user_id,api_key_id,image_count,CAST(cost AS CHAR) FROM request_logs WHERE newapi_log_id=?", a.log).Scan(&user, &key, &count, &cost))
		if user != a.user || key != a.key || count != 1 || cost != "0.300000" {
			t.Fatalf("wrong user/key/quantity/price %s %s %d %s", user, key, count, cost)
		}
	}
	settler, err := billing.NewSettlement(f.repo, wallets)
	must(t, err)
	var wg sync.WaitGroup
	errorsOut := make(chan error, 2)
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		concurrent, err := billing.NewSettlement(f.repo, wallets)
		must(t, err)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, err := concurrent.SettleUnbilled(f.ctx, 100)
			errorsOut <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errorsOut)
	for e := range errorsOut {
		must(t, e)
	}
	report, err = worker.RunOnce(f.ctx)
	must(t, err)
	if report.Inserted != 0 || report.Duplicate != 2 || report.Held != 0 {
		t.Fatalf("replay=%+v", report)
	}
	_, _, err = settler.SettleUnbilled(f.ctx, 100)
	must(t, err)
	for _, a := range accounts {
		var count int
		var balance string
		must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM transactions WHERE transaction_no=? AND user_id=?", "bill:"+a.log, a.user).Scan(&count))
		must(t, f.db.QueryRowContext(f.ctx, "SELECT CAST(balance AS CHAR) FROM wallets WHERE user_id=?", a.user).Scan(&balance))
		if count != 1 || balance != "9.7000" {
			t.Fatalf("exactly once count=%d balance=%s", count, balance)
		}
	}
	page, err := source.ListBillingLogs(f.ctx, ingest.PageRequest{Start: time.Now().Add(-time.Minute), End: time.Now().Add(2 * time.Second), Limit: 100})
	must(t, err)
	if len(page.Rows) != 2 {
		t.Fatalf("terminal rows=%d", len(page.Rows))
	}
	missing := page.Rows[0]
	missing.ID = "img002-missing-identity"
	missing.RequestID = "img002-missing-identity"
	missing.IdentityRequired = true
	missing.RequestPriceIdentity = nil
	negative, err := ingest.NewService(p2ImageSource{[]ingest.RawRow{missing}}, ingestmysql.New(f.db), ingest.Config{Overlap: time.Second, PageSize: 100, HoldMaxRetry: 1, Now: func() time.Time { return time.Now().Add(2 * time.Second) }})
	must(t, err)
	report, err = negative.RunOnce(f.ctx)
	must(t, err)
	var held int
	must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM billing_ingest_hold WHERE newapi_log_id=? AND reason_code=? AND next_retry_at IS NULL AND resolved_at IS NULL", missing.ID, string(ingest.HoldImageContractPending)).Scan(&held))
	if report.Held != 1 || held != 1 {
		t.Fatalf("missing identity not held: %+v count=%d", report, held)
	}
	var logs, debits int
	must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM request_logs").Scan(&logs))
	must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM transactions WHERE transaction_no=?", "bill:"+missing.ID).Scan(&debits))
	if logs != 2 || debits != 0 {
		t.Fatalf("missing identity created billable state: logs=%d debits=%d", logs, debits)
	}
	for _, a := range accounts {
		var balance string
		must(t, f.db.QueryRowContext(f.ctx, "SELECT CAST(balance AS CHAR) FROM wallets WHERE user_id=?", a.user).Scan(&balance))
		if balance != "9.7000" {
			t.Fatalf("Hold changed wallet balance=%s", balance)
		}
	}
	t.Log("PASS OpenResty/cjson + real Redis/MySQL + pinned Fork synthetic supplier + Billing/Wallet: valid/invalid key, insufficient balance no-forward, one image, two users/keys, replay, concurrent one debit each, injected missing price identity Hold")
}
