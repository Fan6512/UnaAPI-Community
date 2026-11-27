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
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/imageapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	"github.com/redis/go-redis/v9"
)

// One attested fixed-image profile per run, selected by the task-owned runner.
// It exercises Admin confirmation -> Mirror ACK -> Serving -> Gateway ->
// Business reservation -> Fork -> synthetic HTTPS supplier -> Wallet.
func TestIMG002FinalProfileE2E(t *testing.T) {
	if os.Getenv("UNA_AB_ISOLATED") != "1" {
		t.Skip("requires isolated IMG-002 runtime")
	}
	profile := os.Getenv("UNA_IMG002_PROFILE")
	switch profile {
	case "openai_images", "ark_images", "siliconflow_images":
	default:
		t.Fatalf("unsupported UNA_IMG002_PROFILE=%q", profile)
	}
	const machine = "una-ab-isolated-internal-token-20261021"
	const forkURL = "http://127.0.0.1:3000"
	const gatewayURL = "http://127.0.0.1:8080/v1/images/generations"
	const secret = "0123456789abcdef0123456789abcdef"
	upstream := "synthetic-" + profile + "-upstream"
	publicModel := "synthetic-" + strings.ReplaceAll(profile, "_", "-") + "-public"
	var calls atomic.Int32
	var pngBytes bytes.Buffer
	must(t, png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	listener, err := net.Listen("tcp", "127.0.0.1:443")
	must(t, err)
	provider := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		wantPath := "/v1/images/generations"
		if profile == "ark_images" {
			wantPath = "/api/v3/images/generations"
		}
		if r.Method != http.MethodPost || r.URL.Path != wantPath || r.Header.Get("Authorization") != "Bearer isolated-p22-key" ||
			r.Header.Get("X-Una-Image-Profile") != "" || r.Header.Get("X-Una-Image-Binding") != "" {
			t.Error("unexpected synthetic supplier route, credential or leaked binding header")
			http.Error(w, "synthetic request invalid", http.StatusBadRequest)
			return
		}
		var body map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil || string(body["model"]) != fmt.Sprintf("%q", upstream) || body["prompt"] == nil {
			t.Error("supplier received unsupported model or body")
			http.Error(w, "synthetic body", http.StatusBadRequest)
			return
		}
		if profile == "openai_images" {
			if len(body) != 3 || string(body["n"]) != "1" {
				t.Error("openai_images must send exactly model/prompt/n=1")
				http.Error(w, "synthetic openai body", http.StatusBadRequest)
				return
			}
		} else {
			if len(body) != 2 || body["n"] != nil || body["image_size"] != nil || body["size"] != nil {
				t.Error("fixed profile body must not carry n or an unrequested size")
				http.Error(w, "synthetic fixed body", http.StatusBadRequest)
				return
			}
		}
		calls.Add(1)
		if string(body["prompt"]) == `"fixture-hold"` {
			if profile == "siliconflow_images" {
				fmt.Fprint(w, `{"images":[]}`)
			} else {
				fmt.Fprint(w, `{"data":[]}`)
			}
			return
		}
		if profile == "siliconflow_images" {
			fmt.Fprint(w, `{"images":[{"url":"https://images.invalid/fixture.png"}]}`)
			return
		}
		fmt.Fprintf(w, `{"created":1,"data":[{"b64_json":%q}],"usage":{"generated_images":1}}`, base64.StdEncoding.EncodeToString(pngBytes.Bytes()))
	}))
	provider.Listener = listener
	provider.StartTLS()
	const caFile = "/tmp/una-img002-profile-mock-ca.pem"
	must(t, os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: provider.Certificate().Raw}), 0600))
	t.Cleanup(func() { _ = os.Remove(caFile) })
	t.Cleanup(provider.Close)
	f := newP22FixtureWithProfile(t, "0.500000", nil, "https://127.0.0.1", profile, publicModel)
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	must(t, err)
	adapter, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: forkURL, MachineCredential: machine})
	must(t, err)
	handler := channelmirror.Handler{Repository: f.repo, Adapter: adapter, Keyring: ring}
	mappings, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
	must(t, err)
	if len(mappings) != 1 || mappings[0].ImageAdapterAttestation() == nil || !mappings[0].ImageProtocolRunnable() {
		t.Fatal("confirmed profile is not bound to its test-only adapter receipt")
	}
	syncMapping := func() {
		current, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
		must(t, err)
		payload, err := json.Marshal(channelmirror.Requested{MappingID: current[0].ID, DesiredVersion: current[0].DesiredVersion})
		must(t, err)
		must(t, handler.Handle(f.ctx, outbox.Event{AggregateType: "channel_mapping", AggregateID: current[0].ID, EventType: channelmirror.EventTypeRequested, Payload: payload}))
	}
	// Serving stays closed until the mirror acknowledges the confirmed mapping.
	if _, err := f.prices.SetServing(f.ctx, f.actor, f.input.Model, f.published.Revision, true, "isolated serving before mirror", "img002-profile-pre-"+profile); err == nil {
		t.Fatal("Serving enabled before mirror acknowledgement")
	}
	if current, err := f.prices.Get(f.ctx, f.input.Model); err != nil || current.Serving {
		t.Fatalf("Serving became visible before mirror ack: %+v err=%v", current, err)
	}
	syncMapping()
	current, err := f.prices.Get(f.ctx, f.input.Model)
	must(t, err)
	_, err = f.prices.SetServing(f.ctx, f.actor, f.input.Model, current.Revision, true, "isolated serving after mirror", "img002-profile-post-"+profile)
	var convergence *billing.ServingConvergenceError
	if err != nil && !errors.As(err, &convergence) {
		t.Fatal(err)
	}
	// The serving fanout bumps the mapping version; acknowledge it before traffic.
	syncMapping()
	if latest, err := f.prices.Get(f.ctx, f.input.Model); err != nil || !latest.Serving {
		t.Fatalf("Serving not enabled after mirror acknowledgement: %+v err=%v", latest, err)
	}
	forkDB, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/una_ab_fork?parseTime=true")
	must(t, err)
	t.Cleanup(func() { _ = forkDB.Close() })
	red := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379", DB: 1})
	t.Cleanup(func() { _ = red.Close() })
	must(t, red.Set(f.ctx, "una:gateway_cache:epoch", "1", 0).Err())
	must(t, red.Set(f.ctx, "una:gateway_cache:ready", "ready", 0).Err())
	wallets, err := wallet.NewService(walletmysql.New(f.db))
	must(t, err)
	type account struct{ user, key, token, raw string }
	accounts := make([]account, 1)
	for i := range accounts {
		user := f.actor.UserID
		result, err := forkDB.ExecContext(f.ctx, "INSERT INTO users(username,password,display_name,role,status,quota,`group`,aff_code,setting) VALUES(?,?,?,1,1,10000000,'default',?,'{}')", user[:16], "synthetic-password", user, user[:12])
		must(t, err)
		owner, err := result.LastInsertId()
		must(t, err)
		tokens, err := newapi.NewHTTPAdapter(newapi.HTTPAdapterConfig{BaseURL: forkURL, MachineCredential: machine, OwnerUserID: int(owner)})
		must(t, err)
		token, err := tokens.CreateToken(f.ctx, newapi.CreateTokenCommand{IdempotencyKey: "img002-profile-token-" + user, UnaUserID: user, Name: "img002-profile-synthetic", Quota: 1000000})
		must(t, err)
		key, err := billing.NewID()
		must(t, err)
		mac := hmac.New(sha256.New, []byte(secret))
		_, err = mac.Write([]byte(token.RawKey))
		must(t, err)
		digest := hex.EncodeToString(mac.Sum(nil))
		_, err = f.db.ExecContext(f.ctx, "INSERT INTO api_keys(id,user_id,name,provision_operation_id,key_hash_secure,key_hash_lookup,hmac_version,newapi_token_id,status) VALUES(?,?,'synthetic',?,?,?,'v1',?,'active')", key, user, key, "synthetic", digest, token.ExternalID)
		must(t, err)
		_, err = f.db.ExecContext(f.ctx, "INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES(?,?,0,0,1)", user, user)
		must(t, err)
		_, err = wallets.CreditIneligible(f.ctx, wallet.WriteCommand{UserID: user, TransactionNo: "img002-profile-seed-" + user, Amount: 15000, FundingSource: wallet.FundingSourceOther})
		must(t, err)
		lookup, err := json.Marshal(map[string]string{"api_key_id": key, "user_id": user, "status": "active"})
		must(t, err)
		must(t, red.Set(f.ctx, "una:{apikey}:lookup:v1:"+digest, lookup, 0).Err())
		must(t, red.HSet(f.ctx, "una:user_status:"+user, "user_id", user, "status", "active", "provisioning_status", "ready", "version", "1").Err())
		must(t, red.HSet(f.ctx, "una:wallet_balance:"+user, "user_id", user, "wallet_id", user, "balance", "10.0000", "freeze_balance", "0.0000", "version", "1").Err())
		accounts[i] = account{user: user, key: key, token: token.ExternalID, raw: token.RawKey}
	}
	h, err := imageapi.NewCommercialHandler(f.db, secret, "v1", "", "")
	must(t, err)
	imageListener, err := net.Listen("tcp", "127.0.0.1:8081")
	must(t, err)
	imageServer := httptest.NewUnstartedServer(h)
	imageServer.Listener = imageListener
	imageServer.Start()
	t.Cleanup(imageServer.Close)
	client := &http.Client{Timeout: 30 * time.Second}
	request := func(a account, prompt, id string) (int, []byte) {
		t.Helper()
		body := fmt.Sprintf(`{"model":%q,"prompt":%q,"n":1}`, publicModel, prompt)
		req, e := http.NewRequestWithContext(f.ctx, http.MethodPost, gatewayURL, strings.NewReader(body))
		must(t, e)
		req.Header.Set("Authorization", "Bearer "+a.raw)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", id)
		req.Header.Set("X-Una-User-ID", accounts[0].user)
		resp, e := client.Do(req)
		must(t, e)
		defer resp.Body.Close()
		raw, e := io.ReadAll(io.LimitReader(resp.Body, 65536))
		must(t, e)
		return resp.StatusCode, raw
	}
	must(t, red.HSet(f.ctx, "una:wallet_balance:"+accounts[0].user, "balance", "0.0000").Err())
	if status, _ := request(accounts[0], "synthetic", strings.Repeat("1", 32)); status != 402 || calls.Load() != 0 {
		t.Fatalf("insufficient balance status=%d supplier=%d", status, calls.Load())
	}
	must(t, red.HSet(f.ctx, "una:wallet_balance:"+accounts[0].user, "balance", "10.0000").Err())
	invalid := accounts[0]
	invalid.raw = "sk-una-invalid-synthetic-key"
	if status, _ := request(invalid, "synthetic", strings.Repeat("2", 32)); status != 401 || calls.Load() != 0 {
		t.Fatal("invalid key forwarded")
	}
	winner := strings.Repeat("3", 32)
	status, raw := request(accounts[0], "synthetic", winner)
	if status != 200 || calls.Load() != 1 {
		t.Fatalf("generation status=%d supplier=%d body=%s", status, calls.Load(), raw)
	}
	var output struct {
		Data []struct {
			B64 string `json:"b64_json"`
			URL string `json:"url"`
		} `json:"data"`
	}
	must(t, json.Unmarshal(raw, &output))
	if len(output.Data) != 1 || (output.Data[0].B64 == "") == (output.Data[0].URL == "") {
		t.Fatalf("profile output shape invalid: %s", raw)
	}
	if profile == "siliconflow_images" {
		if output.Data[0].URL != "https://images.invalid/fixture.png" || output.Data[0].B64 != "" {
			t.Fatalf("SiliconFlow URL normalization lost: %s", raw)
		}
	} else {
		decoded, e := base64.StdEncoding.Strict().DecodeString(output.Data[0].B64)
		if e != nil || !bytes.Equal(decoded, pngBytes.Bytes()) || output.Data[0].URL != "" {
			t.Fatalf("profile Base64 image mismatch: %s", raw)
		}
	}
	reservation, err := imageapi.New(f.db).Get(f.ctx, winner)
	must(t, err)
	if reservation.State != "hold" || reservation.ForkRequestID == "" || reservation.TokenID != accounts[0].token || reservation.FrozenPricing == nil {
		t.Fatalf("reservation identity incomplete: %+v", reservation)
	}
	replayStatus, _ := request(accounts[0], "synthetic", winner)
	if replayStatus != 200 || calls.Load() != 1 {
		t.Fatalf("replay status=%d supplier=%d", replayStatus, calls.Load())
	}
	source, err := newapi.NewLogHTTPAdapter(newapi.LogHTTPAdapterConfig{BaseURL: forkURL, MachineCredential: machine})
	must(t, err)
	worker, err := ingest.NewService(source, ingestmysql.New(f.db), ingest.Config{Overlap: 5 * time.Minute, PageSize: 100, HoldMaxRetry: 1, Now: func() time.Time { return time.Now().Add(2 * time.Second) }})
	must(t, err)
	ingestDeadline := time.Now().Add(10 * time.Second)
	for {
		report, err := worker.RunOnce(f.ctx)
		must(t, err)
		if report.Inserted == 1 {
			break
		}
		if time.Now().After(ingestDeadline) {
			t.Fatalf("ingest=%+v", report)
		}
		time.Sleep(100 * time.Millisecond)
	}
	settler, err := billing.NewSettlement(f.repo, wallets)
	must(t, err)
	for i := 0; i < 2; i++ {
		_, _, err = settler.SettleUnbilled(f.ctx, 100)
		must(t, err)
	}
	var debits int
	var balance string
	must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM transactions WHERE user_id=? AND type='consume'", accounts[0].user).Scan(&debits))
	must(t, f.db.QueryRowContext(f.ctx, "SELECT CAST(balance AS CHAR) FROM wallets WHERE user_id=?", accounts[0].user).Scan(&balance))
	if debits != 1 || balance != "1.0000" {
		t.Fatalf("settlement debits=%d balance=%s", debits, balance)
	}
	if status, replay := request(accounts[0], "synthetic", winner); status != 200 || !bytes.Equal(replay, raw) || calls.Load() != 1 {
		t.Fatal("charged result replay changed output or resubmitted")
	}
	holdStatus, _ := request(accounts[0], "fixture-hold", strings.Repeat("4", 32))
	if holdStatus != 202 || calls.Load() != 2 {
		t.Fatalf("malformed supplier outcome status=%d supplier=%d", holdStatus, calls.Load())
	}
	held, err := imageapi.New(f.db).Get(f.ctx, strings.Repeat("4", 32))
	must(t, err)
	if held.State != "hold" || held.ForkRequestID == "" || len(held.Result) != 0 {
		t.Fatalf("malformed outcome not preserved as HOLD: %+v", held)
	}
	holdReplay, _ := request(accounts[0], "fixture-hold", strings.Repeat("4", 32))
	if holdReplay != 202 || calls.Load() != 2 {
		t.Fatalf("HOLD replay status=%d supplier=%d", holdReplay, calls.Load())
	}
	// Exercise real log ingestion and settlement after the malformed outcome too.
	_, err = worker.RunOnce(f.ctx)
	must(t, err)
	_, _, err = settler.SettleUnbilled(f.ctx, 100)
	must(t, err)
	held, err = imageapi.New(f.db).Get(f.ctx, strings.Repeat("4", 32))
	must(t, err)
	var frozen string
	must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM transactions WHERE user_id=? AND type='consume'", accounts[0].user).Scan(&debits))
	must(t, f.db.QueryRowContext(f.ctx, "SELECT CAST(balance AS CHAR),CAST(freeze_balance AS CHAR) FROM wallets WHERE user_id=?", accounts[0].user).Scan(&balance, &frozen))
	if debits != 1 || held.State != "hold" || len(held.Result) != 0 || balance != "0.5000" || frozen != "0.5000" {
		t.Fatalf("malformed outcome changed accounting: debits=%d state=%s wallet=%s/%s", debits, held.State, balance, frozen)
	}
	t.Logf("PASS %s: candidate->confirm(Serving=false)->mirror ACK->Serving, success POST=1, malformed POST=1, total POST=2, debit=1, exact output, replay/HOLD without resubmission", profile)
	var leftovers int
	must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM image_api_reservations WHERE state='reserved'").Scan(&leftovers))
	if leftovers != 0 {
		t.Fatalf("reserved freezes left behind: %d", leftovers)
	}
}
