package isolation

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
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
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/imageapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	"github.com/redis/go-redis/v9"
)

// Runs only inside the task-owned network-none MySQL/Fork/Redis/OpenResty namespace.
func TestIMG74GatewayReservationE2E(t *testing.T) {
	runIMG74GatewayReservationE2E(t, false, false)
}

func TestIMG74GatewayChatImageE2E(t *testing.T) {
	if os.Getenv("UNA_IMG74_CHAT_ISOLATED") != "1" {
		t.Skip("requires task-owned IMG-002 Chat runtime and test-only receipt")
	}
	runIMG74GatewayReservationE2E(t, true, false)
}

// Run a separate, opt-in large-payload case without changing the old small-image case.
func TestIMG002FinalChatLargeImageE2E(t *testing.T) {
	if os.Getenv("UNA_IMG74_CHAT_ISOLATED") != "1" || os.Getenv("UNA_IMG002_FINAL_LARGE") != "1" {
		t.Skip("requires task-owned FINAL Chat runtime and test-only receipt")
	}
	runIMG74GatewayReservationE2E(t, true, true)
}

func runIMG74GatewayReservationE2E(t *testing.T, chat, large bool) {
	t.Helper()
	if os.Getenv("UNA_AB_ISOLATED") != "1" {
		t.Skip("requires isolated IMG-002 runtime")
	}
	const machine = "una-ab-isolated-internal-token-20261021"
	forkURL := "http://127.0.0.1:3008"
	imageAddr := "127.0.0.1:3009"
	commercial := chat || os.Getenv("IMG77_COMMERCIAL_E2E") == "1"
	publicModel := "sensenova-u1.5-lite"
	providerAddr, providerBase := "127.0.0.1:80", "http://127.0.0.1"
	if commercial {
		publicModel = "img-b2-relay-a"
		forkURL, imageAddr = "http://127.0.0.1:3000", ":8081"
	}
	if chat {
		publicModel, imageAddr = "synthetic-chat-image-public", "127.0.0.1:8081"
		providerAddr, providerBase = "127.0.0.1:443", "https://127.0.0.1/v1"
	}
	const gatewayURL = "http://127.0.0.1:8080/v1/images/generations"
	const secret = "0123456789abcdef0123456789abcdef"
	const currentSecret = "abcdef0123456789abcdef0123456789"
	var calls atomic.Int32
	var pngBytes bytes.Buffer
	if large {
		pngBytes.Write(img002FinalLargePNG(t))
		t.Logf("large synthetic PNG bytes=%d sha256=%x", pngBytes.Len(), sha256.Sum256(pngBytes.Bytes()))
	} else {
		must(t, png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	}
	listener, err := net.Listen("tcp", providerAddr)
	must(t, err)
	provider := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if chat {
			var fields map[string]json.RawMessage
			var messages []map[string]string
			if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer isolated-p22-key" ||
				r.Header.Get("X-Una-Image-Profile") != "" || r.Header.Get("X-Una-Image-Binding") != "" || json.NewDecoder(r.Body).Decode(&fields) != nil ||
				len(fields) != 3 || string(fields["model"]) != `"synthetic-chat-image-upstream"` || string(fields["stream"]) != "false" ||
				json.Unmarshal(fields["messages"], &messages) != nil || len(messages) != 1 || len(messages[0]) != 2 || messages[0]["role"] != "user" {
				t.Error("unexpected synthetic Chat route, auth or body")
				http.Error(w, "synthetic Chat request invalid", http.StatusBadRequest)
				return
			}
			calls.Add(1)
			content := "![generated](data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes.Bytes()) + ")"
			if messages[0]["content"] == "fixture-hold" {
				content = "data:image/png;base64,%%%%"
			} else if messages[0]["content"] != "synthetic" {
				t.Error("unexpected synthetic Chat prompt")
			}
			_, _ = fmt.Fprintf(w, `{"created":1,"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":40,"completion_tokens":30}}`, content)
			return
		}
		if r.URL.Path == "/v1/models" {
			fmt.Fprintf(w, `{"data":[{"id":%q}]}`, publicModel)
			return
		}
		if r.URL.Path != "/v1/images/generations" || r.Header.Get("Authorization") != "Bearer isolated-p22-key" {
			t.Error("unexpected synthetic supplier route or credential")
			http.Error(w, "synthetic route", 400)
			return
		}
		var body struct {
			Model  string `json:"model"`
			N      int    `json:"n"`
			Prompt string `json:"prompt"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != publicModel || body.N != 1 {
			t.Error("supplier received unsupported model/count")
			http.Error(w, "synthetic body", 400)
			return
		}
		calls.Add(1)
		time.Sleep(150 * time.Millisecond)
		if body.Prompt == "fixture-hold" {
			http.Error(w, "fixture outcome unknown", 500)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"created": 1, "data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(pngBytes.Bytes())}}})
	}))
	provider.Listener = listener
	if chat {
		provider.StartTLS()
		const caFile = "/tmp/una-img74-chat-mock-ca.pem"
		must(t, os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: provider.Certificate().Raw}), 0600))
		t.Cleanup(func() { _ = os.Remove(caFile) })
	} else {
		provider.Start()
	}
	t.Cleanup(provider.Close)
	profile := ""
	if chat {
		profile = "openai_chat_images"
	}
	f := newP22FixtureWithProfile(t, "0.500000", nil, providerBase, profile, publicModel)
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	must(t, err)
	adapter, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: forkURL, MachineCredential: machine})
	must(t, err)
	handler := channelmirror.Handler{Repository: f.repo, Adapter: adapter, Keyring: ring}
	syncMapping := func() {
		mappings, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
		must(t, err)
		payload, err := json.Marshal(channelmirror.Requested{MappingID: mappings[0].ID, DesiredVersion: mappings[0].DesiredVersion})
		must(t, err)
		must(t, handler.Handle(f.ctx, outbox.Event{AggregateType: "channel_mapping", AggregateID: mappings[0].ID, EventType: channelmirror.EventTypeRequested, Payload: payload}))
	}
	if chat {
		if _, err := f.prices.SetServing(f.ctx, f.actor, f.input.Model, f.published.Revision, true, "isolated serving before mirror", "img002-chat-pre-serving"); err == nil {
			t.Fatal("Chat Serving enabled before mirror acknowledgement")
		}
		if current, err := f.prices.Get(f.ctx, f.input.Model); err != nil || current.Serving {
			t.Fatalf("Chat Serving became visible before mirror acknowledgement: %+v err=%v", current, err)
		}
		syncMapping()
	}
	_, err = f.prices.SetServing(f.ctx, f.actor, f.input.Model, f.published.Revision, true, "isolated IMG-002 serving", "img002-serving-0001")
	var convergence *billing.ServingConvergenceError
	if err != nil && !errors.As(err, &convergence) {
		t.Fatal(err)
	}
	syncMapping()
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
		keySecret, keyVersion := secret, "v1"
		if commercial && !chat && i == 1 {
			keySecret, keyVersion = currentSecret, "v2"
		}
		mac := hmac.New(sha256.New, []byte(keySecret))
		_, err = mac.Write([]byte(token.RawKey))
		must(t, err)
		digest := hex.EncodeToString(mac.Sum(nil))
		_, err = f.db.ExecContext(f.ctx, "INSERT INTO api_keys(id,user_id,name,provision_operation_id,key_hash_secure,key_hash_lookup,hmac_version,newapi_token_id,status) VALUES(?,?,'synthetic',?,?,?,?,?,'active')", key, user, key, "synthetic", digest, keyVersion, token.ExternalID)
		must(t, err)
		_, err = f.db.ExecContext(f.ctx, "INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES(?,?,0,0,1)", user, user)
		must(t, err)
		_, err = wallets.CreditIneligible(f.ctx, wallet.WriteCommand{UserID: user, TransactionNo: "img002-seed-" + user, Amount: 5000, FundingSource: wallet.FundingSourceOther})
		must(t, err)
		lookup, err := json.Marshal(map[string]string{"api_key_id": key, "user_id": user, "status": "active"})
		must(t, err)
		must(t, red.Set(f.ctx, "una:{apikey}:lookup:"+keyVersion+":"+digest, lookup, 0).Err())
		must(t, red.HSet(f.ctx, "una:user_status:"+user, "user_id", user, "status", "active", "provisioning_status", "ready", "version", "1").Err())
		must(t, red.HSet(f.ctx, "una:wallet_balance:"+user, "user_id", user, "wallet_id", user, "balance", "10.0000", "freeze_balance", "0.0000", "version", "1").Err())
		if i == 1 {
			_, err = f.db.ExecContext(f.ctx, "UPDATE wallets SET balance=0.4900 WHERE user_id=?", user)
			must(t, err)
		}
		accounts[i] = account{user: user, key: key, token: token.ExternalID, raw: token.RawKey}
	}
	var h imageapi.Handler
	if chat {
		h, err = imageapi.NewCommercialHandler(f.db, secret, "v1", "", "")
	} else if commercial {
		h, err = imageapi.NewCommercialHandler(f.db, currentSecret, "v2", secret, "v1")
	} else {
		h, err = imageapi.NewIsolatedHandler(f.db, forkURL, secret, "v1")
	}
	must(t, err)
	imageListener, err := net.Listen("tcp", imageAddr)
	must(t, err)
	imageServer := httptest.NewUnstartedServer(h)
	imageServer.Listener = imageListener
	imageServer.Start()
	t.Cleanup(imageServer.Close)
	client := &http.Client{Timeout: 20 * time.Second}
	responseLimit := int64(65536)
	if large {
		client.Timeout = 60 * time.Second
		responseLimit = 16 << 20
		var maxPacket int64
		must(t, f.db.QueryRowContext(f.ctx, "SELECT @@session.max_allowed_packet").Scan(&maxPacket))
		payloadBytes := int64(base64.StdEncoding.EncodedLen(pngBytes.Len()))
		t.Logf("MySQL session max_allowed_packet=%d expected Base64 bytes=%d", maxPacket, payloadBytes)
		if maxPacket < payloadBytes+4096 {
			t.Fatal("MySQL packet limit cannot accommodate the large image result")
		}
	}
	body := fmt.Sprintf(`{"model":%q,"prompt":"synthetic","n":1,"response_format":"b64_json","watermark":false}`, publicModel)
	if chat {
		body = fmt.Sprintf(`{"model":%q,"prompt":"synthetic","n":1}`, publicModel)
	}
	request := func(a account, id string) (int, []byte) {
		t.Helper()
		req, e := http.NewRequestWithContext(f.ctx, "POST", gatewayURL, strings.NewReader(body))
		must(t, e)
		req.Header.Set("Authorization", "Bearer "+a.raw)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", id)
		req.Header.Set("X-Una-User-ID", accounts[1].user)
		resp, e := client.Do(req)
		must(t, e)
		defer resp.Body.Close()
		raw, e := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
		must(t, e)
		if int64(len(raw)) > responseLimit {
			t.Fatalf("gateway response exceeds test read limit: bytes=%d", len(raw))
		}
		return resp.StatusCode, raw
	}
	if status, _ := request(accounts[1], strings.Repeat("1", 32)); status != 402 || calls.Load() != 0 {
		t.Fatalf(".49 status=%d supplier=%d", status, calls.Load())
	}
	invalid := accounts[0]
	invalid.raw = "sk-una-invalid-synthetic-key"
	if status, _ := request(invalid, strings.Repeat("2", 32)); status != 401 || calls.Load() != 0 {
		t.Fatal("invalid key forwarded")
	}
	ids := []string{strings.Repeat("3", 32), strings.Repeat("4", 32)}
	statuses := make([]int, 2)
	responses := make([][]byte, 2)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) { defer wg.Done(); statuses[i], responses[i] = request(accounts[0], ids[i]) }(i)
	}
	wg.Wait()
	winner := ""
	for i, status := range statuses {
		if status == 200 {
			winner = ids[i]
			if large {
				assertIMG002FinalImage(t, responses[i], pngBytes.Bytes())
			}
		} else if status != 402 {
			t.Fatalf("unexpected status=%d", status)
		}
	}
	if winner == "" || calls.Load() != 1 {
		t.Fatalf("concurrent statuses=%v calls=%d", statuses, calls.Load())
	}
	r, err := imageapi.New(f.db).Get(f.ctx, winner)
	must(t, err)
	if r.Model != publicModel || r.State != "hold" || r.ForkRequestID == "" || r.TokenID != accounts[0].token || r.FrozenPricing == nil || r.FrozenPricing.Revision == 0 {
		t.Fatalf("missing frozen identity state=%s fork_bound=%t token_matches=%t price_present=%t", r.State, r.ForkRequestID != "", r.TokenID == accounts[0].token, r.FrozenPricing != nil)
	}
	if large {
		assertIMG002FinalImage(t, r.Result, pngBytes.Bytes())
	}
	// Output is recoverable while the asynchronous log remains pending.
	if commercial {
		must(t, red.HSet(f.ctx, "una:wallet_balance:"+accounts[0].user, "balance", "0.0000", "freeze_balance", "0.5000").Err())
		if status, _ := request(accounts[0], strings.Repeat("9", 32)); status != 402 || calls.Load() != 1 {
			t.Fatalf("zero-balance old Key admitted a new image: %d", status)
		}
	}
	_, err = f.db.ExecContext(f.ctx, "UPDATE model_pricing SET status='deprecated' WHERE model=?", f.input.Model)
	must(t, err)
	status, raw := request(accounts[0], winner)
	if status != 200 || !bytes.Contains(raw, []byte("b64_json")) || calls.Load() != 1 {
		t.Fatalf("retry status=%d supplier=%d", status, calls.Load())
	}
	if chat {
		var result struct{ Data []map[string]string }
		must(t, json.Unmarshal(raw, &result))
		if len(result.Data) != 1 || result.Data[0]["b64_json"] != base64.StdEncoding.EncodeToString(pngBytes.Bytes()) {
			t.Fatal("Chat image bytes did not survive response normalization")
		}
	}
	_, err = f.db.ExecContext(f.ctx, "UPDATE model_pricing SET status='active' WHERE model=?", f.input.Model)
	must(t, err)
	source, err := newapi.NewLogHTTPAdapter(newapi.LogHTTPAdapterConfig{BaseURL: forkURL, MachineCredential: machine})
	must(t, err)
	worker, err := ingest.NewService(source, ingestmysql.New(f.db), ingest.Config{Overlap: 5 * time.Minute, PageSize: 100, HoldMaxRetry: 1, Now: func() time.Time { return time.Now().Add(2 * time.Second) }})
	must(t, err)
	var report ingest.RunReport
	deadline := time.Now().Add(10 * time.Second)
	for {
		report, err = worker.RunOnce(f.ctx)
		must(t, err)
		if report.Inserted == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ingest=%+v", report)
		}
		time.Sleep(100 * time.Millisecond)
	}
	settleErrors := make(chan error, 2)
	settleResults := make(chan billing.SettleResult, 2)
	var originalLogID string
	must(t, f.db.QueryRowContext(f.ctx, "SELECT newapi_log_id FROM request_logs WHERE user_id=?", accounts[0].user).Scan(&originalLogID))
	unbilledLog, err := f.repo.GetAdminRequest(f.ctx, originalLogID)
	must(t, err)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			settler, e := billing.NewSettlement(f.repo, wallets)
			var result billing.SettleResult
			if e == nil {
				result, e = settler.Settle(f.ctx, unbilledLog)
			}
			settleResults <- result
			settleErrors <- e
		}()
	}
	wg.Wait()
	close(settleErrors)
	close(settleResults)
	for e := range settleErrors {
		must(t, e)
	}
	firstResolutions := 0
	resolvedTransactionID := ""
	for result := range settleResults {
		transaction := result.Transaction
		if result.Charged != 5000 || transaction.ID == "" || transaction.TransactionNo != "image-resolve:"+winner || transaction.Amount != -5000 || transaction.RelatedLogID == nil || *transaction.RelatedLogID != unbilledLog.ID || transaction.Sources.Total() != 5000 || result.RebateBasisDelta != transaction.RebateBasisDelta {
			t.Fatal("settlement result lost original wallet facts")
		}
		if resolvedTransactionID != "" && resolvedTransactionID != transaction.ID {
			t.Fatal("replay returned a different transaction")
		}
		resolvedTransactionID = transaction.ID
		if !result.WalletIdempotent {
			firstResolutions++
		}
	}
	if firstResolutions != 1 {
		t.Fatalf("first wallet resolutions=%d", firstResolutions)
	}
	r, err = imageapi.New(f.db).Get(f.ctx, winner)
	must(t, err)
	if r.State != "charged" {
		t.Fatalf("reservation state=%s", r.State)
	}
	if large {
		assertIMG002FinalImage(t, r.Result, pngBytes.Bytes())
	}
	var debits, legacy, snapshots int
	var balance, frozen string
	must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM transactions WHERE user_id=? AND type='consume'", accounts[0].user).Scan(&debits))
	must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM transactions WHERE transaction_no LIKE 'bill:%'").Scan(&legacy))
	must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM request_logs WHERE user_id=? AND is_billed=1 AND cost=0.500000 AND upstream_cost=0.100000 AND gross_margin=0.400000 AND request_price_snapshot IS NOT NULL AND image_billing_snapshot IS NOT NULL", accounts[0].user).Scan(&snapshots))
	must(t, f.db.QueryRowContext(f.ctx, "SELECT CAST(balance AS CHAR),CAST(freeze_balance AS CHAR) FROM wallets WHERE user_id=?", accounts[0].user).Scan(&balance, &frozen))
	if debits != 1 || legacy != 0 || snapshots != 1 || balance != "0.0000" || frozen != "0.0000" {
		t.Fatalf("debits=%d legacy=%d snapshots=%d wallet=%s/%s", debits, legacy, snapshots, balance, frozen)
	}
	usage, err := f.repo.ListSelfUsage(f.ctx, accounts[0].user, 10, nil)
	must(t, err)
	if len(usage) != 1 || !usage[0].IsBilled || usage[0].ChargedAmount == nil || *usage[0].ChargedAmount != "0.5000" {
		t.Fatalf("self usage=%+v", usage)
	}
	otherUsage, err := f.repo.ListSelfUsage(f.ctx, accounts[1].user, 10, nil)
	must(t, err)
	if len(otherUsage) != 0 {
		t.Fatal("cross-user billing disclosure")
	}
	findings, err := f.repo.LocalFindings(f.ctx, time.Now().Add(-time.Hour), 100)
	must(t, err)
	if len(findings) != 0 {
		t.Fatalf("reconciliation findings=%+v", findings)
	}
	report, err = worker.RunOnce(f.ctx)
	must(t, err)
	if report.Inserted != 0 || report.Duplicate != 1 {
		t.Fatalf("replay=%+v", report)
	}
	settler, err := billing.NewSettlement(f.repo, wallets)
	must(t, err)
	_, _, err = settler.SettleUnbilled(f.ctx, 100)
	must(t, err)
	if chat {
		if status, replay := request(accounts[0], winner); status != 200 || !bytes.Equal(replay, raw) || calls.Load() != 1 {
			t.Fatalf("charged Chat replay status=%d upstream calls=%d", status, calls.Load())
		}
		_, err = wallets.CreditIneligible(f.ctx, wallet.WriteCommand{UserID: accounts[1].user, TransactionNo: "img74-chat-hold-funds", Amount: 100, FundingSource: wallet.FundingSourceOther})
		must(t, err)
		body = fmt.Sprintf(`{"model":%q,"prompt":"fixture-hold","n":1}`, publicModel)
		holdID := strings.Repeat("5", 32)
		for range 2 {
			if status, invalid := request(accounts[1], holdID); status != 202 || bytes.Contains(invalid, []byte("b64_json")) || calls.Load() != 2 {
				t.Fatalf("malformed Chat response status=%d upstream calls=%d", status, calls.Load())
			}
		}
		held, err := imageapi.New(f.db).Get(f.ctx, holdID)
		must(t, err)
		if held.State != "hold" || held.ForkRequestID == "" || len(held.Result) != 0 {
			t.Fatal("invalid Chat result did not preserve a correlated HOLD")
		}
		_, err = worker.RunOnce(f.ctx)
		must(t, err)
		_, _, err = settler.SettleUnbilled(f.ctx, 100)
		must(t, err)
		must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM transactions WHERE type='consume'").Scan(&debits))
		must(t, f.db.QueryRowContext(f.ctx, "SELECT CAST(balance AS CHAR),CAST(freeze_balance AS CHAR) FROM wallets WHERE user_id=?", accounts[1].user).Scan(&balance, &frozen))
		if debits != 1 || balance != "0.0000" || frozen != "0.5000" {
			t.Fatalf("Chat settlement debits=%d malformed-response wallet=%s/%s", debits, balance, frozen)
		}
		if large {
			t.Logf("PASS FINAL large Chat PNG: bytes=%d sha256=%x; first response, stored HOLD, charged result and replay verified", pngBytes.Len(), sha256.Sum256(pngBytes.Bytes()))
		}
		t.Log("PASS Chat image: API Key 200 single PNG, 401/402, two upstream POSTs across success and malformed response, one wallet debit, HOLD and replay without a duplicate POST")
		return
	}
	if commercial {
		if status, raw := request(accounts[0], winner); status != 200 || !bytes.Contains(raw, []byte("b64_json")) || calls.Load() != 1 {
			t.Fatalf("zero-balance v1 replay after settlement: %d, calls=%d", status, calls.Load())
		}
		req, e := http.NewRequestWithContext(f.ctx, http.MethodPost, "http://127.0.0.1:8080/v1/chat/completions", strings.NewReader(`{"model":"img77-unconfigured-text","messages":[{"role":"user","content":"synthetic"}]}`))
		must(t, e)
		req.Header.Set("Authorization", "Bearer "+accounts[1].raw)
		req.Header.Set("Content-Type", "application/json")
		resp, e := client.Do(req)
		must(t, e)
		_ = resp.Body.Close()
		if resp.StatusCode < 400 || resp.Header.Get("X-Oneapi-Request-Id") == "" || calls.Load() != 1 {
			t.Fatalf("text request missed the Fork rejection path: status=%d", resp.StatusCode)
		}

		const publicB, upstreamB = "img-b2-relay-b", "upstream-image-b"
		const buyB, saleB = "0.100000", "0.700015"
		const testKeyB = "synthetic-image-channel-b"
		var callsB atomic.Int32
		serverB := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if req.URL.Path == "/v1/models" {
				fmt.Fprintf(w, `{"data":[{"id":%q}]}`, upstreamB)
				return
			}
			var wire struct {
				Model string `json:"model"`
				N     int    `json:"n"`
			}
			if req.URL.Path != "/v1/images/generations" || req.Header.Get("Authorization") != "Bearer "+testKeyB ||
				json.NewDecoder(req.Body).Decode(&wire) != nil || wire.Model != upstreamB || wire.N != 1 {
				t.Error("request escaped the approved channel/model binding")
				http.Error(w, "bad synthetic request", http.StatusBadRequest)
				return
			}
			callsB.Add(1)
			fmt.Fprint(w, `{"data":[{"url":"https://fixture.invalid/b.png"}]}`)
		}))
		serverB.Listener, err = net.Listen("tcp", "127.0.0.2:80")
		must(t, err)
		serverB.Start()
		t.Cleanup(serverB.Close)
		tester := p1DiscoveryTester(serverB.URL)
		tester.Policy.AllowedHosts = []string{"127.0.0.2"}
		channels, err := channeladmin.NewService(f.repo, ring, tester)
		must(t, err)
		channelB, err := channels.Create(f.ctx, channeladmin.Actor{UserID: f.actor.UserID, Role: "admin", Assurance: "step_up"},
			channeladmin.ChannelInput{Name: "img-b2-channel-b", Provider: "una", AdapterType: "openai-compatible", BaseURL: "http://127.0.0.2",
				DefaultPriority: 100, DefaultWeight: 1, Status: "active", Settings: json.RawMessage(`{"group":"default"}`)},
			testKeyB, "synthetic channel", "img-b2-channel-0002")
		must(t, err)
		contractB := r.Fixed.Contract
		contractB.ChannelID, contractB.BaseURL, contractB.CredentialFingerprint, contractB.UpstreamModel = channelB.ID, channelB.BaseURL, channelB.Credential.SecretFingerprint, upstreamB
		contractJSON, err := json.Marshal(map[string]any{"image_contract": contractB})
		must(t, err)
		priceB := f.input
		priceB.Model, priceB.UnitPrice, priceB.CostUnitPrice = publicB, new(string), new(string)
		*priceB.UnitPrice, *priceB.CostUnitPrice = saleB, buyB
		pricesB, err := billing.NewAdminPricingService(f.repo, channels)
		must(t, err)
		publishedB, err := pricesB.CreateAndEnable(f.ctx, f.actor, priceB, billing.ManualAdmissionInput{ChannelID: channelB.ID, UpstreamModel: upstreamB,
			CostRatio: "1.0000", Priority: 100, Weight: 1, MaxContext: 1, APIFormat: "openai", VerificationEvidence: contractJSON}, "synthetic image pricing", "img-b2-price-0002")
		must(t, err)
		_, err = pricesB.SetServing(f.ctx, f.actor, publicB, publishedB.Revision, true, "isolation", "img-b2-serving-0002")
		if err != nil && !errors.As(err, &convergence) {
			t.Fatal(err)
		}
		body = fmt.Sprintf(`{"model":%q,"prompt":"synthetic"}`, publicB)
		_, err = wallets.CreditIneligible(f.ctx, wallet.WriteCommand{UserID: accounts[0].user, TransactionNo: "img-b2-seed-b", Amount: 7000, FundingSource: wallet.FundingSourceOther})
		must(t, err)
		must(t, red.HSet(f.ctx, "una:wallet_balance:"+accounts[0].user, "balance", "0.7000", "freeze_balance", "0.0000").Err())
		secondID := strings.Repeat("7", 32)
		if status, _ := request(accounts[0], secondID); status < 400 || callsB.Load() != 0 {
			t.Fatal("unconfirmed mapping submitted")
		}
		mapsB, err := f.repo.ListMappingsByModel(f.ctx, publicB)
		must(t, err)
		payloadB, err := json.Marshal(channelmirror.Requested{MappingID: mapsB[0].ID, DesiredVersion: mapsB[0].DesiredVersion})
		must(t, err)
		must(t, handler.Handle(f.ctx, outbox.Event{AggregateType: "channel_mapping", AggregateID: mapsB[0].ID, EventType: channelmirror.EventTypeRequested, Payload: payloadB}))
		if status, raw := request(accounts[0], secondID); status != 200 || !bytes.Contains(raw, []byte("b.png")) || callsB.Load() != 1 || calls.Load() != 1 {
			t.Fatalf("alias route failed: status=%d channels=%d/%d", status, calls.Load(), callsB.Load())
		}
		second, err := h.Service.Get(f.ctx, secondID)
		must(t, err)
		if second.Model != publicB || second.Fixed == nil || second.Fixed.UpstreamModel != upstreamB || second.Fixed.ChannelID == r.Fixed.ChannelID ||
			second.FrozenPricing.UnitPrice == nil || *second.FrozenPricing.UnitPrice != saleB || second.SaleAmount != 7000 {
			t.Fatalf("wrong alias price or channel: %+v", second)
		}
		report, err = worker.RunOnce(f.ctx)
		must(t, err)
		if report.Inserted != 1 {
			t.Fatalf("alias ingest=%+v", report)
		}
		_, _, err = settler.SettleUnbilled(f.ctx, 100)
		must(t, err)
		second, err = h.Service.Get(f.ctx, secondID)
		must(t, err)
		usage, err = f.repo.ListSelfUsage(f.ctx, accounts[0].user, 10, nil)
		must(t, err)
		if second.State != "charged" || len(usage) != 2 || usage[0].Model != publicB || usage[0].Cost != saleB || usage[0].ChargedAmount == nil || *usage[0].ChargedAmount != "0.7000" {
			t.Fatalf("alias usage failed: state=%s usage=%+v", second.State, usage)
		}
		badPin, err := http.NewRequestWithContext(f.ctx, http.MethodPost, forkURL+"/v1/images/generations", strings.NewReader(body))
		must(t, err)
		badPin.Header.Set("Authorization", "Bearer "+accounts[0].raw)
		badPin.Header.Set("Content-Type", "application/json")
		fixedA := r.Fixed
		badPin.Header.Set("X-Una-Image-Binding", fmt.Sprintf("%s:%d:%s:%d:%d", fixedA.PricingID, fixedA.Revision, fixedA.MappingID, fixedA.MappingVersion, fixedA.ChannelID))
		rejected, err := client.Do(badPin)
		must(t, err)
		_ = rejected.Body.Close()
		if rejected.StatusCode < 400 || callsB.Load() != 1 || calls.Load() != 1 {
			t.Fatalf("wrong admission pin reached a supplier: status=%d", rejected.StatusCode)
		}
		body = strings.Replace(body, publicB, "img-b2-unknown", 1)
		if status, _ := request(accounts[0], strings.Repeat("6", 32)); status < 400 || callsB.Load() != 1 {
			t.Fatalf("unknown model accepted: %d", status)
		}
		t.Log("IMG-002 two independent channels, alias mapping, commercial price/Wallet bill, wrong pin rejection, and text route passed")
		return
	}
	// Unmatched image usage for an enrolled Key can never fall back to bill:.
	page, err := source.ListBillingLogs(f.ctx, ingest.PageRequest{Start: time.Now().Add(-time.Minute), End: time.Now().Add(2 * time.Second), Limit: 100})
	must(t, err)
	if len(page.Rows) != 1 {
		t.Fatalf("Fork rows=%d", len(page.Rows))
	}
	stored, err := f.repo.GetAdminRequest(f.ctx, page.Rows[0].ID)
	must(t, err)
	stored.IsBilled = false
	stored.ImageBillingSnapshot.RequestID = "missing-reservation"
	stored.RequestPriceSnapshot.Identity.RequestID = "missing-reservation"
	if _, e := settler.Settle(f.ctx, stored); !errors.Is(e, billing.ErrSettlementInvalidFact) {
		t.Fatalf("unmatched usage accepted %v", e)
	}
	must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM transactions WHERE user_id=? AND type='consume'", accounts[0].user).Scan(&debits))
	if debits != 1 {
		t.Fatal("unmatched replay added debit")
	}
	// A contradictory terminal fact is an identified review case for this user.
	_, err = f.db.ExecContext(f.ctx, "UPDATE image_api_reservations SET state='released' WHERE request_id=?", winner)
	must(t, err)
	if _, e := settler.Settle(f.ctx, unbilledLog); !errors.Is(e, billing.ErrSettlementInvalidFact) {
		t.Fatalf("terminal conflict misclassified %v", e)
	}
	_, err = f.db.ExecContext(f.ctx, "UPDATE image_api_reservations SET state='charged' WHERE request_id=?", winner)
	must(t, err)
	// An actual upstream failure stays frozen, never resubmits, and can only be
	// released by the trusted fixture's exact request fact after reconciliation.
	_, err = wallets.CreditIneligible(f.ctx, wallet.WriteCommand{UserID: accounts[1].user, TransactionNo: "img74-hold-funds", Amount: 100, FundingSource: wallet.FundingSourceOther})
	must(t, err)
	body = `{"model":"sensenova-u1.5-lite","prompt":"fixture-hold","n":1}`
	holdID := strings.Repeat("5", 32)
	if status, _ := request(accounts[1], holdID); status != 202 || calls.Load() != 2 {
		t.Fatalf("upstream failure status=%d calls=%d", status, calls.Load())
	}
	held, err := imageapi.New(f.db).Get(f.ctx, holdID)
	must(t, err)
	if held.State != "hold" || held.ForkRequestID == "" {
		t.Fatal("upstream failure lost frozen correlation")
	}
	if status, _ := request(accounts[1], holdID); status != 202 || calls.Load() != 2 {
		t.Fatal("held request was resubmitted")
	}
	_, err = imageapi.New(f.db).Resolve(f.ctx, holdID, holdID, false)
	must(t, err)
	_, err = imageapi.New(f.db).Resolve(f.ctx, holdID, holdID, false)
	must(t, err)
	must(t, f.db.QueryRowContext(f.ctx, "SELECT CAST(balance AS CHAR),CAST(freeze_balance AS CHAR) FROM wallets WHERE user_id=?", accounts[1].user).Scan(&balance, &frozen))
	if balance != "0.5000" || frozen != "0.0000" {
		t.Fatalf("recovered no-charge wallet=%s/%s", balance, frozen)
	}
	chargedFailureID := strings.Repeat("6", 32)
	if status, _ := request(accounts[1], chargedFailureID); status != 202 || calls.Load() != 3 {
		t.Fatalf("charged-failure submission status=%d calls=%d", status, calls.Load())
	}
	// This exact correlated charge fact comes from the trusted synthetic supplier
	// fixture. It is independent of delivery success and is never inferred by HTTP.
	for i := 0; i < 2; i++ {
		_, err = imageapi.New(f.db).Resolve(f.ctx, chargedFailureID, chargedFailureID, true)
		must(t, err)
	}
	failedRecord, err := imageapi.New(f.db).Get(f.ctx, chargedFailureID)
	must(t, err)
	if failedRecord.State != "charged" || len(failedRecord.Result) != 0 {
		t.Fatal("billed failure was disguised as an image success")
	}
	transactions, err := wallets.ListTransactions(f.ctx, accounts[1].user, "", 20)
	must(t, err)
	failedCharges := 0
	for _, transaction := range transactions.Transactions {
		if transaction.Type == wallet.TransactionConsume {
			failedCharges++
			if transaction.TransactionNo != "image-resolve:"+chargedFailureID || transaction.Amount != -5000 {
				t.Fatal("wrong charged-failure bill")
			}
		}
	}
	if failedCharges != 1 {
		t.Fatalf("failure bill count=%d", failedCharges)
	}
	t.Log("PASS real gateway/Redis/fixed Fork/fake supplier/MySQL: .49 no submit; .50 dual request one freeze and supplier call; unique frozen debit; old Billing zero debits; immutable snapshots; own bill query; replay and unmatched log fail closed")
}
