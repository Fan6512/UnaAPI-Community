package imageapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	_ "github.com/go-sql-driver/mysql"
)

func newReservationTestDatabase(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("IMG74_MYSQL_DSN")
	if dsn == "" {
		t.Skip("task-owned isolated MySQL required")
	}
	admin, err := sql.Open("mysql", dsn)
	must(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("una_img74_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	must(t, err)
	// Each real-MySQL test owns a fresh scratch schema. Drop only that schema
	// after all test database handles have closed; never touch the supplied DSN DB.
	t.Cleanup(func() {
		if _, dropErr := admin.Exec("DROP DATABASE IF EXISTS " + name); dropErr != nil {
			t.Errorf("clean up task-owned image test schema: %v", dropErr)
		}
	})
	// DSN is explicitly supplied for this isolated test server, never production.
	end := strings.LastIndex(dsn, "/")
	if end < 0 {
		t.Fatal("invalid test DSN")
	}
	query := ""
	if i := strings.Index(dsn[end:], "?"); i >= 0 {
		query = dsn[end+i:]
	}
	db, err := sql.Open("mysql", dsn[:end+1]+name+query)
	must(t, err)
	t.Cleanup(func() { _ = db.Close() })
	files, err := filepath.Glob("../../migrations/*.sql")
	must(t, err)
	for _, file := range files {
		raw, e := os.ReadFile(file)
		must(t, e)
		_, e = db.Exec(string(raw))
		must(t, e)
	}
	return db
}

func TestReservationMySQL(t *testing.T) {
	db := newReservationTestDatabase(t)
	ctx := context.Background()
	exec := func(q string, args ...any) { t.Helper(); _, e := db.Exec(q, args...); must(t, e) }
	user := strings.Repeat("a", 32)
	key := strings.Repeat("b", 32)
	exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,'synthetic','user','active','ready')", user, "image74@example.invalid")
	exec("INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES(?,?,0.5000,0,1)", user, user)
	exec("INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id,status) VALUES(?,?,'synthetic',?,'77','active')", key, user, key)
	s := New(db)
	digest := strings.Repeat("c", 64)
	ids := []string{strings.Repeat("1", 32), strings.Repeat("2", 32)}
	results := make([]error, 2)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = s.Reserve(ctx, user, key, ids[i], digest, "sensenova-u1.5-lite")
		}(i)
	}
	wg.Wait()
	winner := ""
	success := 0
	for i, e := range results {
		if e == nil {
			success++
			winner = ids[i]
		} else if e != wallet.ErrInsufficientBalance {
			t.Fatalf("reserve error %v", e)
		}
	}
	if success != 1 {
		t.Fatalf("got %d reservations", success)
	}
	r, err := s.Get(ctx, winner)
	must(t, err)
	replay, err := New(db).Reserve(ctx, user, key, winner, digest, "sensenova-u1.5-lite")
	must(t, err)
	if replay.FreezeID != r.FreezeID {
		t.Fatal("freeze changed on retry")
	}
	if _, e := s.Reserve(ctx, user, key, winner, strings.Repeat("d", 64), "sensenova-u1.5-lite"); e != ErrConflict {
		t.Fatalf("digest conflict %v", e)
	}
	claimed, err := s.Claim(ctx, winner)
	must(t, err)
	if !claimed {
		t.Fatal("first claim rejected")
	}
	claimed, err = New(db).Claim(ctx, winner)
	must(t, err)
	if claimed {
		t.Fatal("restart resubmitted provider")
	}
	if _, e := s.Resolve(ctx, winner, ids[0]+"bad", true); e != ErrValidation {
		t.Fatal("uncorrelated fact accepted")
	}
	// Recreated service models a crash between claim and provider resolution.
	r, err = New(db).Get(ctx, winner)
	must(t, err)
	if r.State != "hold" {
		t.Fatal("unknown lost hold")
	}
	// Fail the state write after Wallet has applied Consume inside the same tx.
	exec(`CREATE TRIGGER image_resolution_crash BEFORE UPDATE ON image_api_reservations FOR EACH ROW BEGIN IF NEW.state='charged' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture crash after consume'; END IF; END`)
	if _, e := New(db).Resolve(ctx, winner, winner, true); e == nil {
		t.Fatal("injected crash did not fail")
	}
	var crashCount int
	must(t, db.QueryRow("SELECT COUNT(*) FROM transactions WHERE user_id=? AND type='consume'", user).Scan(&crashCount))
	if crashCount != 0 {
		t.Fatal("failed transaction retained consume")
	}
	var crashBalance, crashFrozen string
	must(t, db.QueryRow("SELECT CAST(balance AS CHAR),CAST(freeze_balance AS CHAR) FROM wallets WHERE user_id=?", user).Scan(&crashBalance, &crashFrozen))
	if crashBalance != "0.0000" || crashFrozen != "0.5000" {
		t.Fatal("crash did not preserve original freeze")
	}
	r, err = New(db).Get(ctx, winner)
	must(t, err)
	if r.State != "hold" {
		t.Fatal("crash lost hold")
	}
	exec("DROP TRIGGER image_resolution_crash")
	resolveErrors := make([]error, 2)
	resolveFlags := make([]bool, 2)
	for i := range resolveErrors {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var record Record
			record, resolveErrors[i] = New(db).Resolve(ctx, winner, winner, true)
			resolveFlags[i] = record.Idempotent
			if resolveErrors[i] == nil && record.State != "charged" {
				resolveErrors[i] = errors.New("not charged")
			}
		}(i)
	}
	wg.Wait()
	for _, e := range resolveErrors {
		must(t, e)
	}
	if resolveFlags[0] == resolveFlags[1] {
		t.Fatal("concurrent resolution lost first/replay identity")
	}
	if _, e := s.Resolve(ctx, winner, winner, false); e != ErrConflict {
		t.Fatal("opposite terminal fact accepted")
	}
	var count int
	must(t, db.QueryRow("SELECT COUNT(*) FROM transactions WHERE user_id=? AND type='consume'", user).Scan(&count))
	if count != 1 {
		t.Fatalf("consume count %d", count)
	}
	var balance, frozen string
	must(t, db.QueryRow("SELECT CAST(balance AS CHAR),CAST(freeze_balance AS CHAR) FROM wallets WHERE user_id=?", user).Scan(&balance, &frozen))
	if balance != "0.0000" || frozen != "0.0000" {
		t.Fatalf("wallet %s/%s", balance, frozen)
	}
	// A separate request with .49 cannot reserve, hence cannot claim/submit.
	exec("UPDATE wallets SET balance=0.4900 WHERE user_id=?", user)
	poor := strings.Repeat("3", 32)
	if _, e := s.Reserve(ctx, user, key, poor, digest, "sensenova-u1.5-lite"); e != wallet.ErrInsufficientBalance {
		t.Fatalf(".49 admitted %v", e)
	}
	claimed, err = s.Claim(ctx, poor)
	must(t, err)
	if claimed {
		t.Fatal("failed reserve claimed")
	}
	exec("UPDATE wallets SET balance=0.5000 WHERE user_id=?", user)
	release := strings.Repeat("4", 32)
	_, err = s.Reserve(ctx, user, key, release, digest, "sensenova-u1.5-lite")
	must(t, err)
	claimed, err = s.Claim(ctx, release)
	must(t, err)
	if !claimed {
		t.Fatal("release claim")
	}
	for i := 0; i < 2; i++ {
		_, err = New(db).Resolve(ctx, release, release, false)
		must(t, err)
	}
	must(t, db.QueryRow("SELECT CAST(balance AS CHAR),CAST(freeze_balance AS CHAR) FROM wallets WHERE user_id=?", user).Scan(&balance, &frozen))
	if balance != "0.5000" || frozen != "0.0000" {
		t.Fatalf("release wallet %s/%s", balance, frozen)
	}
	exec("UPDATE api_keys SET status='revoked' WHERE id=?", key)
	if _, e := s.Reserve(ctx, user, key, strings.Repeat("5", 32), digest, "sensenova-u1.5-lite"); e != sql.ErrNoRows {
		t.Fatalf("revoked accepted %v", e)
	}
	exec("UPDATE api_keys SET status='active' WHERE id=?", key)
	var calls atomic.Int32
	provider := providerFunc(func(_ context.Context, id string, _ json.RawMessage) (ProviderResult, error) {
		calls.Add(1)
		return ProviderResult{RequestID: id, Decision: "charged", Image: json.RawMessage(`{"data":[{"url":"fixture:image"}]}`)}, nil
	})
	handler := Handler{Service: s, Provider: provider, Authenticate: func(r *http.Request) (string, string, error) {
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			return "", "", errors.New("invalid key")
		}
		return user, key, nil
	}}
	invoke := func(id string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"sensenova-u1.5-lite","prompt":"fixture"}`))
		r.Header.Set("Authorization", "Bearer fixture-key")
		r.Header.Set("Idempotency-Key", id)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	exec("UPDATE wallets SET balance=0.4900 WHERE user_id=?", user)
	if w := invoke(strings.Repeat("6", 32)); w.Code != 402 || calls.Load() != 0 {
		t.Fatalf(".49 HTTP status %d calls %d", w.Code, calls.Load())
	}
	exec("UPDATE wallets SET balance=0.5000 WHERE user_id=?", user)
	codes := make([]int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); codes[i] = invoke(strings.Repeat(fmt.Sprint(i+7), 32)).Code }(i)
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("HTTP supplier calls %d", calls.Load())
	}
	httpWinner := ""
	for i, c := range codes {
		if c == 200 {
			httpWinner = strings.Repeat(fmt.Sprint(i+7), 32)
		} else if c != 402 {
			t.Fatalf("HTTP concurrent status %d", c)
		}
	}
	if httpWinner == "" {
		t.Fatal("no HTTP success")
	}
	if w := invoke(httpWinner); w.Code != 200 || calls.Load() != 1 || !strings.Contains(w.Body.String(), "fixture:image") {
		t.Fatal("HTTP retry submitted")
	}
	if _, e := New(db).ResolveResult(ctx, httpWinner, httpWinner, true, json.RawMessage(`{"other":"result"}`)); e != ErrConflict {
		t.Fatal("terminal result overwritten")
	}
	exec("UPDATE wallets SET balance=0.5000 WHERE user_id=?", user)
	handler.Provider = providerFunc(func(context.Context, string, json.RawMessage) (ProviderResult, error) {
		calls.Add(1)
		return ProviderResult{}, context.Canceled
	})
	cancelID := strings.Repeat("9", 32)
	if w := invoke(cancelID); w.Code != 202 {
		t.Fatalf("cancel status %d", w.Code)
	}
	r, err = New(db).Get(ctx, cancelID)
	must(t, err)
	if r.State != "hold" {
		t.Fatal("cancellation released")
	}
	if w := invoke(cancelID); w.Code != 202 || calls.Load() != 2 {
		t.Fatal("cancel retried supplier")
	}
	_, err = New(db).Resolve(ctx, cancelID, cancelID, false)
	must(t, err)
	// Freeze all three sources, then add fresh activity before resolving. The
	// resolution must still use the original reservation's exact source vector.
	orderID := strings.Repeat("d", 32)
	exec("INSERT INTO payment_orders(id,user_id,order_no,payment_method,payment_channel,amount,status,expire_at) VALUES(?,?,?,'alipay','fixture',100,'credited',?)", orderID, user, "fixture-image74-order", time.Now().Add(time.Hour))
	exec("INSERT INTO payment_order_funds(order_id,user_id,credited_amount,available_amount,consumed_amount,credited_at) VALUES(?,?,1.0000,0.2000,0.8000,?)", orderID, user, time.Now())
	exec("UPDATE wallets SET balance=0.3000,rebate_eligible_balance=0.2000,promo_balance=0.2000 WHERE user_id=?", user)
	sourceID := strings.Repeat("e", 32)
	r, err = s.Reserve(ctx, user, key, sourceID, digest, "sensenova-u1.5-lite")
	must(t, err)
	expectedSources := wallet.SourceAmounts{Activity: 1000, Recharge: 2000, Rebate: 2000}
	if r.Sources != expectedSources {
		t.Fatalf("original sources %+v", r.Sources)
	}
	claimed, err = s.Claim(ctx, sourceID)
	must(t, err)
	if !claimed {
		t.Fatal("source claim")
	}
	exec("UPDATE wallets SET balance=balance+1.0000 WHERE user_id=?", user)
	_, err = New(db).Resolve(ctx, sourceID, sourceID, true)
	must(t, err)
	var sourceJSON []byte
	var rebateBasis string
	must(t, db.QueryRow("SELECT sources,CAST(rebate_basis_delta AS CHAR) FROM transactions WHERE transaction_no=?", "image-resolve:"+sourceID).Scan(&sourceJSON, &rebateBasis))
	var actualSources wallet.SourceAmounts
	must(t, json.Unmarshal(sourceJSON, &actualSources))
	if actualSources != expectedSources || rebateBasis != "0.2000" {
		t.Fatalf("settled sources %+v basis %s", actualSources, rebateBasis)
	}
	var orderConsumed, orderReserved string
	must(t, db.QueryRow("SELECT CAST(consumed_amount AS CHAR),CAST(reserved_amount AS CHAR) FROM payment_order_funds WHERE order_id=?", orderID).Scan(&orderConsumed, &orderReserved))
	if orderConsumed != "1.0000" || orderReserved != "0.0000" {
		t.Fatalf("order funds %s/%s", orderConsumed, orderReserved)
	}
	priorCalls := calls.Load()
	for _, body := range []string{`{"model":"sensenova-u1.5-lite","prompt":"x","n":0}`, `{"model":"sensenova-u1.5-lite","prompt":"x","extra":true}`} {
		req := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer fixture-key")
		req.Header.Set("Idempotency-Key", strings.Repeat("f", 32))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 400 {
			t.Fatalf("invalid parameters status %d", w.Code)
		}
	}
	badAuth := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{}`))
	badWriter := httptest.NewRecorder()
	handler.ServeHTTP(badWriter, badAuth)
	if badWriter.Code != 401 {
		t.Fatal("bad auth admitted")
	}
	if calls.Load() != priorCalls {
		t.Fatal("rejected request submitted")
	}
	handler.Provider = providerFunc(func(_ context.Context, id string, _ json.RawMessage) (ProviderResult, error) {
		calls.Add(1)
		return ProviderResult{RequestID: id, Decision: "charged", Image: json.RawMessage(`{broken`)}, nil
	})
	invalidResultID := strings.Repeat("f", 32)
	if w := invoke(invalidResultID); w.Code != 202 {
		t.Fatalf("invalid result status %d", w.Code)
	}
	r, err = New(db).Get(ctx, invalidResultID)
	must(t, err)
	if r.State != "hold" {
		t.Fatal("invalid result charged")
	}
	_, err = s.Resolve(ctx, invalidResultID, invalidResultID, false)
	must(t, err)
	unit, cost := billing.Price(500000), billing.Price(100000)
	pricing := billing.ProjectAdminPricing(billing.VersionedModelPricing{Revision: 1, Pricing: billing.ModelPricing{ID: strings.Repeat("1", 32), Model: "sensenova-u1.5-lite", DisplayName: "fixture", Provider: "sensenova", Type: billing.TypeImage, Unit: billing.PerImage, UnitPrice: &unit, CostUnitPrice: &cost, CacheHitRatio: 10000, Status: billing.PricingActive, V1Status: billing.V1Enabled, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}})
	pricingRaw, err := json.Marshal(pricing)
	must(t, err)
	exec("INSERT INTO model_pricing_revisions(id,model,revision,snapshot,reason) VALUES(?,?,1,?,'fixture')", strings.Repeat("2", 32), pricing.Model, pricingRaw)
	pricedID := strings.Repeat("0", 32)
	r, err = s.ReservePriced(ctx, user, key, pricedID, digest, pricing)
	must(t, err)
	if r.FrozenPricing == nil || r.FrozenPricing.Revision != 1 || r.TokenID != "77" {
		t.Fatal("pricing/token identity absent")
	}
	changedPricing := pricing
	badPrice := "0.600000"
	changedPricing.UnitPrice = &badPrice
	_, err = New(db).ReservePriced(ctx, user, key, pricedID, digest, changedPricing)
	must(t, err)
	if _, e := s.ReservePriced(ctx, user, key, strings.Repeat("a", 32), digest, changedPricing); e != ErrValidation {
		t.Fatalf("unapproved price accepted %v", e)
	}
	_, err = s.Claim(ctx, pricedID)
	must(t, err)
	must(t, s.BindFork(ctx, pricedID, "fork-generated-request-1"))
	must(t, s.BindFork(ctx, pricedID, "fork-generated-request-1"))
	if e := s.BindFork(ctx, pricedID, "other-fork-request"); e != ErrConflict {
		t.Fatal("fork rebound")
	}
	r, err = s.GetByFork(ctx, "fork-generated-request-1")
	must(t, err)
	if r.RequestID != pricedID {
		t.Fatal("fork lookup mismatch")
	}
	otherPricedID := strings.Repeat("a", 32)
	_, err = s.ReservePriced(ctx, user, key, otherPricedID, digest, pricing)
	must(t, err)
	_, err = s.Claim(ctx, otherPricedID)
	must(t, err)
	if e := s.BindFork(ctx, otherPricedID, "fork-generated-request-1"); e == nil {
		t.Fatal("fork reused across requests")
	}
	pendingOutput := json.RawMessage(`{"data":[{"url":"fixture:pending"}]}`)
	must(t, s.SavePendingResult(ctx, pricedID, pendingOutput))
	must(t, s.SavePendingResult(ctx, pricedID, pendingOutput))
	if e := s.SavePendingResult(ctx, pricedID, json.RawMessage(`{"data":[]}`)); e != ErrConflict {
		t.Fatal("pending result rewritten")
	}
	r, err = s.Get(ctx, pricedID)
	must(t, err)
	if r.State != "hold" || !strings.Contains(string(r.Result), "fixture:pending") {
		t.Fatal("pending output lost or prematurely charged")
	}
	logID := strings.Repeat("b", 32)
	r, err = s.ResolveLog(ctx, pricedID, pricedID, true, logID)
	must(t, err)
	if !strings.Contains(string(r.Result), "fixture:pending") {
		t.Fatal("settlement lost pending result")
	}
	var relatedLog string
	must(t, db.QueryRow("SELECT related_log_id FROM transactions WHERE transaction_no=?", "image-resolve:"+pricedID).Scan(&relatedLog))
	if relatedLog != logID {
		t.Fatal("consume missing audit log association")
	}
	// Deterministic log-before-response ordering models ingestion racing a slow
	// response body. Output persistence must succeed after the charge commits.
	must(t, s.BindFork(ctx, otherPricedID, "fork-generated-request-2"))
	_, err = s.ResolveLog(ctx, otherPricedID, otherPricedID, true, strings.Repeat("c", 32))
	must(t, err)
	lateOutput := json.RawMessage(`{"data":[{"url":"fixture:late-body"}]}`)
	must(t, New(db).SavePendingResult(ctx, otherPricedID, lateOutput))
	r, err = New(db).Get(ctx, otherPricedID)
	must(t, err)
	if r.State != "charged" || !strings.Contains(string(r.Result), "fixture:late-body") {
		t.Fatal("log-before-body output lost")
	}
	for _, wire := range []struct {
		name, body string
		accepted   bool
	}{
		{"url", `{"created":1710000000,"data":[{"url":"https://image.example.invalid/result.png?signed=fixture"}],"usage":{"ignored":true}}`, true},
		{"base64", `{"data":[{"b64_json":"aW1hZ2U="}]}`, true},
		{"ambiguous", `{"data":[{"url":"https://image.example.invalid/result.png","b64_json":"aW1hZ2U="}]}`, false},
		{"count mismatch", `{"data":[{"b64_json":"aQ=="},{"b64_json":"aQ=="}]}`, false},
		{"truncated", `{"data":[`, false},
	} {
		t.Run(wire.name, func(t *testing.T) {
			fork := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/v1/images/generations" || req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer sk-una-test" {
					t.Error("provider request lost the original method, path or API key")
				}
				w.Header().Set("X-Oneapi-Request-Id", "fork-generated-request-2")
				_, _ = w.Write([]byte(wire.body))
			}))
			defer fork.Close()
			p := &forkProvider{service: s, baseURL: fork.URL, client: fork.Client()}
			call := context.WithValue(ctx, credentialContextKey{}, "sk-una-test")
			result, e := p.Generate(call, otherPricedID, json.RawMessage(`{"model":"sensenova-u1.5-lite","prompt":"fixture","n":1}`))
			if wire.accepted && (e != nil || result.Decision != "pending" || !json.Valid(result.Image) || strings.Contains(string(result.Image), "usage")) || !wire.accepted && e == nil {
				t.Fatalf("unexpected image result: decision=%s error=%v", result.Decision, e)
			}
		})
	}
	var owners int
	must(t, db.QueryRow("SELECT COUNT(*) FROM image_api_key_owners WHERE api_key_id=?", key).Scan(&owners))
	if owners != 1 {
		t.Fatal("legacy billing owner absent")
	}
}

