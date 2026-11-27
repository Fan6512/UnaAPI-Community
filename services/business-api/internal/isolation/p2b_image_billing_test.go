package isolation

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	outboxmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache"
	cachemysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/mysqlrepo"
	cacheredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/redisrepo"
	"github.com/redis/go-redis/v9"
)

type p2bMarkFailure struct {
	billing.RequestLogRepository
	failed atomic.Bool
}

func (r *p2bMarkFailure) MarkBilled(ctx context.Context, id string, at time.Time) error {
	if r.failed.CompareAndSwap(false, true) {
		return errors.New("isolated interruption after wallet commit")
	}
	return r.RequestLogRepository.MarkBilled(ctx, id, at)
}

func TestP2BImageBindingHoldRecoveryAndExactlyOnceSettlement(t *testing.T) {
	if os.Getenv("UNA_AB_ISOLATED") != "1" {
		t.Skip("requires task-owned isolated MySQL and Redis")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("Linux required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	admin, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer admin.Close()
	name := fmt.Sprintf("una_p2b_%d", time.Now().UnixNano())
	_, err = admin.ExecContext(ctx, "CREATE DATABASE "+name)
	must(t, err)
	db, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/"+name+"?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer db.Close()
	files, err := filepath.Glob("../../migrations/*.sql")
	must(t, err)
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("migrations missing")
	}
	for _, file := range files {
		raw, e := os.ReadFile(file)
		must(t, e)
		_, e = db.ExecContext(ctx, string(raw))
		must(t, e)
	}
	exec := func(q string, args ...any) { t.Helper(); _, e := db.ExecContext(ctx, q, args...); must(t, e) }
	const user = "p2b-user"
	exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,'synthetic','user','active','ready')", user, "p2b@example.invalid")
	for index, key := range []string{"p2b-key1", "p2b-key2"} {
		exec("INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id) VALUES(?,?,'synthetic',?,?)", key, user, key, strconv.Itoa(index+1))
	}
	exec("INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES('p2b-wallet',?,0,0,1)", user)
	wallets, err := wallet.NewService(walletmysql.New(db))
	must(t, err)
	_, err = wallets.CreditIneligible(ctx, wallet.WriteCommand{UserID: user, TransactionNo: "p2b-seed", Amount: 100000, FundingSource: wallet.FundingSourceOther})
	must(t, err)
	repo := ingestmysql.New(db)
	logs := billingmysql.New(db)
	now := time.Now().UTC().Truncate(time.Second)
	accepted := now.Add(-time.Minute)
	sell, buy1, buy2 := billing.Price(300000), billing.Price(100000), billing.Price(200000)
	pricingID, err := billing.NewID()
	must(t, err)
	pricing := billing.ModelPricing{ID: pricingID, Model: "una-fixture-image", DisplayName: "隔离图片Fixture", Provider: "fixture", Type: billing.TypeImage, Unit: billing.PerImage, UnitPrice: &sell, CostUnitPrice: &buy1, CacheHitRatio: billing.FullPrice, V1Status: billing.V1Candidate, Status: billing.PricingActive, Serving: false, CreatedAt: accepted, UpdatedAt: accepted}
	exec("INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,unit_price,cost_unit_price,cache_hit_ratio,v1_status,status,serving,revision,created_at,updated_at) VALUES(?,?,?,'fixture','image','per_image',?,?,'1.0000','candidate','active',FALSE,1,?,?)", pricing.ID, pricing.Model, pricing.DisplayName, sell.String(), buy1.String(), accepted, accepted)
	priceHistory, err := json.Marshal(billing.ProjectAdminPricing(billing.VersionedModelPricing{Pricing: pricing, Revision: 1}))
	must(t, err)
	historyID, err := billing.NewID()
	must(t, err)
	exec("INSERT INTO model_pricing_revisions(id,model,revision,snapshot,reason,created_at) VALUES(?,?,1,?,'隔离r1种子',?)", historyID, pricing.Model, priceHistory, accepted)
	priceService, err := billing.NewAdminPricingService(logs)
	must(t, err)
	contract := billing.ImagePricingContract{Version: 1, FixtureOnly: true, Revision: 1, PricingID: pricingID, EvidenceRef: "fixture:p2b-r1", Currency: "CNY", Unit: billing.PerImage, SellingPrice: &sell, ProcurementPrice: &buy1, CostRatio: billing.FullPrice, Operation: "generation", Size: "NOT_APPLICABLE", SuccessRule: "final_output", ZeroOutputRule: "confirmed_zero", InputImageRule: "NOT_APPLICABLE", FailureRule: "hold", TimeoutRule: "hold", PartialRule: "hold"}
	bindings := map[string]billing.ImageRequestBinding{}
	for _, id := range []string{"a-paid", "c-zero", "e-recover", "b-paid"} {
		b := billing.ImageRequestBinding{RequestID: "req-" + id, NewAPITokenID: "1", UserID: user, APIKeyID: "p2b-key1", PublicModel: "una-fixture-image", UpstreamModel: "fixture-upstream", ChannelID: 7, RequestedCount: 4, RequestedSize: "1024x1024", Contract: contract}
		if id == "b-paid" {
			selling, procurement := "0.450000", "0.200000"
			updated, e := priceService.Update(ctx, billing.PricingActor{UserID: user, Role: "admin", Assurance: "step_up"}, pricing.Model, 1, billing.AdminPricingInput{Model: pricing.Model, DisplayName: pricing.DisplayName, Provider: "fixture", Type: billing.TypeImage, Unit: billing.PerImage, UnitPrice: &selling, CostUnitPrice: &procurement, CacheHitRatio: "1.0000", Status: billing.PricingActive}, "隔离请求前价格修订r2", "p2b-revision-00000002")
			must(t, e)
			if updated.Revision != 2 || updated.Serving {
				t.Fatal("price revision enabled Serving")
			}
			sell2 := billing.Price(450000)
			b.NewAPITokenID = "2"
			b.APIKeyID = "p2b-key2"
			b.ChannelID = 8
			b.Contract.Revision = 2
			b.Contract.EvidenceRef = "fixture:p2b-r2"
			b.Contract.SellingPrice = &sell2
			b.Contract.ProcurementPrice = &buy2
			b.Contract.CostRatio = 15000
		}
		// 绑定先落库，之后才生成模拟最终响应；无生产接受时点声明。
		b, err = repo.StoreFixtureImageBinding(ctx, b)
		must(t, err)
		replayed, e := repo.StoreFixtureImageBinding(ctx, b)
		must(t, e)
		if !replayed.AcceptedAt.Equal(b.AcceptedAt) || b.AcceptedAt.IsZero() {
			t.Fatal("writer did not return immutable canonical time")
		}
		bindings[id] = b
	}
	current, err := logs.GetAdminPricing(ctx, pricing.Model)
	must(t, err)
	if current.Revision != 2 || *current.Pricing.UnitPrice != 450000 || current.Pricing.Serving {
		t.Fatal("current r2 identity mismatch")
	}
	history, err := logs.PricingRevisions(ctx, pricing.Model, 10)
	must(t, err)
	if len(history) != 2 {
		t.Fatal("price revision history missing")
	}
	backdated := bindings["b-paid"]
	backdated.RequestID = "req-backdated-r2"
	backdated.AcceptedAt = accepted
	if _, err := repo.StoreFixtureImageBinding(ctx, backdated); !errors.Is(err, billing.ErrValidation) {
		t.Fatalf("caller backfilled new binding time: %v", err)
	}
	sameSecond := bindings["b-paid"]
	sameSecond.RequestID = "req-same-second-r2"
	sameSecond.AcceptedAt = bindings["b-paid"].AcceptedAt.Truncate(time.Second).Add(500 * time.Millisecond)
	if _, err := repo.StoreFixtureImageBinding(ctx, sameSecond); !errors.Is(err, billing.ErrValidation) {
		t.Fatalf("caller-supplied same-second time accepted: %v", err)
	}
	changed := bindings["a-paid"]
	changed.Contract.Revision = 3
	if _, err := repo.StoreFixtureImageBinding(ctx, changed); !errors.Is(err, ingest.ErrSourceDrift) {
		t.Fatalf("binding overwritten: %v", err)
	}
	if _, err := repo.ResolveImageBinding(ctx, "REQ-a-paid"); !errors.Is(err, ingest.ErrImageContractUnknown) {
		t.Fatal("case-insensitive request binding")
	}
	// 源日志只有秒精度；模拟响应自然进入接受之后的下一秒，不据时间选价格。
	if delay := time.Until(bindings["b-paid"].AcceptedAt.Truncate(time.Second).Add(time.Second)); delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			t.Fatal(ctx.Err())
		case <-timer.C:
		}
	}
	now = time.Now().UTC().Truncate(time.Second)
	channel := uint64(7)
	legacy := int64(99)
	rows := []ingest.RawRow{}
	for _, id := range []string{"a-paid", "b-paid", "c-zero", "d-unknown", "e-recover"} {
		n := int64(2)
		if id == "c-zero" {
			n = 0
		}
		if id == "e-recover" {
			n = 1
		}
		f := &billing.ImageFacts{Version: 1, Operation: "generation", RequestedCount: 4, RequestedSize: "1024x1024", OutputCount: &n, ObservedItems: &n, Source: "response_data", State: "complete", Submission: "responded"}
		token := "1"
		rowChannel := channel
		if id == "b-paid" {
			token = "2"
			rowChannel = 8
		}
		rows = append(rows, ingest.RawRow{ID: id, RequestID: "req-" + id, CreatedAt: now, TokenID: token, UpstreamModel: "fixture-upstream", PublicModel: "una-fixture-image", ChannelID: &rowChannel, RequestPath: "/v1/images/generations", IsStream: id == "b-paid", ImageFacts: f, ImageCount: &legacy, Quota: "0", Status: billing.RequestSuccess})
	}
	newService := func(sourceRows []ingest.RawRow, fixture bool) *ingest.Service {
		s, e := ingest.NewService(p2ImageSource{sourceRows}, repo, ingest.Config{Overlap: time.Second, PageSize: 100, HoldMaxRetry: 1, AllowFixtureImageContracts: fixture, Now: func() time.Time { return now }})
		must(t, e)
		return s
	}
	production := newService(rows, false)
	report, err := production.RunOnce(ctx)
	must(t, err)
	if report.Held != 5 || report.Inserted != 0 {
		t.Fatal("fixture leaked into production default")
	}
	exec("UPDATE billing_ingest_hold SET attempt_count=7,dead_lettered_at=? WHERE newapi_log_id='e-recover'", now)
	fixture := newService(rows[:4], true)
	report, err = fixture.RunOnce(ctx)
	must(t, err)
	if report.Inserted != 3 || report.Held != 1 {
		t.Fatalf("fixture ingest: %+v", report)
	}
	report, err = newService(rows[:4], true).RunOnce(ctx)
	must(t, err)
	if report.Duplicate != 3 || report.Held != 1 {
		t.Fatal("restart replay changed invoices")
	}
	resolved, deferred, err := fixture.RetryHeld(ctx, 100)
	must(t, err)
	if resolved != 0 || deferred != 0 {
		t.Fatal("pending consumed normal retry")
	}
	var payload []byte
	must(t, db.QueryRowContext(ctx, "SELECT redacted_payload FROM billing_ingest_hold WHERE newapi_log_id='e-recover'").Scan(&payload))
	parsed, err := ingest.ParseLogRow(rows[4])
	must(t, err)
	logID, err := billing.NewID()
	must(t, err)
	recoverLog, err := ingest.BuildImageRequestLog(logID, parsed, ingest.Attribution{UserID: user, APIKeyID: "p2b-key1"}, bindings["e-recover"])
	must(t, err)
	if _, err := repo.StoreResolved(ctx, recoverLog, now); !errors.Is(err, ingest.ErrSourceDrift) {
		t.Fatalf("dead letter silently resolved: %v", err)
	}
	if _, err := repo.RecoverFixtureImageHold(ctx, recoverLog, fmt.Sprintf("%064d", 0), now); !errors.Is(err, ingest.ErrSourceDrift) {
		t.Fatal("wrong hold hash accepted")
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(payload))
	inserted, err := repo.RecoverFixtureImageHold(ctx, recoverLog, hash, now)
	must(t, err)
	if !inserted {
		t.Fatal("explicit recovery missing")
	}
	inserted, err = repo.RecoverFixtureImageHold(ctx, recoverLog, hash, now)
	must(t, err)
	if inserted {
		t.Fatal("recovery duplicated usage")
	}
	var attempts int
	var dead, resolvedAt sql.NullTime
	var after []byte
	must(t, db.QueryRowContext(ctx, "SELECT redacted_payload,attempt_count,dead_lettered_at,resolved_at FROM billing_ingest_hold WHERE newapi_log_id='e-recover'").Scan(&after, &attempts, &dead, &resolvedAt))
	if string(after) != string(payload) || attempts != 7 || !dead.Valid || !resolvedAt.Valid {
		t.Fatal("recovery destroyed hold evidence")
	}
	stored, err := logs.ListByUser(ctx, user, 20, nil)
	must(t, err)
	byID := map[string]billing.RequestLog{}
	for _, l := range stored {
		must(t, l.Validate())
		byID[l.NewAPILogID] = l
	}
	if len(stored) != 4 || byID["a-paid"].Cost != 600000 || *byID["a-paid"].UpstreamCost != 200000 || *byID["b-paid"].UpstreamCost != 600000 || byID["c-zero"].ImageBillingSnapshot.Decision.State != billing.ImageConfirmedZero || byID["a-paid"].ImageBillingSnapshot.Binding.Contract.Revision != 1 {
		t.Fatal("quantity, key cost or revision changed")
	}
	if *byID["a-paid"].ChannelID != 7 || *byID["b-paid"].ChannelID != 8 || byID["a-paid"].ImageBillingSnapshot.Binding.ChannelID != 7 || byID["b-paid"].ImageBillingSnapshot.Binding.ChannelID != 8 || byID["a-paid"].ImageBillingSnapshot.Binding.Contract.CostRatio != billing.FullPrice || byID["b-paid"].ImageBillingSnapshot.Binding.Contract.CostRatio != 15000 {
		t.Fatal("physical upstream key/channel costs conflated")
	}
	interrupted, err := billing.NewSettlement(&p2bMarkFailure{RequestLogRepository: logs}, wallets)
	must(t, err)
	if _, err := interrupted.Settle(ctx, byID["a-paid"]); err == nil {
		t.Fatal("missing injected interruption")
	}
	settler, err := billing.NewSettlement(billingmysql.New(db), wallets)
	must(t, err)
	_, err = settler.Settle(ctx, byID["a-paid"])
	must(t, err)
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, e := settler.Settle(ctx, byID["b-paid"]); errs <- e }()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		must(t, e)
	}
	zeroResult, err := settler.Settle(ctx, byID["c-zero"])
	must(t, err)
	if zeroResult.Charged != 0 {
		t.Fatal("confirmed zero charged")
	}
	_, err = settler.Settle(ctx, byID["e-recover"])
	must(t, err)
	var consumes, billed int
	var total, balance, upstreamTotal string
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*),CAST(SUM(amount) AS CHAR) FROM transactions WHERE type='consume'").Scan(&consumes, &total))
	must(t, db.QueryRowContext(ctx, "SELECT CAST(balance AS CHAR) FROM wallets WHERE user_id=?", user).Scan(&balance))
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*),CAST(SUM(upstream_cost) AS CHAR) FROM request_logs WHERE is_billed=TRUE").Scan(&billed, &upstreamTotal))
	if consumes != 3 || total != "-1.8000" || balance != "8.2000" || billed != 4 || upstreamTotal != "0.900000" {
		t.Fatalf("ledger consumes=%d total=%s balance=%s billed=%d upstream=%s", consumes, total, balance, billed, upstreamTotal)
	}
	// 原计数、协议、规则、价格均必须进入漂移比较。
	for _, mutate := range []func(*ingest.RawRow){func(r *ingest.RawRow) { n := int64(1); r.ImageCount = &n }, func(r *ingest.RawRow) { r.IsStream = !r.IsStream }, func(r *ingest.RawRow) { r.RequestID = "req-changed" }, func(r *ingest.RawRow) { n := int64(3); r.ImageFacts.OutputCount = &n; r.ImageFacts.ObservedItems = &n }, func(r *ingest.RawRow) {
		r.ImageFacts.OutputSizes = []string{"2048x2048"}
		r.ImageFacts.OutputSpecSource = "decoded_payload"
	}} {
		raw, _ := json.Marshal(rows[0])
		var candidate ingest.RawRow
		must(t, json.Unmarshal(raw, &candidate))
		mutate(&candidate)
		_, e := newService([]ingest.RawRow{candidate}, true).RunOnce(ctx)
		if e == nil {
			t.Fatal("source drift accepted")
		}
	}
	for _, mutate := range []func(*billing.RequestLog){func(l *billing.RequestLog) { l.ImageBillingSnapshot.Binding.Contract.Revision = 2 }, func(l *billing.RequestLog) {
		p := billing.Price(400000)
		l.ImageBillingSnapshot.Binding.Contract.SellingPrice = &p
		l.UnitPriceSnapshot = &p
		l.Cost, *l.UpstreamCost, *l.GrossMargin, _ = billing.ImageAmounts(*l.ImageCount, l.ImageBillingSnapshot.Binding.Contract)
	}} {
		raw, _ := json.Marshal(byID["a-paid"])
		var candidate billing.RequestLog
		must(t, json.Unmarshal(raw, &candidate))
		mutate(&candidate)
		must(t, candidate.Validate())
		if _, e := repo.StoreResolved(ctx, candidate, now); !errors.Is(e, ingest.ErrSourceDrift) {
			t.Fatalf("bound revision/price drift accepted: %v", e)
		}
	}
	// 无可信绑定的历史 Hold 不能凭当前价格解锁。
	if _, err := repo.ResolveImageBinding(ctx, "req-d-unknown"); !errors.Is(err, ingest.ErrImageContractUnknown) {
		t.Fatal("unknown historical binding invented")
	}
	late := bindings["b-paid"]
	late.RequestID = "req-d-unknown"
	late.NewAPITokenID = "1"
	late.APIKeyID = "p2b-key1"
	late.ChannelID = *rows[3].ChannelID
	late.AcceptedAt = time.Time{}
	late, err = repo.StoreFixtureImageBinding(ctx, late)
	must(t, err)
	if !late.AcceptedAt.After(rows[3].CreatedAt) {
		t.Fatal("late fixture was not accepted after historical response")
	}
	lateReport, err := newService(rows[3:4], true).RunOnce(ctx)
	must(t, err)
	if lateReport.Inserted != 0 || lateReport.Held != 1 {
		t.Fatal("new current revision receipt repriced a historical hold")
	}
	// 真 Redis 消费事务 outbox，版本与钱包余额独立复算。
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379"})
	defer client.Close()
	must(t, client.Ping(ctx).Err())
	cache := cacheredis.New(client, "p2b:"+name+":", time.Minute)
	consumer := walletcache.Consumer{Store: walletcache.AuthoritativeStore{Source: cachemysql.New(db), Cache: cache}}
	dispatcher := outbox.Dispatcher{Store: outboxmysql.New(db), Handlers: map[string]outbox.Handler{walletcache.EventTypeBalanceChanged: consumer}, WorkerID: "p2b-isolated", BatchSize: 20}
	processed, err := dispatcher.ProcessOnce(ctx)
	must(t, err)
	if processed != 4 {
		t.Fatalf("outbox=%d want seed+3 consumes", processed)
	}
	cached, err := client.HGetAll(ctx, cache.Key(user)).Result()
	must(t, err)
	w, err := wallets.Get(ctx, user)
	must(t, err)
	if cached["balance"] != balance || cached["version"] != strconv.FormatUint(w.Version, 10) {
		t.Fatalf("redis mismatch %+v wallet=%+v", cached, w)
	}
	var pending int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM outbox_events WHERE event_type='wallet.balance.changed' AND status<>'completed'").Scan(&pending))
	if pending != 0 {
		t.Fatal("wallet outbox not completed")
	}
	var snapshot []byte
	must(t, db.QueryRowContext(ctx, "SELECT image_billing_snapshot FROM request_logs WHERE newapi_log_id='a-paid'").Scan(&snapshot))
	exec("UPDATE request_logs SET image_billing_snapshot=JSON_SET(image_billing_snapshot,'$.unexpected_version_field',TRUE) WHERE newapi_log_id='a-paid'")
	if _, err := logs.GetAdminRequest(ctx, "a-paid"); !errors.Is(err, billing.ErrValidation) {
		t.Fatal("unknown snapshot accepted")
	}
	var corrupt, retained []byte
	must(t, db.QueryRowContext(ctx, "SELECT image_billing_snapshot FROM request_logs WHERE newapi_log_id='a-paid'").Scan(&corrupt))
	must(t, db.QueryRowContext(ctx, "SELECT image_billing_snapshot FROM request_logs WHERE newapi_log_id='a-paid'").Scan(&retained))
	if string(corrupt) != string(retained) {
		t.Fatal("unknown snapshot cleared")
	}
	exec("UPDATE request_logs SET image_billing_snapshot=? WHERE newapi_log_id='a-paid'", snapshot)
	// 旧图片记录即使 cost=0，也必须停在待审，不能标记已结算。
	exec("INSERT INTO request_logs(id,newapi_log_id,user_id,api_key_id,model,request_type,status,cost) VALUES('p2b-legacy','p2b-legacy',?,?,'legacy-image','image','failed',0)", user, "p2b-key1")
	legacyLog, err := logs.GetAdminRequest(ctx, "p2b-legacy")
	must(t, err)
	if _, err := settler.Settle(ctx, legacyLog); !errors.Is(err, billing.ErrSettlementInvalidFact) {
		t.Fatal("legacy image zero marked billed")
	}
	var originalHold []byte
	must(t, db.QueryRowContext(ctx, "SELECT redacted_payload FROM billing_ingest_hold WHERE newapi_log_id='d-unknown'").Scan(&originalHold))
	exec("UPDATE billing_ingest_hold SET redacted_payload=JSON_SET(redacted_payload,'$.image_facts.version',99) WHERE newapi_log_id='d-unknown'")
	var unknownHold []byte
	must(t, db.QueryRowContext(ctx, "SELECT redacted_payload FROM billing_ingest_hold WHERE newapi_log_id='d-unknown'").Scan(&unknownHold))
	_, _, err = fixture.RetryHeld(ctx, 100)
	must(t, err)
	must(t, db.QueryRowContext(ctx, "SELECT redacted_payload FROM billing_ingest_hold WHERE newapi_log_id='d-unknown'").Scan(&retained))
	if string(unknownHold) != string(retained) {
		t.Fatal("unknown image hold cleared")
	}
	exec("UPDATE billing_ingest_hold SET redacted_payload=? WHERE newapi_log_id='d-unknown'", originalHold)
	t.Logf("isolated fixture only: db=%s revision1 delayed across actual model_pricing r2 stable; 4 billed image logs, 3 consume transactions, RMB1.8000 charge, RMB0.900000 upstream, balance8.2000; Redis version=%s; hold evidence retained", name, cached["version"])
}
