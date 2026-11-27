package isolation

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	outboxmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache"
	cachemysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/mysqlrepo"
	cacheredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/redisrepo"
	"github.com/redis/go-redis/v9"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestP2BBImageUnifiedOnboardingFixedBilling(t *testing.T) {
	if os.Getenv("UNA_AB_ISOLATED") != "1" {
		t.Skip("task-owned Linux MySQL/Redis required")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("Linux required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	admin, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer admin.Close()
	name := fmt.Sprintf("una_p2bb_%d", time.Now().UnixNano())
	_, err = admin.ExecContext(ctx, "CREATE DATABASE "+name)
	must(t, err)
	db, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/"+name+"?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer db.Close()
	exec := func(q string, args ...any) { t.Helper(); _, e := db.ExecContext(ctx, q, args...); must(t, e) }
	files, err := filepath.Glob("../../migrations/*.sql")
	must(t, err)
	sort.Strings(files)
	for _, file := range files {
		raw, e := os.ReadFile(file)
		must(t, e)
		exec(string(raw))
	}
	user, err := billing.NewID()
	must(t, err)
	key, err := billing.NewID()
	must(t, err)
	exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,'synthetic','admin','active','ready')", user, user+"@example.invalid")
	exec("INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES(?,?,0,0,1)", user, user)
	exec("INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id) VALUES(?,?,'synthetic',?,'77')", key, user, key)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"sensenova-u1.5-lite"}]}`)
	}))
	defer upstream.Close()
	repo := billingmysql.New(db)
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	must(t, err)
	channels, err := channeladmin.NewService(repo, ring, p1DiscoveryTester(upstream.URL))
	must(t, err)
	actor := channeladmin.Actor{UserID: user, Role: "admin", Assurance: "step_up"}
	input := channeladmin.ChannelInput{Name: "image-primary", Provider: "una", AdapterType: "openai-compatible", BaseURL: "http://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), DefaultPriority: 100, DefaultWeight: 1, Status: "active"}
	first, err := channels.Create(ctx, actor, input, "isolated-primary-key", "隔离图片账号", "p2bb-primary-create-0001")
	must(t, err)
	input.Name = "image-backup"
	second, err := channels.Create(ctx, actor, input, "isolated-backup-key", "隔离图片账号", "p2bb-backup-create-0001")
	must(t, err)
	contract := func(c channeladmin.Channel, state string) billing.FixedImageContract {
		return billing.FixedImageContract{Version: 1, State: state, Scope: "isolated_mock", Supplier: "una", BaseURL: c.BaseURL, UpstreamModel: "sensenova-u1.5-lite", ChannelID: c.ID, CredentialFingerprint: c.Credential.SecretFingerprint, Currency: "CNY", Unit: billing.PerImage, Operation: "generation", Size: "NOT_APPLICABLE", AllAllowedSizesConfirmed: true, PriceSource: "synthetic procurement fixture", RulesSource: "synthetic final output rule", ContractVersion: "mock-v1", EffectiveFrom: time.Now().UTC().Add(-time.Hour), SuccessRule: "final_output", ZeroOutputRule: "hold", FailureRule: "hold", TimeoutRule: "hold", PartialRule: "hold", InputImageRule: "NOT_APPLICABLE"}
	}
	evidence := func(c billing.FixedImageContract) json.RawMessage {
		raw, e := json.Marshal(map[string]any{"image_contract": c})
		must(t, e)
		return raw
	}
	service, err := billing.NewAdminPricingService(repo, channels)
	must(t, err)
	retail, buy := "0.300000", "0.100000"
	pricingInput := billing.AdminPricingInput{Model: "una-fixed-" + user[:8], DisplayName: "隔离固定图片", Provider: "una", Type: billing.TypeImage, Unit: billing.PerImage, UnitPrice: &retail, CostUnitPrice: &buy, CacheHitRatio: "1.0000", Status: billing.PricingActive}
	admission := billing.ManualAdmissionInput{ChannelID: first.ID, UpstreamModel: "sensenova-u1.5-lite", CostRatio: "1.0000", Priority: 100, Weight: 1, MaxContext: 1, APIFormat: "openai", VerificationEvidence: evidence(contract(first, "confirmed"))}
	for _, invalid := range []string{"future", "finite"} {
		c := contract(first, "confirmed")
		future := time.Now().UTC().Add(time.Hour)
		if invalid == "future" {
			c.EffectiveFrom = future
		} else {
			c.EffectiveUntil = &future
		}
		badInput := pricingInput
		badInput.Model += "-" + invalid
		badAdmission := admission
		badAdmission.VerificationEvidence = evidence(c)
		if _, err := service.CreateAndEnable(ctx, billing.PricingActor{UserID: user, Role: "admin", Assurance: "step_up"}, badInput, badAdmission, "拒绝未来或有限期合同", "p2bb-range-"+invalid+"-0001"); !errors.Is(err, billing.ErrValidation) {
			t.Fatalf("%s contract admitted: %v", invalid, err)
		}
	}
	priceActor := billing.PricingActor{UserID: user, Role: "admin", Assurance: "step_up"}
	published, err := service.CreateAndEnable(ctx, priceActor, pricingInput, admission, "隔离统一上架图片", "p2bb-publish-image-0001")
	must(t, err)
	if published.V1Status != billing.V1Enabled {
		t.Fatal("image not enabled")
	}
	changed := pricingInput
	newPrice := "0.400000"
	changed.UnitPrice = &newPrice
	if _, err := service.Update(ctx, priceActor, pricingInput.Model, published.Revision, changed, "验证冻结售价", "p2bb-deny-price-change-0001"); !errors.Is(err, billing.ErrImagePricingFrozen) {
		t.Fatalf("published price mutable: %v", err)
	}
	mappings, err := repo.ListMappingsByModel(ctx, pricingInput.Model)
	must(t, err)
	if len(mappings) != 1 {
		t.Fatal("missing first mapping")
	}
	m1 := mappings[0]
	projection, err := repo.GetMirrorProjection(ctx, m1.ID)
	must(t, err)
	command, err := channelmirror.BuildCommand(projection, ring)
	must(t, err)
	if !command.Enabled || command.ExecutionPricing == nil || command.ExecutionPricing.Mode != "fixed_image" {
		t.Fatal("confirmed fixed image missing native protection")
	}
	for _, invalid := range []string{"future", "finite", "account"} {
		bad := projection
		c := contract(first, "confirmed")
		future := time.Now().UTC().Add(time.Hour)
		switch invalid {
		case "future":
			c.EffectiveFrom = future
		case "finite":
			c.EffectiveUntil = &future
		case "account":
			c.CredentialFingerprint = strings.Repeat("0", 64)
		}
		bad.Mapping.VerificationEvidence = evidence(c)
		disabled, err := channelmirror.BuildCommand(bad, ring)
		must(t, err)
		if disabled.Enabled {
			t.Fatalf("mirror enabled %s contract", invalid)
		}
	}
	badMapping := billing.ChannelMapping{ChannelID: second.ID, Model: pricingInput.Model, ChannelName: second.Name, UpstreamModel: "bad-unconfirmed", Priority: 100, Weight: 1, CostRatio: billing.FullPrice, Status: billing.MappingActive, VerificationEvidence: json.RawMessage(`{}`)}
	if _, err := repo.CreateMapping(ctx, badMapping); !errors.Is(err, billing.ErrValidation) {
		t.Fatalf("generic image mapping bypass: %v", err)
	}
	if _, err := channels.CreateMapping(ctx, actor, second.ID, channeladmin.MappingInput{Model: pricingInput.Model, UpstreamModel: "bad-unconfirmed", Priority: 100, Weight: 1, CostRatio: "1.0000", Status: "active", VerificationEvidence: json.RawMessage(`{}`)}, "直API绕过确认标志", "p2bb-bypass-flag-0001"); !errors.Is(err, billing.ErrValidation) {
		t.Fatalf("image API bypassed confirmation: %v", err)
	}
	m2, err := channels.CreateMapping(ctx, actor, second.ID, channeladmin.MappingInput{RequireOnboardingEvidence: true, ExpectedPricingRevision: published.Revision, RequireConsistentRouting: true, Model: pricingInput.Model, UpstreamModel: admission.UpstreamModel, Priority: 100, Weight: 1, CostRatio: "2.0000", Status: "active", VerificationEvidence: evidence(contract(second, "confirmed"))}, "新增独立Key成本", "p2bb-second-key-mapping-0001")
	must(t, err)
	for id, physical := range map[string]uint64{m1.ID: 7, m2.ID: 8} {
		exec("UPDATE channel_mappings SET newapi_channel_id=? WHERE id=?", physical, id)
	}
	ratioChange := m1
	ratioChange.CostRatio = 15000
	if _, err := repo.UpdateMappingDesired(ctx, ratioChange); !errors.Is(err, billing.ErrImagePricingFrozen) {
		t.Fatalf("mapping cost mutable: %v", err)
	}
	// 以现有价格事务暂停，不等待与本测试无关的 Mirror 网络收敛。
	current, err := repo.GetAdminPricing(ctx, pricingInput.Model)
	must(t, err)
	off := false
	_, err = repo.ApplyPricingMutation(ctx, billing.PricingMutation{Pricing: current.Pricing, ExpectedRevision: current.Revision, Actor: priceActor, Reason: "隔离暂停Serving", IdempotencyKey: "p2bb-pause-serving-0001", RequestHash: strings.Repeat("1", 64), At: time.Now(), Serving: &off})
	var convergence *billing.ServingConvergenceError
	if err != nil && !errors.As(err, &convergence) {
		t.Fatal(err)
	}
	if convergence != nil && convergence.Model != pricingInput.Model {
		t.Fatal("unexpected convergence owner")
	}
	current, err = repo.GetAdminPricing(ctx, pricingInput.Model)
	must(t, err)
	if _, err := service.Update(ctx, priceActor, pricingInput.Model, current.Revision, changed, "暂停后仍冻结", "p2bb-paused-price-change-0001"); !errors.Is(err, billing.ErrImagePricingFrozen) {
		t.Fatalf("paused price mutable: %v", err)
	}
	pendingInput := pricingInput
	pendingInput.Model += "-pending"
	pendingAdmission := admission
	pendingAdmission.VerificationEvidence = evidence(contract(first, "planned"))
	pending, err := service.CreateAndEnable(ctx, priceActor, pendingInput, pendingAdmission, "保存未确认合同", "p2bb-pending-contract-0001")
	must(t, err)
	if pending.V1Status != billing.V1Candidate || pending.Serving {
		t.Fatal("unconfirmed contract published")
	}
	// 模拟事实产生于已落库放行之后；仅等待源日志秒精度自然前进。
	boundary := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	timer := time.NewTimer(time.Until(boundary))
	<-timer.C
	now := time.Now().UTC().Truncate(time.Second)
	rows := []ingest.RawRow{}
	for i, n := range []int64{1, 3, 2, 0} {
		physical := uint64(7)
		if i == 2 {
			physical = 8
		}
		f := &billing.ImageFacts{Version: 1, Operation: "generation", RequestedCount: 4, OutputCount: &n, ObservedItems: &n, State: "complete", Source: "response_data", Submission: "responded"}
		rows = append(rows, ingest.RawRow{ID: fmt.Sprintf("p2bb-%d", i), RequestID: fmt.Sprintf("p2bb-request-%d", i), PublicModel: pricingInput.Model, CreatedAt: now, TokenID: "77", UpstreamModel: admission.UpstreamModel, ChannelID: &physical, RequestPath: "/v1/images/generations", Status: billing.RequestSuccess, ImageFacts: f})
	}
	pendingRow := rows[0]
	pendingRow.ID = "p2bb-pending"
	pendingRow.PublicModel = pendingInput.Model
	rows = append(rows, pendingRow)
	for _, change := range []string{"provider", "base_url", "settings"} {
		modified := input
		modified.Name = first.Name
		switch change {
		case "provider":
			modified.Provider = "changed"
		case "base_url":
			modified.BaseURL = "http://api.example.com/alternate"
			if _, err := p1DiscoveryTester(upstream.URL).Policy.ValidateTarget(modified.BaseURL); err != nil {
				t.Fatalf("invalid identity-freeze fixture target: %v", err)
			}
		case "settings":
			modified.Settings = json.RawMessage(`{"group":"changed"}`)
		}
		if _, err := channels.Update(ctx, actor, first.ID, first.DesiredVersion, modified, "拒绝改历史账户身份", "p2bb-account-"+change+"-0001"); !errors.Is(err, billing.ErrImagePricingFrozen) {
			t.Fatalf("account %s mutable: %v", change, err)
		}
	}
	if _, err := channels.RotateCredential(ctx, actor, first.ID, first.Credential.Version, "changed-key", "拒绝换历史上游Key", "p2bb-deny-rotate-0001"); !errors.Is(err, billing.ErrImagePricingFrozen) {
		t.Fatalf("historical credential mutable: %v", err)
	}
	ingestRepo := ingestmysql.New(db)
	firstSnapshot, err := ingestRepo.ResolveFixedImage(ctx, rows[0])
	must(t, err)
	secondSnapshot, err := ingestRepo.ResolveFixedImage(ctx, rows[2])
	must(t, err)
	early := rows[2]
	early.ID = "p2bb-before-mapping"
	early.RequestID = "p2bb-before-mapping-request"
	early.CreatedAt = secondSnapshot.PublishedAt.Add(-time.Microsecond)
	if !early.CreatedAt.After(firstSnapshot.PublishedAt) {
		t.Fatal("fixture mapping publication order missing")
	}
	rows = append(rows, early)
	for _, state := range []billing.V1Status{billing.V1Unsupported, billing.V1Candidate} {
		status := current.Pricing
		status.V1Status = state
		_, err = repo.UpsertPricing(ctx, status)
		must(t, err)
		_, err = ingestRepo.ResolveFixedImage(ctx, rows[0])
		must(t, err)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].ID < rows[j].ID
		}
		return rows[i].CreatedAt.Before(rows[j].CreatedAt)
	})
	worker, err := ingest.NewService(p2ImageSource{rows}, ingestRepo, ingest.Config{Overlap: time.Second, PageSize: 100, HoldMaxRetry: 1, Now: func() time.Time { return now }})
	must(t, err)
	report, err := worker.RunOnce(ctx)
	must(t, err)
	if report.Inserted != 3 || report.Held != 3 {
		t.Fatalf("report=%+v", report)
	}
	stored, err := repo.ListByUser(ctx, user, 20, nil)
	must(t, err)
	if len(stored) != 3 {
		t.Fatal("bad image facts entered billing")
	}
	wallets, err := wallet.NewService(walletmysql.New(db))
	must(t, err)
	_, err = wallets.CreditIneligible(ctx, wallet.WriteCommand{UserID: user, TransactionNo: "p2bb-seed", Amount: 100000, FundingSource: wallet.FundingSourceOther})
	must(t, err)
	failing, err := billing.NewSettlement(&p2bMarkFailure{RequestLogRepository: repo}, wallets)
	must(t, err)
	if _, err = failing.Settle(ctx, stored[0]); err == nil {
		t.Fatal("missing mark failure")
	}
	settler, err := billing.NewSettlement(repo, wallets)
	must(t, err)
	var wg sync.WaitGroup
	failures := make(chan error, 18)
	for i := 0; i < 6; i++ {
		for _, l := range stored {
			wg.Add(1)
			go func(l billing.RequestLog) { defer wg.Done(); _, e := settler.Settle(ctx, l); failures <- e }(l)
		}
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		must(t, err)
	}
	mappings, err = repo.ListMappingsByModel(ctx, pricingInput.Model)
	must(t, err)
	for _, mapping := range mappings {
		if mapping.ID == m1.ID {
			m1 = mapping
		}
	}
	m1.Priority = 101
	m1.Weight = 2
	m1.Status = billing.MappingDisabled
	_, err = repo.UpdateMappingDesired(ctx, m1)
	must(t, err)
	metadata := pricingInput
	metadata.DisplayName = "仅修改显示名"
	_, err = service.Update(ctx, priceActor, pricingInput.Model, current.Revision, metadata, "维护显示字段", "p2bb-display-maintenance-0001")
	must(t, err)
	report, err = worker.RunOnce(ctx)
	must(t, err)
	if report.Duplicate != 3 || report.Held != 3 {
		t.Fatalf("maintenance changed history: %+v", report)
	}
	var consumed int
	var total, cost string
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*),CAST(SUM(amount) AS CHAR) FROM transactions WHERE type='consume'").Scan(&consumed, &total))
	must(t, db.QueryRowContext(ctx, "SELECT CAST(SUM(upstream_cost) AS CHAR) FROM request_logs").Scan(&cost))
	if consumed != 3 || total != "-1.8000" || cost != "0.800000" {
		t.Fatalf("ledger %d %s procurement%s", consumed, total, cost)
	}
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379"})
	defer client.Close()
	cache := cacheredis.New(client, "p2bb:"+name+":", time.Minute)
	consumer := walletcache.Consumer{Store: walletcache.AuthoritativeStore{Source: cachemysql.New(db), Cache: cache}}
	dispatcher := outbox.Dispatcher{Store: outboxmysql.New(db), Handlers: map[string]outbox.Handler{walletcache.EventTypeBalanceChanged: consumer}, WorkerID: "p2bb-worker"}
	_, err = dispatcher.ProcessOnce(ctx)
	must(t, err)
	cached, err := client.HGetAll(ctx, cache.Key(user)).Result()
	must(t, err)
	if cached["balance"] != "8.2000" {
		t.Fatalf("cache=%+v", cached)
	}
	t.Logf("U2 image fixed snapshot V2: 1/3/2 outputs vs requested4, independent physical channels7/8 ratios1/2, 3 consume -1.8000, upstream0.800000, Redis balance8.2000; candidate/zero unknown held; frozen after pause; maintenance replay stable; db=%s", name)
}
