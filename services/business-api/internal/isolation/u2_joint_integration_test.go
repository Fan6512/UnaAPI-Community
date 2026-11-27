package isolation

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
)

// U2 复用真实批量、准入、Mirror 与账务 owner；不修改已有 P1 断言。
func TestU2UnifiedOnboardingFailoverAndUniqueBilling(t *testing.T) {
	testU2UnifiedOnboardingAndUniqueBilling(t, false)
}

func TestU2NativeWeightedSplitAndUniqueBilling(t *testing.T) {
	testU2UnifiedOnboardingAndUniqueBilling(t, true)
}

func testU2UnifiedOnboardingAndUniqueBilling(t *testing.T, split bool) {
	t.Helper()
	if os.Getenv("UNA_AB_ISOLATED") != "1" {
		t.Skip("requires task-owned Linux MySQL and real forks")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("Linux isolation required")
	}
	const credential = "una-ab-isolated-internal-token-20261021"
	fork8 := os.Getenv("UNA_AB_FORK8_URL")
	if fork8 == "" {
		fork8 = "http://127.0.0.1:3008"
	}
	if !strings.HasPrefix(fork8, "http://127.0.0.1:") {
		t.Fatal("only isolated loopback forks allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	admin, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer admin.Close()
	name := fmt.Sprintf("una_ab_%d", time.Now().UnixNano())
	_, err = admin.ExecContext(ctx, "CREATE DATABASE "+name)
	must(t, err)
	// 保留失败现场；清理由 runner 按确切任务容器完成。
	t.Logf("Business fixture database=%s; fork database=una_ab_fork", name)
	db, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/"+name+"?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer db.Close()
	files, err := filepath.Glob("../../migrations/*.sql")
	must(t, err)
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("migrations missing")
	}
	for _, f := range files {
		raw, e := os.ReadFile(f)
		must(t, e)
		_, e = db.ExecContext(ctx, string(raw))
		if e != nil {
			t.Fatalf("migration %s: %v", f, e)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, e := db.ExecContext(ctx, q, args...); must(t, e) }
	var upstreamCalls atomic.Int32
	var attemptLock sync.Mutex
	var attempts []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			switch r.Header.Get("Authorization") {
			case "Bearer synthetic-upstream-key":
				fmt.Fprint(w, `{"data":[{"id":"ab-upstream"}]}`)
			case "Bearer synthetic-backup-key":
				fmt.Fprint(w, `{"data":[{"id":"ab-upstream"},{"id":"backup-only"}]}`)
			default:
				w.WriteHeader(http.StatusUnauthorized)
			}
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var request map[string]any
		if json.NewDecoder(r.Body).Decode(&request) != nil || request["model"] != "ab-upstream" {
			t.Error("public model was not mapped to configured upstream model")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		{
			name := "primary"
			switch r.Header.Get("Authorization") {
			case "Bearer synthetic-upstream-key":
			case "Bearer synthetic-backup-key":
				name = "backup"
			default:
				t.Error("unexpected synthetic upstream credential")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			attemptLock.Lock()
			attempts = append(attempts, name)
			attemptLock.Unlock()
			if name == "primary" {
				status := http.StatusServiceUnavailable
				w.WriteHeader(status)
				fmt.Fprint(w, `{"error":{"message":"synthetic primary unavailable","type":"p1_fixture","code":"p1_fixture"}}`)
				return
			}
		}
		fmt.Fprint(w, `{"id":"ab-synthetic-completion","object":"chat.completion","created":1,"model":"ab-upstream","choices":[{"index":0,"message":{"role":"assistant","content":"synthetic response"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":1000,"total_tokens":2000}}`)
	}))
	defer upstream.Close()

	repo := billingmysql.New(db)
	actorID, err := billing.NewID()
	must(t, err)
	model := "una-u2-" + actorID[:10]
	exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'admin','active','ready')", actorID, model+"@example.invalid", "synthetic")
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	must(t, err)
	channels, err := channeladmin.NewService(&p1FailSecondChannelOnce{Repository: repo}, ring, p1DiscoveryTester(upstream.URL))
	must(t, err)
	actor := channeladmin.Actor{UserID: actorID, Role: "admin", Assurance: "step_up"}
	channel, backup := p1CreateIndependentBatch(t, ctx, channels, db, repo, ring, actor, model)
	backupPriority, backupWeight := int64(50), int64(1)
	if split {
		backupPriority, backupWeight = 100, 3
	}
	priceService, err := billing.NewAdminPricingService(repo, channels)
	must(t, err)
	in, out, cost, costCache := "14.600000", "29.200000", "1.000000", "1.0000"
	observed := time.Now().UTC().Format(time.RFC3339)
	// 与统一上架 BFF DTO 一致：人工来源、人民币每百万 Token、逐渠道实际成本。
	evidence := func(channelID, cost string, revision uint64) json.RawMessage {
		value := map[string]any{
			"price_source":            map[string]any{"kind": "manual_account", "reference": "isolated synthetic account price", "currency": "CNY", "unit": "per_million_tokens", "channel_id": channelID, "observed_at": observed, "input": cost, "output": cost},
			"compatibility_confirmed": true, "upstream_call_verified": false,
		}
		if revision != 0 {
			value["pricing_revision"] = revision
		}
		raw, err := json.Marshal(value)
		must(t, err)
		return raw
	}
	input := billing.AdminPricingInput{Model: model, DisplayName: model, Provider: "una", Type: billing.TypeText, Unit: billing.PerToken, InputPrice: &in, OutputPrice: &out, CostInputPrice: &cost, CostOutputPrice: &cost, CostCacheHitRatio: &costCache, CacheHitRatio: "1.0000", Status: billing.PricingActive}
	admission := billing.ManualAdmissionInput{RequireConsistentRouting: true, ChannelID: channel.ID, UpstreamModel: "ab-upstream", Priority: 100, Weight: 1, CostRatio: "1.0000", MaxContext: 8192, APIFormat: "openai", SupportsStreaming: true, VerificationEvidence: evidence(channel.ID, cost, 0)}
	priceActor := billing.PricingActor{UserID: actorID, Role: "admin", Assurance: "step_up"}
	const priceKey = "u2-create-enable-price-0001"
	price, err := priceService.CreateAndEnable(ctx, priceActor, input, admission, "隔离统一上架", priceKey)
	must(t, err)
	if price.V1Status != billing.V1Enabled || !price.Serving || price.ConfigurationState != "configured_pending_sync" || price.CallVerificationState != "not_run" {
		t.Fatalf("incorrect configuration receipt: %+v", price)
	}
	// 模拟成功响应丢失，重建服务后仍复用原 body/key。
	restarted, err := billing.NewAdminPricingService(repo, channels)
	must(t, err)
	replayed, err := restarted.CreateAndEnable(ctx, priceActor, input, admission, "隔离统一上架", priceKey)
	must(t, err)
	if replayed.ID != price.ID || replayed.Revision != price.Revision {
		t.Fatal("unknown receipt recovery duplicated model or revision")
	}
	changed := admission
	changed.SupportsJSONMode = true
	if _, err = restarted.CreateAndEnable(ctx, priceActor, input, changed, "隔离统一上架", priceKey); !errors.Is(err, billing.ErrPricingIdempotencyConflict) {
		t.Fatalf("changed frozen receipt accepted: %v", err)
	}
	mappings, err := channels.ListMappings(ctx, channel.ID)
	must(t, err)
	if len(mappings) != 1 {
		t.Fatalf("CreateAndEnable replay created %d mappings", len(mappings))
	}
	mapping := mappings[0]
	var configurationEvidence map[string]any
	must(t, json.Unmarshal(mapping.VerificationEvidence, &configurationEvidence))
	if configurationEvidence["configuration_validated"] != true || configurationEvidence["upstream_call_verified"] != false {
		t.Fatalf("configuration accepted false call verification: %s", mapping.VerificationEvidence)
	}
	backupInput := channeladmin.MappingInput{RequireOnboardingEvidence: true, RequireConsistentRouting: true, ExpectedPricingRevision: price.Revision + 1, Model: model, UpstreamModel: "ab-upstream", Priority: backupPriority, Weight: backupWeight, CostRatio: "2.0000", Status: "active", VerificationEvidence: evidence(backup.ID, "2.000000", price.Revision+1)}
	if _, err = channels.CreateMapping(ctx, actor, backup.ID, backupInput, "隔离复用模型", "u2-stale-backup-mapping"); !errors.Is(err, channeladmin.ErrPricingRevisionConflict) {
		t.Fatalf("stale pricing revision accepted: %v", err)
	}
	var count int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM channel_mappings WHERE model=?", model).Scan(&count))
	if count != 1 {
		t.Fatal("revision conflict persisted mapping")
	}
	backupInput.ExpectedPricingRevision = price.Revision
	backupInput.VerificationEvidence = evidence(backup.ID, "2.000000", price.Revision)
	snapshot := func() string {
		return abSQLSnapshot(t, ctx, db, []string{"SELECT * FROM channel_mappings ORDER BY id", "SELECT * FROM admin_command_receipts ORDER BY id", "SELECT * FROM audit_logs ORDER BY id", "SELECT * FROM outbox_events ORDER BY id"})
	}
	beforeForgery := snapshot()
	forged := backupInput
	forged.VerificationEvidence = evidence(backup.ID, "3.000000", price.Revision)
	if _, err = channels.CreateMapping(ctx, actor, backup.ID, forged, "隔离拒绝伪造成本", "u2-forged-backup-mapping"); !errors.Is(err, channeladmin.ErrValidation) {
		t.Fatalf("forged actual costs accepted: %v", err)
	}
	if snapshot() != beforeForgery {
		t.Fatal("forged costs changed mapping, receipt, audit or outbox")
	}
	backupMapping, err := channels.CreateMapping(ctx, actor, backup.ID, backupInput, "隔离复用模型", "u2-create-backup-mapping")
	must(t, err)
	backupReplay, err := channels.CreateMapping(ctx, actor, backup.ID, backupInput, "隔离复用模型", "u2-create-backup-mapping")
	must(t, err)
	if backupReplay.ID != backupMapping.ID {
		t.Fatal("existing-model receipt duplicated mapping")
	}
	for _, item := range []struct {
		mapping         channeladmin.MappingView
		channelID, cost string
	}{{mapping, channel.ID, "1.000000"}, {backupMapping, backup.ID, "2.000000"}} {
		var persisted map[string]any
		must(t, json.Unmarshal(item.mapping.VerificationEvidence, &persisted))
		source, ok := persisted["price_source"].(map[string]any)
		if !ok || source["kind"] != "manual_account" || source["currency"] != "CNY" || source["unit"] != "per_million_tokens" || source["channel_id"] != item.channelID || source["input"] != item.cost || source["output"] != item.cost || persisted["upstream_call_verified"] != false {
			t.Fatalf("independent cost provenance lost: %s", item.mapping.VerificationEvidence)
		}
	}
	current, err := priceService.Get(ctx, model)
	must(t, err)
	if current.ID != price.ID || current.Revision != price.Revision {
		t.Fatal("existing-model mapping rewrote public RMB pricing")
	}
	// 仅夹具把验证后的公网地址定位至同网络空间，不放宽产品 SSRF。
	exec("UPDATE upstream_channels SET base_url=? WHERE id IN (?,?)", upstream.URL, channel.ID, backup.ID)
	newAdapter, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: fork8, MachineCredential: credential})
	must(t, err)
	handler := channelmirror.Handler{Repository: repo, Adapter: newAdapter, Keyring: ring}
	var channelID, successChannelID uint64
	for i, item := range []channeladmin.MappingView{mapping, backupMapping} {
		payload, err := json.Marshal(channelmirror.Requested{MappingID: item.ID, DesiredVersion: item.DesiredVersion})
		must(t, err)
		event := outbox.Event{AggregateType: "channel_mapping", AggregateID: item.ID, EventType: channelmirror.EventTypeRequested, Payload: payload}
		persisted, err := repo.PrepareMirrorOperation(ctx, item.ID, item.DesiredVersion, ring)
		must(t, err)
		if persisted.Command.ExecutionPricing == nil || persisted.Command.ExecutionPricing.Version != price.Revision {
			t.Fatal("mirror omitted execution pricing revision")
		}
		must(t, handler.Handle(ctx, event))
		must(t, handler.Handle(ctx, event))
		var physical, synced uint64
		var operation string
		must(t, db.QueryRowContext(ctx, "SELECT newapi_channel_id,synced_version,confirmed_mirror_operation_id FROM channel_mappings WHERE id=?", item.ID).Scan(&physical, &synced, &operation))
		if physical == 0 || synced != item.DesiredVersion || operation != persisted.ID {
			t.Fatal("mirror receipt lost version or persisted operation")
		}
		if i == 0 {
			channelID = physical
		} else {
			successChannelID = physical
		}
	}
	if channelID == successChannelID {
		t.Fatal("independent Keys share physical channel")
	}
	forkDB, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/una_ab_fork?parseTime=true")
	must(t, err)
	defer forkDB.Close()
	for id, want := range map[uint64][2]int64{channelID: {100, 1}, successChannelID: {backupPriority, backupWeight}} {
		var priority, weight int64
		must(t, forkDB.QueryRowContext(ctx, "SELECT priority,weight FROM channels WHERE id=?", id).Scan(&priority, &weight))
		if priority != want[0] || weight != want[1] {
			t.Fatalf("native channel=%d priority=%d weight=%d", id, priority, weight)
		}
		var enabled bool
		must(t, forkDB.QueryRowContext(ctx, "SELECT priority,weight,enabled FROM abilities WHERE channel_id=? AND model=?", id, model).Scan(&priority, &weight, &enabled))
		if priority != want[0] || weight != want[1] || !enabled {
			t.Fatalf("native ability channel=%d priority=%d weight=%d enabled=%v", id, priority, weight, enabled)
		}
	}
	// 原生 token owner 仅在专属 fork 数据库建立合成用户；token 通过正式私有合同创建。
	result, err := forkDB.ExecContext(ctx, "INSERT INTO users(username,password,display_name,role,status,quota,`group`,aff_code,setting) VALUES(?,?,?,1,1,10000000,'default',?,'{}')", actorID[:16], "synthetic-password", model, actorID[:12])
	must(t, err)
	owner, err := result.LastInsertId()
	must(t, err)
	tokenAdapter, err := newapi.NewHTTPAdapter(newapi.HTTPAdapterConfig{BaseURL: fork8, MachineCredential: credential, OwnerUserID: int(owner)})
	must(t, err)
	token, err := tokenAdapter.CreateToken(ctx, newapi.CreateTokenCommand{IdempotencyKey: "ab-token-" + actorID, UnaUserID: actorID, Name: "ab-synthetic", Quota: 1000000})
	must(t, err)
	exec("INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES(?,?,0,0,1)", actorID, actorID)
	keyID, _ := billing.NewID()
	exec("INSERT INTO api_keys(id,user_id,name,provision_operation_id,key_hash_secure,key_hash_lookup,hmac_version,newapi_token_id) VALUES(?,?,'synthetic',?,?,?,'v1',?)", keyID, actorID, actorID, "synthetic", strings.Repeat("a", 64), token.ExternalID)
	wallets, err := wallet.NewService(walletmysql.New(db))
	must(t, err)
	_, err = wallets.CreditIneligible(ctx, wallet.WriteCommand{UserID: actorID, TransactionNo: "ab-seed", Amount: 100000, FundingSource: wallet.FundingSourceOther})
	must(t, err)
	raw, _ := json.Marshal(map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": "synthetic"}}, "max_tokens": 1000})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, fork8+"/v1/chat/completions", bytes.NewReader(raw))
	must(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token.RawKey)
	response, err := http.DefaultClient.Do(request)
	must(t, err)
	body, err := io.ReadAll(io.LimitReader(response.Body, 65536))
	response.Body.Close()
	must(t, err)
	if response.StatusCode != 200 {
		t.Fatalf("real fork relay status=%d body=%s", response.StatusCode, body)
	}
	wantCalls := int32(2)
	attemptLock.Lock()
	actualAttempts := strings.Join(attempts, ",")
	attemptLock.Unlock()
	if split {
		// 单次请求证明原生同级权重可用及有界回退，不据此推断统计分流比例。
		if actualAttempts != "backup" && actualAttempts != "primary,backup" {
			t.Fatalf("same-level weighted attempts=%s want=backup or primary,backup", actualAttempts)
		}
		wantCalls = int32(len(strings.Split(actualAttempts, ",")))
	} else {
		if actualAttempts != "primary,backup" {
			t.Fatalf("actual upstream attempts=%s want=primary,backup", actualAttempts)
		}
	}
	if upstreamCalls.Load() != wantCalls {
		t.Fatalf("mock upstream calls=%d want=%d", upstreamCalls.Load(), wantCalls)
	}
	var nativeChannelID uint64
	var nativeRequestID string
	// The relay writes its HTTP response before RecordConsumeLog finishes persisting.
	logContext, cancelLogWait := context.WithTimeout(ctx, 15*time.Second)
	defer cancelLogWait()
	logPoll := time.NewTicker(100 * time.Millisecond)
	defer logPoll.Stop()
	for {
		if err = forkDB.QueryRowContext(logContext, "SELECT COUNT(*) FROM logs WHERE token_id=? AND type=2", token.ExternalID).Scan(&count); err != nil {
			t.Fatalf("read native consume log count for token=%s: %v", token.ExternalID, err)
		}
		if count >= 1 {
			break
		}
		select {
		case <-logContext.Done():
			t.Fatalf("native consume log persistence deadline token=%s count=%d: %v", token.ExternalID, count, logContext.Err())
		case <-logPoll.C:
		}
	}
	if count != 1 {
		t.Fatalf("native successful consume logs=%d want1", count)
	}
	must(t, forkDB.QueryRowContext(ctx, "SELECT channel_id,request_id FROM logs WHERE token_id=? AND type=2", token.ExternalID).Scan(&nativeChannelID, &nativeRequestID))
	if nativeChannelID != successChannelID || nativeRequestID == "" {
		t.Fatalf("successful native log channel=%d want=%d or missing request identity", nativeChannelID, successChannelID)
	}
	source, err := newapi.NewLogHTTPAdapter(newapi.LogHTTPAdapterConfig{BaseURL: fork8, MachineCredential: credential})
	must(t, err)
	importer, err := ingest.NewService(source, ingestmysql.New(db), ingest.Config{Overlap: 5 * time.Minute, PageSize: 100, HoldMaxRetry: 5, Now: func() time.Time { return time.Now().Add(2 * time.Second) }})
	must(t, err)
	deadline := time.Now().Add(15 * time.Second)
	for {
		report, e := importer.RunOnce(ctx)
		must(t, e)
		if report.Inserted == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("real fork log not ingested: %+v", report)
		}
		time.Sleep(100 * time.Millisecond)
	}
	var logID, inputSnapshot, outputSnapshot, charge string
	var prompt, completion int64
	must(t, db.QueryRowContext(ctx, "SELECT newapi_log_id,CAST(input_price_snapshot AS CHAR),CAST(output_price_snapshot AS CHAR),CAST(cost AS CHAR),prompt_tokens,completion_tokens FROM request_logs WHERE user_id=?", actorID).Scan(&logID, &inputSnapshot, &outputSnapshot, &charge, &prompt, &completion))
	if inputSnapshot != "14.600000" || outputSnapshot != "29.200000" || charge != "0.043800" || prompt != 1000 || completion != 1000 {
		t.Fatalf("snapshot/usage mismatch input=%s output=%s cost=%s tokens=%d/%d", inputSnapshot, outputSnapshot, charge, prompt, completion)
	}
	var ingestedChannelID uint64
	var upstreamCost, margin string
	must(t, db.QueryRowContext(ctx, "SELECT channel_id,CAST(upstream_cost AS CHAR),CAST(gross_margin AS CHAR) FROM request_logs WHERE user_id=?", actorID).Scan(&ingestedChannelID, &upstreamCost, &margin))
	wantUpstreamCost, wantMargin := "0.004000", "0.039800"
	if ingestedChannelID != successChannelID || upstreamCost != wantUpstreamCost || margin != wantMargin {
		t.Fatalf("actual success-channel costs channel=%d want=%d upstream=%s want=%s margin=%s want=%s", ingestedChannelID, successChannelID, upstreamCost, wantUpstreamCost, margin, wantMargin)
	}
	settler, err := billing.NewSettlement(interruptedMark{repo}, wallets)
	must(t, err)
	if _, _, err = settler.SettleUnbilled(ctx, 100); err == nil {
		t.Fatal("post-debit interruption not injected")
	}
	settler, err = billing.NewSettlement(repo, wallets)
	must(t, err)
	_, _, err = settler.SettleUnbilled(ctx, 100)
	must(t, err)
	_, err = importer.RunOnce(ctx)
	must(t, err)
	_, _, err = settler.SettleUnbilled(ctx, 100)
	must(t, err)
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE transaction_no=?", "bill:"+logID).Scan(&count))
	if count != 1 {
		t.Fatalf("ledger debit count=%d", count)
	}
	var balance, amount string
	must(t, db.QueryRowContext(ctx, "SELECT CAST(balance AS CHAR) FROM wallets WHERE user_id=?", actorID).Scan(&balance))
	must(t, db.QueryRowContext(ctx, "SELECT CAST(amount AS CHAR) FROM transactions WHERE transaction_no=?", "bill:"+logID).Scan(&amount))
	if balance != "9.9562" {
		t.Fatalf("independent balance= %s want9.9562", balance)
	}
	if amount != "-0.0438" {
		t.Fatalf("debit amount=%s want-0.0438", amount)
	}
	t.Logf("U2 CreateAndEnable receipt recovered; existing-model revision guarded; persisted Mirror replayed; physical channels=2; usage=1000/1000; RMB snapshots=14.6/29.2; cost=0.043800; unique debit=%s balance=%s", amount, balance)
	t.Logf("primary=%d backup=%d actual attempts=%s; split=%v backup_priority=%d backup_weight=%d; native request_id=%s; successful channel=%d; backup cost_ratio=2.0000 upstream_cost=%s; unique debit=%s balance=%s", channelID, successChannelID, actualAttempts, split, backupPriority, backupWeight, nativeRequestID, nativeChannelID, upstreamCost, amount, balance)
	redacted, err := json.Marshal(map[string]any{"model": model, "prompt_tokens": prompt, "completion_tokens": completion, "successful_channel": nativeChannelID, "upstream_cost": upstreamCost, "debit": amount, "balance": balance})
	must(t, err)
	for _, secret := range []string{"synthetic-upstream-key", "synthetic-backup-key", token.RawKey} {
		if strings.Contains(string(redacted), secret) {
			t.Fatal("redacted evidence leaked credential")
		}
	}
	t.Logf("U2_REDACTED_EVIDENCE %s", redacted)
	// 提交后改变价格、状态与缓存口径；冻结的原请求仍恢复原 receipt，不重新写映射。
	costCache = "0.5000"
	out = "40.000000"
	repriced, err := priceService.Update(ctx, priceActor, model, price.Revision, input, "隔离验证已提交恢复", "u2-reprice-after-receipt")
	// 售价先暂停并逐阶段取得真实执行 ACK；在此之前不得假设新 revision 已生效。
	convergence, ok := err.(*billing.ServingConvergenceError)
	if !ok || convergence.Model != model || convergence.Pending != 2 {
		t.Fatalf("expected exact two-mapping convergence receipt, got %T: %v", err, err)
	}
	if repriced.Revision != price.Revision || repriced.ConfigurationState != "pausing" {
		t.Fatalf("price changed before exact pause ACK: %+v", repriced)
	}
	for phase := 0; phase < 3; phase++ {
		var owner string
		must(t, db.QueryRowContext(ctx, `SELECT active_price_operation_id FROM model_pricing WHERE model=?`, model).Scan(&owner))
		targets, err := repo.ListMappingsByModel(ctx, model)
		must(t, err)
		for _, target := range targets {
			payload, err := json.Marshal(channelmirror.Requested{MappingID: target.ID, DesiredVersion: target.DesiredVersion})
			must(t, err)
			must(t, handler.Handle(ctx, outbox.Event{AggregateType: "channel_mapping", AggregateID: target.ID, EventType: channelmirror.EventTypeRequested, Payload: payload}))
		}
		must(t, repo.AdvancePriceSwitch(ctx, owner, model))
	}
	committed, err := priceService.Get(ctx, model)
	must(t, err)
	if committed.Revision != price.Revision+1 || committed.OutputPrice == nil || *committed.OutputPrice != "40.000000" || committed.CostCacheHitRatio == nil || *committed.CostCacheHitRatio != "0.5000" {
		t.Fatalf("controlled repricing did not converge: %+v", committed)
	}
	// 后续目录停用保留原元数据更新合同；验证原准入 receipt 不因当前目录漂移而重写。
	input.Status = billing.PricingDeprecated
	repriced, err = priceService.Update(ctx, priceActor, model, committed.Revision, input, "隔离验证目录漂移恢复", "u2-deprecate-after-controlled-price")
	convergence, ok = err.(*billing.ServingConvergenceError)
	if !ok || convergence.Pending != 2 || repriced.Revision != committed.Revision+1 || repriced.Status != billing.PricingDeprecated {
		t.Fatalf("metadata convergence fixture: view=%+v err=%v", repriced, err)
	}
	persistedPrice, err := priceService.Get(ctx, model)
	must(t, err)
	if persistedPrice.ID != repriced.ID || persistedPrice.Revision != repriced.Revision || persistedPrice.Status != billing.PricingDeprecated || persistedPrice.CostCacheHitRatio == nil || *persistedPrice.CostCacheHitRatio != "0.5000" || persistedPrice.OutputPrice == nil || *persistedPrice.OutputPrice != "40.000000" {
		t.Fatalf("convergence receipt did not describe committed repricing: %+v", persistedPrice)
	}
	var pending int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM channel_mappings WHERE model=? AND COALESCE(synced_version,0)<desired_version", model).Scan(&pending))
	if pending != convergence.Pending {
		t.Fatalf("committed mapping backlog=%d want=%d", pending, convergence.Pending)
	}
	beforeRecovery := snapshot()
	recovered, err := channels.CreateMapping(ctx, actor, backup.ID, backupInput, "隔离复用模型", "u2-create-backup-mapping")
	must(t, err)
	if recovered.ID != backupMapping.ID || recovered.DesiredVersion != backupMapping.DesiredVersion || snapshot() != beforeRecovery {
		t.Fatal("committed receipt recovery revalidated or rewrote later model facts")
	}
	fresh := backupInput
	fresh.ExpectedPricingRevision = repriced.Revision
	fresh.VerificationEvidence = evidence(backup.ID, "2.000000", repriced.Revision)
	if _, err = channels.CreateMapping(ctx, actor, backup.ID, fresh, "隔离拒绝新写入", "u2-deprecated-new-mapping"); !errors.Is(err, channeladmin.ErrValidation) || snapshot() != beforeRecovery {
		t.Fatalf("new onboarding accepted deprecated/discounted model or wrote side effects: %v", err)
	}
	report, err := importer.RunOnce(ctx)
	must(t, err)
	if report.Inserted != 0 || report.Held != 0 {
		t.Fatalf("stored successful usage changed after catalog drift: %+v", report)
	}
	_, _, err = settler.SettleUnbilled(ctx, 100)
	must(t, err)
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE transaction_no=?", "bill:"+logID).Scan(&count))
	must(t, db.QueryRowContext(ctx, "SELECT CAST(balance AS CHAR) FROM wallets WHERE user_id=?", actorID).Scan(&balance))
	if count != 1 || balance != "9.9562" {
		t.Fatalf("catalog drift replay changed original funds: count=%d balance=%s", count, balance)
	}
	t.Log("U2 committed mapping receipt survived actual repricing/deprecation/cache change; fresh invalid writes rejected without side effects")
}