type providerFunc func(context.Context, string, json.RawMessage) (ProviderResult, error)

func (f providerFunc) Generate(ctx context.Context, id string, body json.RawMessage) (ProviderResult, error) {
	return f(ctx, id, body)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestReservationValidation(t *testing.T) {
	s := New(nil)
	if _, e := s.Reserve(context.Background(), "bad", "bad", "bad", "bad", "sensenova-u1.5-lite"); e != ErrValidation {
		t.Fatal(e)
	}
	if _, e := s.Resolve(context.Background(), strings.Repeat("a", 32), strings.Repeat("b", 32), true); e != ErrValidation {
		t.Fatal(e)
	}
	if _, e := s.ResolveLog(context.Background(), strings.Repeat("a", 32), strings.Repeat("a", 32), true, "bad"); e != ErrValidation {
		t.Fatal(e)
	}
}

func TestIsolatedEntryRejectsUncontrolledRuntime(t *testing.T) {
	t.Setenv("UNA_AB_ISOLATED", "0")
	if _, err := NewIsolatedHandler(new(sql.DB), "http://127.0.0.1:3008", strings.Repeat("s", 32), "v1"); err != ErrValidation {
		t.Fatal("nonisolated entry accepted")
	}
	t.Setenv("UNA_AB_ISOLATED", "1")
	if _, err := NewIsolatedHandler(new(sql.DB), "http://supplier.example.invalid", strings.Repeat("s", 32), "v1"); err != ErrValidation {
		t.Fatal("external supplier URL accepted")
	}
}

func TestCommercialImageProtocolAndPerChannelPriceSnapshot(t *testing.T) {
	now := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	retail, base := billing.Price(800000), billing.Price(300000)
	pricing := billing.VersionedModelPricing{Revision: 7, Pricing: billing.ModelPricing{
		ID: "price", Model: "image", Provider: "synthetic", Type: billing.TypeImage, Unit: billing.PerImage,
		UnitPrice: &retail, CostUnitPrice: &base, Status: billing.PricingActive, V1Status: billing.V1Enabled, Serving: true,
	}}
	for _, tc := range []struct {
		name, channel, profile string
		ratio                  billing.Ratio
		cost                   billing.Price
	}{
		{"legacy", "channel-a", "", 10000, 300000},
		{"openai", "channel-b", "openai_images", 20000, 600000},
		{"ark blocked", "channel-b", "ark_images", 20000, 0},
		{"siliconflow blocked", "channel-b", "siliconflow_images", 20000, 0},
		{"mismatched ratio", "channel-b", "openai_images", 20000, 0},
		{"mismatched fingerprint", "channel-b", "openai_images", 20000, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			upstream, url := tc.channel+"-model", "https://"+tc.channel+".invalid"
			fingerprint := strings.Repeat(string(tc.channel[len(tc.channel)-1]), 64)
			contract := billing.FixedImageContract{
				Version: 1, State: "confirmed", Scope: "real", Supplier: "synthetic", ChannelID: tc.channel, BaseURL: url,
				UpstreamModel: upstream, CredentialFingerprint: fingerprint, Currency: "CNY", Unit: billing.PerImage,
				Operation: "generation", Size: "NOT_APPLICABLE", AllAllowedSizesConfirmed: true, PriceSource: tc.channel + " price sheet",
				RulesSource: "rules", ContractVersion: "v1", EffectiveFrom: now.Add(-time.Hour),
				SuccessRule: "final_output", ZeroOutputRule: "hold", FailureRule: "hold", TimeoutRule: "hold", PartialRule: "hold", InputImageRule: "NOT_APPLICABLE",
			}
			fixed := billing.FixedImageSnapshot{
				PricingID: "price", Revision: pricing.Revision, Supplier: "synthetic", Model: "image", UpstreamModel: upstream,
				MappingID: tc.channel + "-mapping", MappingVersion: 3, ChannelID: 5, UnitPrice: retail, ProcurementPrice: base,
				CostRatio: tc.ratio, PublishedAt: now.Add(-time.Minute), Contract: contract,
			}
			enabled := true
			snapshot := billing.MirrorExecutionSnapshot{
				Version: 1, GateOperationID: "gate", GateGeneration: 1, Accepting: true, MappingEnabled: &enabled,
				Pricing: billing.ProjectAdminPricing(pricing), MappingID: fixed.MappingID, MappingVersion: fixed.MappingVersion,
				CostRatio: tc.ratio.String(), FixedImage: &fixed,
			}
			if tc.name == "mismatched ratio" {
				snapshot.CostRatio = billing.FullPrice.String()
			}
			if tc.name == "mismatched fingerprint" {
				fingerprint = strings.Repeat("d", 64)
			}
			raw, _ := json.Marshal(snapshot)
			var evidence any
			if tc.profile != "" {
				evidence = fmt.Sprintf(`{"image_capabilities":{"version":1,"operation":"generation","request_profile":%q,"size_mode":"provider_default","default_size":null,"allowed_sizes":[],"custom_size":null,"max_n":1,"streaming":false,"quality_values":[],"style_values":[],"output_formats":[],"supports_watermark":false,"rules_source":"rules","confirmed":true}}`, tc.profile)
			}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT o.execution_snapshot.*m.verification_evidence").WithArgs("price", 7).
				WillReturnRows(sqlmock.NewRows(make([]string, 8)).AddRow(raw, 5, tc.channel, "synthetic", url, fingerprint, upstream, evidence))
			mock.ExpectRollback()
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			got, err := commercialContract(context.Background(), tx, pricing, now, imageInput{})
			if rollbackErr := tx.Rollback(); rollbackErr != nil {
				t.Fatal(rollbackErr)
			}
			if tc.cost == 0 {
				if !errors.Is(err, ErrValidation) {
					t.Fatalf("unsafe snapshot accepted: %+v err=%v", got, err)
				}
			} else {
				sale, cost, _, amountErr := got.Amounts(1)
				if err != nil || amountErr != nil || sale != retail || cost != tc.cost || got.Contract.ChannelID != tc.channel || got.CostRatio != tc.ratio {
					t.Fatalf("sale=%s cost=%s snapshot=%+v err=%v amountErr=%v", sale, cost, got, err, amountErr)
				}
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCommercialImageReplayKeepsFrozenExecution(t *testing.T) {
	for _, state := range []string{"reserved", "hold"} {
		t.Run(state, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			s := New(db)
			s.commercial = true
			id, user, key, digest := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32), strings.Repeat("d", 64)
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT k.user_id,COALESCE").WithArgs(key, user).
				WillReturnRows(sqlmock.NewRows([]string{"user", "token"}).AddRow(user, "token"))
			mock.ExpectQuery("SELECT .* FROM image_api_reservations WHERE request_id=.*FOR UPDATE").WithArgs(id).
				WillReturnRows(sqlmock.NewRows(make([]string, 16)).AddRow(id, user, key, digest, "image", state, "freeze",
					`{}`, "", time.Now().UTC(), nil, "token", "", `{}`, "0.0080", `{"mapping_id":"saved-mapping","execution":{"profile":"ark_images","size":"2K"}}`))
			mock.ExpectCommit()
			got, err := s.ReservePriced(context.Background(), user, key, id, digest, billing.AdminPricingView{Model: "image"})
			if err != nil || got.State != state || got.Fixed.Execution.Size != "2K" || got.Fixed.Execution.Profile != "ark_images" {
				t.Fatalf("replay state=%s err=%v", got.State, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestImageInputValidationBeforeReservation(t *testing.T) {
	for _, raw := range []string{
		`{"model":"img","prompt":"test","n":2}`,
		`{"model":"img","prompt":"test","n":null}`,
		`{"model":"img","prompt":"test","size":300}`,
		`{"model":"img","prompt":"test","size":""}`,
		`{"model":"img","prompt":"test","size":"2K","size":"4K"}`,
		`{"model":"img","prompt":"test","stream":false}`,
		`{"model":"img","prompt":"test","image_size":"2K"}`,
		`{"model":"img","prompt":"test","num_inference_steps":28}`,
	} {
		if _, err := decodeImageInput([]byte(raw)); !errors.Is(err, ErrValidation) {
			t.Errorf("unsafe image request accepted: %s", raw)
		}
	}
	input, err := decodeImageInput([]byte(`{"size":"2K","prompt":"test","model":"img"}`))
	if err != nil || string(input.normalized(input.Size)) != `{"model":"img","prompt":"test","n":1,"size":"2K"}` {
		t.Fatalf("unexpected normalized image request: %s %v", input.normalized(input.Size), err)
	}
	if body := string(input.normalized("")); body != `{"model":"img","prompt":"test","n":1}` {
		t.Fatalf("provider default should omit size: %s", body)
	}
}
