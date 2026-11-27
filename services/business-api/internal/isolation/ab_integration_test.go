package isolation

import (
	"bytes"
	"context"
	"crypto/sha256"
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

// 仅加入任务自有 MySQL 网络空间执行；两个真实 fork 共用独立 una_ab_fork 库。
func TestABRealForkUsageAndUniqueBilling(t *testing.T) {
	testABRealForkUsageAndUniqueBilling(t, false, false)
}

func TestP1RealForkFailoverAndUniqueBilling(t *testing.T) {
	testABRealForkUsageAndUniqueBilling(t, true, false)
}

func testABRealForkUsageAndUniqueBilling(t *testing.T, multichannel, independentKeys bool) {
	t.Helper()
	if os.Getenv("UNA_AB_ISOLATED") != "1" {
		t.Skip("requires task-owned Linux MySQL and real forks")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("Linux isolation required")
	}
	const credential = "una-ab-isolated-internal-token-20261021"
	fork8, fork7 := os.Getenv("UNA_AB_FORK8_URL"), os.Getenv("UNA_AB_FORK7_URL")
	if fork8 == "" {
		fork8 = "http://127.0.0.1:3008"
	}
	if fork7 == "" {
		fork7 = "http://127.0.0.1:3007"
	}
	if !strings.HasPrefix(fork8, "http://127.0.0.1:") || !strings.HasPrefix(fork7, "http://127.0.0.1:") {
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
	var failHealthy atomic.Bool
	var attemptLock sync.Mutex
	var attempts []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if independentKeys && r.URL.Path == "/v1/models" {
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
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if multichannel {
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
				if independentKeys {
					status = http.StatusUnauthorized
				}
				w.WriteHeader(status)
				fmt.Fprint(w, `{"error":{"message":"synthetic primary unavailable","type":"p1_fixture","code":"p1_fixture"}}`)
				return
			}
		}
		if failHealthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"error":{"message":"synthetic healthy channel unavailable"}}`)
			return
		}
		fmt.Fprint(w, `{"id":"ab-synthetic-completion","object":"chat.completion","created":1,"model":"ab-upstream","choices":[{"index":0,"message":{"role":"assistant","content":"synthetic response"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":1000,"total_tokens":2000}}`)
	}))
	defer upstream.Close()
	repo := billingmysql.New(db)
	actorID, _ := billing.NewID()
	model := "una-ab-" + actorID[:10]
	exec(`INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'admin','active','ready')`, actorID, model+"@example.invalid", "synthetic")
	priceService, err := billing.NewAdminPricingService(repo)
	must(t, err)
	in, out, cost := "14.600000", "29.200000", "1.000000"
	costCache := "0.5000"
	price, err := priceService.Create(ctx, billing.PricingActor{UserID: actorID, Role: "admin", Assurance: "step_up"}, billing.AdminPricingInput{Model: model, DisplayName: model, Provider: "una", Type: billing.TypeText, Unit: billing.PerToken, InputPrice: &in, OutputPrice: &out, CostInputPrice: &cost, CostOutputPrice: &cost, CostCacheHitRatio: &costCache, CacheHitRatio: "1.0000", Status: billing.PricingActive}, "隔离联合验收价格", "ab-create-price-0001")
	must(t, err)
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	must(t, err)
	var channelRepo channeladmin.Repository = repo
	tester := channeladmin.ConnectionTester{}
	if independentKeys {
		channelRepo = &p1FailSecondChannelOnce{Repository: repo}
		tester = p1DiscoveryTester(upstream.URL)
	}
	channels, err := channeladmin.NewService(channelRepo, ring, tester)
	must(t, err)
	actor := channeladmin.Actor{UserID: actorID, Role: "admin", Assurance: "step_up"}
	primaryPriority := 0
	if multichannel {
		primaryPriority = 100
	}
	var channel, batchBackup channeladmin.Channel
	if independentKeys {
		channel, batchBackup = p1CreateIndependentBatch(t, ctx, channels, db, repo, ring, actor, model)
	} else {
		channel, err = channels.Create(ctx, actor, channeladmin.ChannelInput{Name: model, Provider: "una", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), DefaultPriority: primaryPriority, DefaultWeight: 1, Status: "active"}, "synthetic-upstream-key", "隔离联合验收渠道", "ab-create-channel")
		must(t, err)
	}

	// 仅测试夹具将公网校验后的 URL 定位到本网络空间的模拟上游；不改变运行时 SSRF 策略。
	exec("UPDATE upstream_channels SET base_url=? WHERE id=?", upstream.URL, channel.ID)
	exec("UPDATE model_pricing SET v1_status='enabled',serving=TRUE WHERE model=?", model)
	exec("INSERT INTO model_capabilities(id,model,max_context) VALUES(?,?,8192)", price.ID, model)
	mapping, err := channels.CreateMapping(ctx, actor, channel.ID, channeladmin.MappingInput{Model: model, UpstreamModel: "ab-upstream", Priority: int64(primaryPriority), Weight: 1, CostRatio: "1.0000", Status: "active", VerificationEvidence: json.RawMessage(`{"synthetic":true}`)}, "隔离联合验收映射", "ab-create-mapping")
	must(t, err)
	payload, _ := json.Marshal(channelmirror.Requested{MappingID: mapping.ID, DesiredVersion: mapping.DesiredVersion})
	event := outbox.Event{AggregateType: "channel_mapping", AggregateID: mapping.ID, EventType: channelmirror.EventTypeRequested, Payload: payload}
	oldAdapter, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: fork7, MachineCredential: credential})
	must(t, err)
	handler := channelmirror.Handler{Repository: repo, Adapter: oldAdapter, Keyring: ring}
	before, err := repo.PrepareMirrorOperation(ctx, mapping.ID, mapping.DesiredVersion, ring)
	must(t, err)
	// 七补丁严格拒绝未知字段：先以旧合同创建真实渠道，模拟旧请求已提交但确认丢失。
	legacy := before.Command
	legacy.ExecutionPricing = nil
	_, err = oldAdapter.ApplyChannel(ctx, legacy)
	must(t, err)
	if err = handler.Handle(ctx, event); !errors.Is(err, newapi.ErrInvalidRequest) {
		t.Fatalf("seven-patch must reject unknown execution pricing: %v", err)
	}
	var synced sql.NullInt64
	must(t, db.QueryRowContext(ctx, "SELECT synced_version FROM channel_mappings WHERE id=?", mapping.ID).Scan(&synced))
	if synced.Valid {
		t.Fatal("old fork advanced synced version")
	}
	retried, err := repo.PrepareMirrorOperation(ctx, mapping.ID, mapping.DesiredVersion, ring)
	must(t, err)
	if retried.ID != before.ID {
		t.Fatal("retry replaced persisted operation")
	}
	if before.Command.ExecutionPricing == nil {
		t.Fatal("persisted command omitted execution prices")
	}
	newAdapter, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: fork8, MachineCredential: credential})
	must(t, err)
	handler.Adapter = newAdapter
	must(t, handler.Handle(ctx, event))
	must(t, handler.Handle(ctx, event))
	var channelID uint64
	must(t, db.QueryRowContext(ctx, "SELECT newapi_channel_id,synced_version FROM channel_mappings WHERE id=?", mapping.ID).Scan(&channelID, &synced))
	if !synced.Valid || uint64(synced.Int64) != mapping.DesiredVersion {
		t.Fatal("pricing ack not confirmed")
	}
	successChannelID := channelID
	if multichannel {
		backup := batchBackup
		if !independentKeys {
			backup, err = channels.Create(ctx, actor, channeladmin.ChannelInput{Name: model + "-backup", Provider: "una", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), DefaultPriority: 50, DefaultWeight: 1, Status: "active"}, "synthetic-backup-key", "隔离联合验收备用渠道", "p1-create-backup-channel")
			must(t, err)
		}

		exec("UPDATE upstream_channels SET base_url=? WHERE id=?", upstream.URL, backup.ID)
		backupMapping, err := channels.CreateMapping(ctx, actor, backup.ID, channeladmin.MappingInput{ExpectedPricingRevision: price.Revision, Model: model, UpstreamModel: "ab-upstream", Priority: 50, Weight: 1, CostRatio: "2.0000", Status: "active", VerificationEvidence: json.RawMessage(`{"synthetic":true}`)}, "隔离联合验收备用映射", "p1-create-backup-mapping")
		must(t, err)
		backupPayload, err := json.Marshal(channelmirror.Requested{MappingID: backupMapping.ID, DesiredVersion: backupMapping.DesiredVersion})
		must(t, err)
		backupEvent := outbox.Event{AggregateType: "channel_mapping", AggregateID: backupMapping.ID, EventType: channelmirror.EventTypeRequested, Payload: backupPayload}
		must(t, handler.Handle(ctx, backupEvent))
		must(t, handler.Handle(ctx, backupEvent))
		var backupSynced sql.NullInt64
		must(t, db.QueryRowContext(ctx, "SELECT newapi_channel_id,synced_version FROM channel_mappings WHERE id=?", backupMapping.ID).Scan(&successChannelID, &backupSynced))
		if successChannelID == channelID || !backupSynced.Valid || uint64(backupSynced.Int64) != backupMapping.DesiredVersion {
			t.Fatal("backup failed independent physical identity or mirror acknowledgement")
		}
	}
	forkDB, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/una_ab_fork?parseTime=true")
	must(t, err)
	defer forkDB.Close()
	verifyABRealForkEmptySource(t, ctx, db, forkDB, fork8, credential)
	var count int
	must(t, forkDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM channels WHERE name=?", before.Command.ChannelName).Scan(&count))
	if count != 1 {
		t.Fatalf("same operation created %d physical channels", count)
	}
	var ratios string
	must(t, forkDB.QueryRowContext(ctx, "SELECT value FROM options WHERE `key`='ModelRatio'").Scan(&ratios))
	var ratioMap map[string]float64
	must(t, json.Unmarshal([]byte(ratios), &ratioMap))
	if ratioMap[model] != 1 {
		t.Fatalf("execution model ratio=%v want1", ratioMap[model])
	}
	for key, want := range map[string]float64{"CompletionRatio": 2, "CacheRatio": 1} {
		must(t, forkDB.QueryRowContext(ctx, "SELECT value FROM options WHERE `key`=?", key).Scan(&ratios))
		must(t, json.Unmarshal([]byte(ratios), &ratioMap))
		if ratioMap[model] != want {
			t.Fatalf("%s=%v want%v", key, ratioMap[model], want)
		}
	}
	sum := sha256.Sum256([]byte(model))
	must(t, forkDB.QueryRowContext(ctx, "SELECT value FROM options WHERE `key`=?", fmt.Sprintf("UnaExecutionPricing:%x", sum)).Scan(&ratios))
	var acknowledged billing.ExecutionPricing
	must(t, json.Unmarshal([]byte(ratios), &acknowledged))
	if acknowledged != *before.Command.ExecutionPricing || acknowledged.Version != price.Revision || acknowledged.GroupRatio != "1" || acknowledged.QuotaPerUnit != "500000" {
		t.Fatalf("execution price receipt mismatch: %+v", acknowledged)
	}
	var appliedOperation string
	must(t, db.QueryRowContext(ctx, "SELECT confirmed_mirror_operation_id FROM channel_mappings WHERE id=?", mapping.ID).Scan(&appliedOperation))
	if appliedOperation != before.ID {
		t.Fatal("recovery replaced original operation")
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
	safetyCommand := before.Command
	if independentKeys {
		failed, e := http.DefaultClient.Do(request)
		must(t, e)
		_, e = io.Copy(io.Discard, failed.Body)
		failed.Body.Close()
		must(t, e)
		if failed.StatusCode != http.StatusUnauthorized {
			t.Fatalf("bad Key status=%d want401", failed.StatusCode)
		}
		p1AwaitNativeChannelStatus(t, ctx, forkDB, channelID, 3)
		var healthyStatus int
		must(t, forkDB.QueryRowContext(ctx, "SELECT status FROM channels WHERE id=?", successChannelID).Scan(&healthyStatus))
		if healthyStatus != 1 {
			t.Fatal("bad Key disabled healthy physical channel")
		}
		// A newer unchanged-credential Mirror must not undo native automatic isolation.
		changed, e := channels.UpdateMapping(ctx, actor, channel.ID, mapping.ID, mapping.DesiredVersion, channeladmin.MappingInput{Model: model, UpstreamModel: "ab-upstream", Priority: 100, Weight: 1, CostRatio: "1.0000", Status: "active"}, "isolated newer mirror", "p1c-newer-mirror-0001")
		must(t, e)
		changedPayload, e := json.Marshal(channelmirror.Requested{MappingID: changed.ID, DesiredVersion: changed.DesiredVersion})
		must(t, e)
		latestOperation, e := repo.PrepareMirrorOperation(ctx, changed.ID, changed.DesiredVersion, ring)
		must(t, e)
		if latestOperation.Command.ExecutionPricing == nil {
			t.Fatal("newer pending Mirror omitted execution pricing")
		}
		safetyCommand = latestOperation.Command
		must(t, handler.Handle(ctx, outbox.Event{AggregateType: "channel_mapping", AggregateID: changed.ID, EventType: channelmirror.EventTypeRequested, Payload: changedPayload}))
		p1AwaitNativeChannelStatus(t, ctx, forkDB, channelID, 3)
		var failedLogs int
		must(t, forkDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM logs WHERE token_id=? AND type=2", token.ExternalID).Scan(&failedLogs))
		if failedLogs != 0 {
			t.Fatal("bad Key created successful consume fact")
		}
		request, err = http.NewRequestWithContext(ctx, http.MethodPost, fork8+"/v1/chat/completions", bytes.NewReader(raw))
		must(t, err)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token.RawKey)
	}
	response, err := http.DefaultClient.Do(request)
	must(t, err)
	body, err := io.ReadAll(io.LimitReader(response.Body, 65536))
	response.Body.Close()
	must(t, err)
	if response.StatusCode != 200 {
		t.Fatalf("real fork relay status=%d body=%s", response.StatusCode, body)
	}
	wantCalls := int32(1)
	if multichannel {
		wantCalls = 2
		attemptLock.Lock()
		actualAttempts := strings.Join(attempts, ",")
		attemptLock.Unlock()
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
	wantUpstreamCost, wantMargin := "0.002000", "0.041800"
	if multichannel {
		wantUpstreamCost, wantMargin = "0.004000", "0.039800"
	}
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
	t.Logf("real fork7 missing-ack rejected; same persisted primary operation recovered by current fork; physical channels=%d; usage=1000/1000; RMB snapshots=14.6/29.2; cost=0.043800; unique debit=%s balance=%s", wantCalls, amount, balance)
	if multichannel {
		t.Logf("primary=%d backup=%d actual attempts=primary,backup; native request_id=%s; successful channel=%d; backup cost_ratio=2.0000 upstream_cost=%s; unique debit=%s balance=%s", channelID, successChannelID, nativeRequestID, nativeChannelID, upstreamCost, amount, balance)
	}
	if independentKeys {
		failHealthy.Store(true)
		failureRequest, e := http.NewRequestWithContext(ctx, http.MethodPost, fork8+"/v1/chat/completions", bytes.NewReader(raw))
		must(t, e)
		failureRequest.Header.Set("Content-Type", "application/json")
		failureRequest.Header.Set("Authorization", "Bearer "+token.RawKey)
		failureResponse, e := http.DefaultClient.Do(failureRequest)
		must(t, e)
		_, e = io.Copy(io.Discard, failureResponse.Body)
		failureResponse.Body.Close()
		must(t, e)
		if failureResponse.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("all available Keys fail status=%d", failureResponse.StatusCode)
		}
		attemptLock.Lock()
		actual := strings.Join(attempts, ",")
		attemptLock.Unlock()
		if actual != "primary,backup,backup,backup" {
			t.Fatalf("bounded Key attempts=%s", actual)
		}
		_, e = importer.RunOnce(ctx)
		must(t, e)
		_, _, e = settler.SettleUnbilled(ctx, 100)
		must(t, e)
		must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE transaction_no=?", "bill:"+logID).Scan(&count))
		must(t, db.QueryRowContext(ctx, "SELECT CAST(balance AS CHAR) FROM wallets WHERE user_id=?", actorID).Scan(&balance))
		if count != 1 || balance != "9.9562" {
			t.Fatalf("failed Key requests changed funds count=%d balance=%s", count, balance)
		}
		must(t, forkDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM logs WHERE token_id=? AND type=2", token.ExternalID).Scan(&count))
		if count != 1 {
			t.Fatalf("failed Keys created extra successful logs=%d", count)
		}
		t.Log("independent batch Keys: bad401 no same-request replay; native auto-disable survives newer Mirror; next request healthy; all available fail bounded to two attempts; one consume and one debit remain")
	}
	verifyABRealForkSafety(t, ctx, db, forkDB, newAdapter, source, safetyCommand, channelID, token.ExternalID)
}
