package isolation

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

type p22Fixture struct {
	ctx       context.Context
	db        *sql.DB
	repo      *billingmysql.Repository
	prices    *billing.AdminPricingService
	actor     billing.PricingActor
	channel   channeladmin.Channel
	input     billing.AdminPricingInput
	published billing.AdminPricingView
}

func newP22Fixture(t *testing.T) p22Fixture {
	return newP22FixturePrice(t, "0.300000", nil)
}

func newP22FixturePrice(t *testing.T, retail string, policy *billing.SalesPolicy) p22Fixture {
	return newP22FixtureTarget(t, retail, policy, "")
}

func newP22FixtureTarget(t *testing.T, retail string, policy *billing.SalesPolicy, target string, publicModel ...string) p22Fixture {
	return newP22FixtureWithProfile(t, retail, policy, target, "", publicModel...)
}

// profile selects the fixed image adapter under test; empty keeps the legacy
// mapping path without declared image capabilities.
func newP22FixtureWithProfile(t *testing.T, retail string, policy *billing.SalesPolicy, target, profile string, publicModel ...string) p22Fixture {
	chat := profile == "openai_chat_images"
	t.Helper()
	if os.Getenv("UNA_AB_ISOLATED") != "1" {
		t.Skip("task-owned Linux MySQL required")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("Linux required")
	}
	timeout := 90 * time.Second
	if target != "" {
		timeout = 3 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	admin, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("una_p22_%d", time.Now().UnixNano())
	_, err = admin.ExecContext(ctx, "CREATE DATABASE "+name)
	must(t, err)
	db, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/"+name+"?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	t.Cleanup(func() { _ = db.Close() })
	files, err := filepath.Glob("../../migrations/*.sql")
	must(t, err)
	sort.Strings(files)
	for _, file := range files {
		raw, e := os.ReadFile(file)
		must(t, e)
		_, e = db.ExecContext(ctx, string(raw))
		must(t, e)
	}
	user, err := billing.NewID()
	must(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,'synthetic','admin','active','ready')", user, user+"@example.invalid")
	must(t, err)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"sensenova-u1.5-lite"}]}`)
	}))
	t.Cleanup(upstream.Close)
	repo := billingmysql.New(db)
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	must(t, err)
	tester := p1DiscoveryTester(upstream.URL)
	baseURL := "http://api.example.com"
	if target != "" {
		baseURL = target
		tester = p1DiscoveryTester(target + ":80")
		tester.Policy.AllowedHosts = []string{"127.0.0.1"}
	}
	channels, err := channeladmin.NewService(repo, ring, tester)
	must(t, err)
	channel, err := channels.Create(ctx, channeladmin.Actor{UserID: user, Role: "admin", Assurance: "step_up"}, channeladmin.ChannelInput{Name: "p22-image", Provider: "una", AdapterType: "openai-compatible", BaseURL: baseURL, Settings: json.RawMessage(`{"group":"default"}`), DefaultPriority: 100, DefaultWeight: 1, Status: "active"}, "isolated-p22-key", "隔离动态定价账号", "p22-channel-create-0001")
	must(t, err)
	prices, err := billing.NewAdminPricingService(repo, channels)
	must(t, err)
	actor := billing.PricingActor{UserID: user, Role: "admin", Assurance: "step_up"}
	buy := "0.100000"
	input := billing.AdminPricingInput{Model: "una-p22-" + user[:8], DisplayName: "隔离图片", Provider: "una", Type: billing.TypeImage, Unit: billing.PerImage, UnitPrice: &retail, CostUnitPrice: &buy, CacheHitRatio: "1.0000", Status: billing.PricingActive, SalesPolicy: policy}
	if len(publicModel) > 0 {
		input.Model = publicModel[0]
	}
	contract := billing.FixedImageContract{Version: 1, State: "confirmed", Scope: "isolated_mock", Supplier: "una", BaseURL: channel.BaseURL, UpstreamModel: "sensenova-u1.5-lite", ChannelID: channel.ID, CredentialFingerprint: channel.Credential.SecretFingerprint, Currency: "CNY", Unit: billing.PerImage, Operation: "generation", Size: "NOT_APPLICABLE", AllAllowedSizesConfirmed: true, PriceSource: "synthetic procurement fixture", RulesSource: "synthetic output rule", ContractVersion: "mock-v1", EffectiveFrom: time.Now().UTC().Add(-time.Hour), SuccessRule: "final_output", ZeroOutputRule: "hold", FailureRule: "hold", TimeoutRule: "hold", PartialRule: "hold", InputImageRule: "NOT_APPLICABLE"}
	if os.Getenv("IMG77_COMMERCIAL_E2E") == "1" {
		contract.Scope, contract.ContractVersion = "real", "img002-synthetic-real-v1"
		contract.UpstreamModel = input.Model
	}
	declaration := map[string]any{}
	if profile != "" {
		upstream, contractVersion := "synthetic-"+profile+"-upstream", "img002-"+profile+"-fixture-v1"
		if chat {
			upstream, contractVersion = "synthetic-chat-image-upstream", "img002-chat-fixture-v1"
		}
		contract.Scope, contract.State, contract.ContractVersion = "real", "planned", contractVersion
		contract.UpstreamModel = upstream
		contract.EffectiveFrom = contract.EffectiveFrom.Truncate(time.Second)
		capabilities, err := json.Marshal(map[string]any{
			"version": 1, "operation": "generation", "request_profile": profile,
			"size_mode": "provider_default", "default_size": nil, "allowed_sizes": []string{},
			"custom_size": nil, "max_n": 1, "streaming": false, "quality_values": []string{},
			"style_values": []string{}, "output_formats": []string{}, "supports_watermark": false,
			"rules_source": "", "confirmed": false,
		})
		must(t, err)
		declaration["image_capabilities"] = json.RawMessage(capabilities)
	}
	declaration["image_contract"] = contract
	evidence, err := json.Marshal(declaration)
	must(t, err)
	published, err := prices.CreateAndEnable(ctx, actor, input, billing.ManualAdmissionInput{ChannelID: channel.ID, UpstreamModel: contract.UpstreamModel, CostRatio: "1.0000", Priority: 100, Weight: 1, MaxContext: 1, APIFormat: "openai", VerificationEvidence: evidence}, "隔离确认图片合同", "p22-publish-image-0001")
	if err != nil {
		t.Fatalf("create image candidate (%s): %v", profile, err)
	}
	if profile != "" {
		mappings, err := repo.ListMappingsByModel(ctx, input.Model)
		must(t, err)
		if len(mappings) != 1 || published.Serving || published.V1Status != billing.V1Candidate || mappings[0].ImageProtocolRunnable() {
			t.Fatal("unconfirmed image mapping became runnable")
		}
		mapping := mappings[0]
		confirmed, err := channels.ConfirmImage(ctx, channeladmin.Actor{UserID: user, Role: "admin", Assurance: "step_up"}, mapping.ID, channeladmin.ImageConfirmation{
			Model: input.Model, ChannelID: channel.ID, ExpectedVersion: mapping.DesiredVersion, ExpectedPricingRevision: published.Revision,
			ExpectedChannelVersion: channel.DesiredVersion, ExpectedCredentialVersion: channel.Credential.Version,
			ProcurementPrice: buy, PriceSource: contract.PriceSource, RulesSource: contract.RulesSource, CapabilitySource: "synthetic " + profile + " response",
			ContractVersion: contract.ContractVersion, EffectiveFrom: contract.EffectiveFrom, AllAllowedSizesConfirmed: true, Reason: "isolated " + profile + " contract",
		}, "img002-profile-confirm-"+profile)
		must(t, err)
		if confirmed.Serving == nil || *confirmed.Serving {
			t.Fatal("confirmation enabled Serving before mirror acknowledgement")
		}
		published, err = prices.Get(ctx, input.Model)
		must(t, err)
	}
	t.Logf("task-owned retained database=%s", name)
	return p22Fixture{ctx: ctx, db: db, repo: repo, prices: prices, actor: actor, channel: channel, input: input, published: published}
}

func TestP22ImageV3UsesHistoricalDiscountedUnitAndActualQuantity(t *testing.T) {
	p22ImageV3Historical(t, false)
}

func TestP22TypedImageHoldRestoresOriginalRevisionAfterR2R3(t *testing.T) {
	p22ImageV3Historical(t, true)
}

func p22ImageV3Historical(t *testing.T, restore bool) {
	p22ImageV3Scenario(t, restore, "")
}

func TestP22ImageV3RequiresAcceptedTimeValidSupplierContractAndMockGate(t *testing.T) {
	for _, mode := range []string{"before_effective_from", "at_effective_until", "mock_outside_isolation"} {
		t.Run(mode, func(t *testing.T) { p22ImageV3Scenario(t, false, mode) })
	}
}

func p22ImageV3Scenario(t *testing.T, restore bool, contractMode string) {
	t.Helper()
	accepted := time.Now().UTC().Add(3 * time.Second)
	local := accepted.In(time.FixedZone("fixture-shanghai", 8*60*60))
	f := newP22FixturePrice(t, "0.000003", &billing.SalesPolicy{Timezone: "Asia/Shanghai", Start: local.Format("15:04"), End: local.Add(time.Hour).Format("15:04"), Multiplier: "0.5000"})
	mappings, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
	must(t, err)
	m := mappings[0]
	_, err = f.db.ExecContext(f.ctx, "UPDATE channel_mappings SET newapi_channel_id=7 WHERE id=?", m.ID)
	must(t, err)
	physical, count := uint64(7), int64(3)
	now := accepted.Add(time.Second).Truncate(time.Second)
	row := ingest.RawRow{ID: "p22-v3-image", CreatedAt: now, TokenID: "77", UpstreamModel: "sensenova-u1.5-lite", PublicModel: f.input.Model, RequestID: "p22-v3-image-request", RequestPath: "/v1/images/generations", ChannelID: &physical, Status: billing.RequestSuccess, IdentityRequired: true, ImageFacts: &billing.ImageFacts{Version: 1, Operation: "generation", RequestedCount: 4, OutputCount: &count, ObservedItems: &count, Source: "response_data", State: "complete", Submission: "responded"}}
	fixed, err := ingestmysql.New(f.db).ResolveFixedImage(f.ctx, row)
	must(t, err)
	switch contractMode {
	case "before_effective_from":
		fixed.Contract.EffectiveFrom = accepted.Add(time.Hour)
	case "at_effective_until":
		fixed.Contract.EffectiveUntil = &accepted
	}
	op, err := billing.NewID()
	must(t, err)
	snapshot := billing.MirrorExecutionSnapshot{Version: 1, GateOperationID: f.published.ID, Pricing: f.published, MappingID: m.ID, MappingVersion: m.DesiredVersion, UpstreamModel: m.UpstreamModel, CostRatio: "1.0000", GateGeneration: 1, Accepting: true, FixedImage: &fixed}
	raw, err := json.Marshal(snapshot)
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "INSERT INTO channel_mirror_operations(id,channel_id,mapping_id,mapping_version,channel_version,request_fingerprint,request_envelope,status,remote_channel_id,confirmed_at,execution_snapshot) VALUES(?,?,?,?,?,REPEAT('1',64),'{}','applied',7,UTC_TIMESTAMP(6),?)", op, f.channel.ID, m.ID, m.DesiredVersion, f.channel.DesiredVersion, raw)
	must(t, err)
	row.RequestPriceIdentity = &billing.RequestPriceIdentity{Version: 1, RequestID: row.RequestID, AcceptedAt: accepted, PublicModel: f.input.Model, PricingID: f.published.ID, PricingRevision: f.published.Revision, AcceptanceOperationID: f.published.ID, GateGeneration: 1}
	row.ExecutionIdentity = &billing.ExecutionIdentity{OperationID: op, MappingID: m.ID, MappingVersion: m.DesiredVersion}
	if restore {
		op, err = billing.NewID()
		must(t, err)
		snapshot.MappingVersion++
		snapshot.FixedImage.MappingVersion = snapshot.MappingVersion
		pending, err := json.Marshal(snapshot)
		must(t, err)
		_, err = f.db.ExecContext(f.ctx, `INSERT INTO channel_mirror_operations(id,channel_id,mapping_id,mapping_version,channel_version,request_fingerprint,request_envelope,status,execution_snapshot) VALUES(?,?,?,?,?,REPEAT('2',64),'{}','pending',?)`, op, f.channel.ID, m.ID, snapshot.MappingVersion, f.channel.DesiredVersion, pending)
		must(t, err)
		row.ExecutionIdentity = &billing.ExecutionIdentity{OperationID: op, MappingID: m.ID, MappingVersion: snapshot.MappingVersion}
	}
	key, err := billing.NewID()
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id) VALUES(?,?,'synthetic',?,'77')", key, f.actor.UserID, key)
	must(t, err)
	worker, err := ingest.NewService(p2ImageSource{[]ingest.RawRow{row}}, ingestmysql.New(f.db), ingest.Config{Overlap: time.Second, PageSize: 100, HoldMaxRetry: 1, Now: func() time.Time { return now }})
	must(t, err)
	if contractMode == "mock_outside_isolation" {
		t.Setenv("UNA_AB_ISOLATED", "0")
	}
	report, err := worker.RunOnce(f.ctx)
	must(t, err)
	if contractMode != "" {
		if report.Inserted != 0 || report.Held != 1 {
			t.Fatalf("unproven supplier contract eligibility must Hold (%s): %+v", contractMode, report)
		}
		return
	}
	if restore {
		if report.Inserted != 0 || report.Held != 1 {
			t.Fatalf("typed image must await its exact operation: %+v", report)
		}
		var reason, required, acceptance, execution, facts string
		must(t, f.db.QueryRowContext(f.ctx, `SELECT reason_code,JSON_UNQUOTE(JSON_EXTRACT(redacted_payload,'$.identity_required')),JSON_TYPE(JSON_EXTRACT(redacted_payload,'$.request_price_identity')),JSON_TYPE(JSON_EXTRACT(redacted_payload,'$.execution_identity')),JSON_TYPE(JSON_EXTRACT(redacted_payload,'$.image_facts')) FROM billing_ingest_hold WHERE newapi_log_id=?`, row.ID).Scan(&reason, &required, &acceptance, &execution, &facts))
		t.Logf("typed image stored reason=%s required=%s accepted=%s execution=%s facts=%s", reason, required, acceptance, execution, facts)
		if reason != string(ingest.HoldPricingMissing) {
			t.Fatalf("trusted typed image missing applied execution must retain pricing_missing retry qualification: %s", reason)
		}
		for revision := uint64(2); revision <= 3; revision++ {
			later := f.published
			later.Revision = revision
			next := fmt.Sprintf("%d.000000", revision)
			later.UnitPrice = &next
			snapshot, err := json.Marshal(later)
			must(t, err)
			id, err := billing.NewID()
			must(t, err)
			_, err = f.db.ExecContext(f.ctx, `INSERT INTO model_pricing_revisions(id,model,revision,snapshot,reason) VALUES(?,?,?,?,?)`, id, f.input.Model, revision, snapshot, "隔离后续历史价格")
			must(t, err)
			_, err = f.db.ExecContext(f.ctx, `UPDATE model_pricing SET revision=?,unit_price=? WHERE model=?`, revision, next, f.input.Model)
			must(t, err)
		}
		_, err = f.db.ExecContext(f.ctx, `UPDATE channel_mirror_operations SET status='applied',remote_channel_id=7,confirmed_at=? WHERE id=?`, now.Add(time.Hour), op)
		must(t, err)
		now = now.Add(4 * time.Hour)
		candidates, err := ingestmysql.New(f.db).ListRetryableHolds(f.ctx, now, 100)
		must(t, err)
		t.Logf("typed image due retry candidates=%d", len(candidates))
		resolved, deferred, err := worker.RetryHeld(f.ctx, 100)
		must(t, err)
		if resolved != 1 || deferred != 0 {
			t.Fatalf("typed V3 image must restore original R1 after R2/R3 and delayed exact confirmation: resolved=%d deferred=%d", resolved, deferred)
		}
		report, err = worker.RunOnce(f.ctx)
		must(t, err)
		if report.Duplicate != 1 || report.Inserted != 0 || report.Held != 0 {
			t.Fatalf("restored original image replay: %+v", report)
		}
	} else {
		if report.Inserted != 1 || report.Held != 0 {
			t.Fatalf("trusted V3 historical image should settle actual3 of requested4: %+v", report)
		}
	}
	stored, err := f.repo.GetAdminRequest(f.ctx, row.ID)
	must(t, err)
	if stored.Cost != 6 || stored.UpstreamCost == nil || *stored.UpstreamCost != 300000 || stored.ImageCount == nil || *stored.ImageCount != 3 || stored.UnitPriceSnapshot == nil || *stored.UnitPriceSnapshot != 2 || stored.RequestPriceSnapshot == nil || stored.ImageBillingSnapshot == nil || stored.ImageBillingSnapshot.Version != 3 {
		t.Fatalf("image V3 unit rounding/cost/facts snapshot incorrect: %+v", stored)
	}
}

func TestP22ImageAdmissionRequiresExplicitServing(t *testing.T) {
	f := newP22Fixture(t)
	current, err := f.repo.GetAdminPricing(f.ctx, f.input.Model)
	must(t, err)
	if current.Pricing.V1Status != billing.V1Enabled || current.Pricing.Serving || f.published.Serving {
		t.Fatalf("confirmed image must remain Serving=false until explicit SetServing(true): stored=%t response=%t admission=%s", current.Pricing.Serving, f.published.Serving, current.Pricing.V1Status)
	}
}

func TestP22PublishedPausedImageCanReviseSellingPrice(t *testing.T) {
	f := newP22Fixture(t)
	// 独立隔离准入默认值缺陷；本例只验证已暂停模型的永久售价冻结。
	_, err := f.db.ExecContext(f.ctx, "UPDATE model_pricing SET serving=FALSE WHERE model=?", f.input.Model)
	must(t, err)
	current, err := f.repo.GetAdminPricing(f.ctx, f.input.Model)
	must(t, err)
	changed := f.input
	next := "0.400000"
	changed.UnitPrice = &next
	revised, err := f.prices.Update(f.ctx, f.actor, f.input.Model, current.Revision, changed, "隔离修改已暂停图片售价", "p22-revise-image-price-0001")
	if err != nil {
		t.Fatalf("published paused image selling price must create a revision, got %v", err)
	}
	if revised.Revision != current.Revision+1 || revised.Serving || revised.UnitPrice == nil || *revised.UnitPrice != next || revised.CostUnitPrice == nil || *revised.CostUnitPrice != *f.input.CostUnitPrice {
		t.Fatalf("incorrect image selling revision: %+v", revised)
	}
	history, err := f.prices.Revisions(f.ctx, f.input.Model, 10)
	must(t, err)
	if len(history) < 2 {
		t.Fatal("selling revision removed prior history")
	}
}

func TestP22OpenImagePriceChangeWaitsForExactPauseBeforeRevision(t *testing.T) {
	p22OpenImagePriceSwitch(t, false)
}

func TestP22ControlledPriceSwitchRequiresExactEachPhase(t *testing.T) {
	p22OpenImagePriceSwitch(t, true)
}

func TestP22DirectPricingWritersCannotBypassActiveSwitch(t *testing.T) {
	for _, writer := range []string{"upsert", "mutation"} {
		t.Run(writer, func(t *testing.T) {
			f := p22OpenImagePriceSwitch(t, false)
			current, err := f.repo.GetAdminPricing(f.ctx, f.input.Model)
			must(t, err)
			changed := current.Pricing
			next := billing.Price(500000)
			changed.UnitPrice = &next
			if writer == "upsert" {
				_, err = f.repo.UpsertPricing(f.ctx, changed)
			} else {
				_, err = f.repo.ApplyPricingMutation(f.ctx, billing.PricingMutation{Pricing: changed, ExpectedRevision: current.Revision, Actor: f.actor, Reason: "拒绝低层绕过暂停", IdempotencyKey: "p22-bypass-mutation-0001", RequestHash: strings.Repeat("1", 64), At: time.Now().UTC()})
			}
			if !errors.Is(err, billing.ErrStateTransition) && !errors.Is(err, billing.ErrPricingRevisionConflict) {
				t.Fatalf("%s bypassed active controlled switch: %v", writer, err)
			}
		})
	}
}

func p22OpenImagePriceSwitch(t *testing.T, advance bool) p22Fixture {
	t.Helper()
	f := newP22Fixture(t)
	mappings, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
	must(t, err)
	m := mappings[0]
	_, err = f.db.ExecContext(f.ctx, "UPDATE model_pricing SET serving=TRUE WHERE model=?", f.input.Model)
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "UPDATE channel_mappings SET newapi_channel_id=7,synced_version=desired_version WHERE id=?", m.ID)
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "UPDATE channel_mirror_state SET remote_channel_id=7 WHERE channel_id=?", f.channel.ID)
	must(t, err)
	changed := f.input
	newPrice := "0.400000"
	changed.UnitPrice = &newPrice
	_, err = f.prices.Update(f.ctx, f.actor, f.input.Model, f.published.Revision, changed, "隔离受控图片改价", "p22-controlled-price-change-0001")
	var pending *billing.ServingConvergenceError
	if err != nil && !errors.As(err, &pending) {
		t.Fatal(err)
	}
	current, err := f.repo.GetAdminPricing(f.ctx, f.input.Model)
	must(t, err)
	if current.Revision != f.published.Revision || current.Pricing.UnitPrice == nil || current.Pricing.UnitPrice.String() != *f.input.UnitPrice || !current.Pricing.Serving {
		t.Fatalf("price changed before exact execution-side pause, or product Serving intent was overwritten: %+v", current)
	}
	var operation sql.NullString
	must(t, f.db.QueryRowContext(f.ctx, "SELECT active_price_operation_id FROM model_pricing WHERE model=?", f.input.Model).Scan(&operation))
	if !operation.Valid {
		t.Fatal("controlled price switch lacks persistent model operation owner")
	}
	var contextJSON []byte
	must(t, f.db.QueryRowContext(f.ctx, "SELECT operation_context FROM admin_command_receipts WHERE id=?", operation.String).Scan(&contextJSON))
	var state map[string]any
	must(t, json.Unmarshal(contextJSON, &state))
	if state["phase"] != "pausing" {
		t.Fatalf("switch must preserve pausing phase until exact applied evidence: %s", contextJSON)
	}
	if !advance {
		return f
	}
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	must(t, err)
	currentMappings, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
	must(t, err)
	pause, err := f.repo.PrepareMirrorOperation(f.ctx, m.ID, currentMappings[0].DesiredVersion, ring)
	must(t, err)
	if pause.Command.Enabled || pause.Command.ExecutionPricing == nil {
		t.Fatal("pause operation must close execution and carry old price identity before any new revision")
	}
	progress, ok := any(f.repo).(interface {
		AdvancePriceSwitch(context.Context, string, string) error
	})
	if !ok {
		t.Fatal("persistent price switch cannot resume exact applied phases")
	}
	if err := progress.AdvancePriceSwitch(f.ctx, operation.String, f.input.Model); err == nil {
		t.Fatal("unconfirmed pause advanced price revision")
	}
	must(t, f.repo.ConfirmMirrorOperation(f.ctx, pause, 7))
	must(t, progress.AdvancePriceSwitch(f.ctx, operation.String, f.input.Model))
	for _, phase := range []string{"configuring", "resuming"} {
		must(t, f.db.QueryRowContext(f.ctx, "SELECT operation_context FROM admin_command_receipts WHERE id=?", operation.String).Scan(&contextJSON))
		must(t, json.Unmarshal(contextJSON, &state))
		if state["phase"] != phase {
			t.Fatalf("expected phase %s: %s", phase, contextJSON)
		}
		mappings, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
		must(t, err)
		op, err := f.repo.PrepareMirrorOperation(f.ctx, m.ID, mappings[0].DesiredVersion, ring)
		must(t, err)
		if op.Command.Enabled != (phase == "resuming") {
			t.Fatalf("phase %s has wrong execution acceptance", phase)
		}
		if err := progress.AdvancePriceSwitch(f.ctx, operation.String, f.input.Model); err == nil {
			t.Fatalf("phase %s advanced without exact confirmation", phase)
		}
		must(t, f.repo.ConfirmMirrorOperation(f.ctx, op, 7))
		must(t, progress.AdvancePriceSwitch(f.ctx, operation.String, f.input.Model))
	}
	final, err := f.repo.GetAdminPricing(f.ctx, f.input.Model)
	must(t, err)
	if final.Revision != f.published.Revision+1 || !final.Pricing.Serving || final.Pricing.UnitPrice.String() != newPrice {
		t.Fatalf("controlled switch must revise once and preserve product Serving: %+v", final)
	}
	must(t, f.db.QueryRowContext(f.ctx, "SELECT active_price_operation_id FROM model_pricing WHERE model=?", f.input.Model).Scan(&operation))
	if operation.Valid {
		t.Fatal("completed switch retained active model owner")
	}
	return f
}

func TestP22SameAccountCredentialRotationPreservesImageContract(t *testing.T) {
	f := newP22Fixture(t)
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	must(t, err)
	channels, err := channeladmin.NewService(f.repo, ring, p1DiscoveryTester("http://127.0.0.1:1"))
	must(t, err)
	rotated, err := channels.RotateCredential(f.ctx, channeladmin.Actor{UserID: f.actor.UserID, Role: "admin", Assurance: "step_up"}, f.channel.ID, f.channel.Credential.Version, "isolated-new-same-account-key", "同账号正常轮换Key", "p22-same-account-rotation-0001")
	if err != nil {
		t.Fatalf("same-account rotation must not be rejected by image sales pricing: %v", err)
	}
	if rotated.ID != f.channel.ID || rotated.Credential == nil || rotated.Credential.SecretFingerprint == f.channel.Credential.SecretFingerprint {
		t.Fatal("rotation did not preserve account identity/change credential")
	}
	_, err = f.db.ExecContext(f.ctx, "UPDATE model_pricing SET serving=TRUE WHERE model=?", f.input.Model)
	must(t, err)
	mappings, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
	must(t, err)
	projection, err := f.repo.GetMirrorProjection(f.ctx, mappings[0].ID)
	must(t, err)
	command, err := channelmirror.BuildCommand(projection, ring)
	must(t, err)
	if !command.Enabled {
		t.Fatal("same-account credential rotation disabled confirmed image contract mirror")
	}
	contract, err := billing.ParseFixedImageContract(projection.Mapping.VerificationEvidence)
	must(t, err)
	if contract.CredentialFingerprint != f.channel.Credential.SecretFingerprint {
		t.Fatal("rotation rewrote historical contract credential evidence")
	}
}

func TestP22AmbiguousLegacyTextDoesNotUseCurrentPrice(t *testing.T) {
	p22LegacyTextPrice(t, false, false)
}

func TestP22LegacyTextWithoutAcceptedTimeCannotGuessPolicyTier(t *testing.T) {
	p22LegacyTextPrice(t, true, false)
}

func TestP22LegacyTextChangedMappingCostCannotUseCurrentRatio(t *testing.T) {
	p22LegacyTextPrice(t, false, true)
}

func p22LegacyTextPrice(t *testing.T, policyOnly, mappingCostChanged bool) {
	t.Helper()
	f := newP22Fixture(t)
	input, output, buy, cache := "1.000000", "2.000000", "0.100000", "1.0000"
	text := billing.AdminPricingInput{Model: f.input.Model + "-text", DisplayName: "旧文本价格歧义", Provider: "una", Type: billing.TypeText, Unit: billing.PerToken, InputPrice: &input, OutputPrice: &output, CostInputPrice: &buy, CostOutputPrice: &buy, CacheHitRatio: cache, CostCacheHitRatio: &cache, Status: billing.PricingActive}
	if policyOnly {
		text.SalesPolicy = &billing.SalesPolicy{Timezone: "Asia/Shanghai", Start: "23:00", End: "06:00", Multiplier: "0.5000"}
	}
	first, err := f.prices.Create(f.ctx, f.actor, text, "旧文本价格一", "p22-legacy-text-create-0001")
	must(t, err)
	_, err = f.repo.UpsertCapabilities(f.ctx, billing.ModelCapabilities{Model: text.Model, MaxContext: 4096, APIFormat: "openai"})
	must(t, err)
	mapping, err := f.repo.CreateMapping(f.ctx, billing.ChannelMapping{ChannelID: f.channel.ID, Model: text.Model, ChannelName: f.channel.Name, UpstreamModel: "legacy-text", Priority: 100, Weight: 1, CostRatio: billing.FullPrice, Status: billing.MappingActive})
	must(t, err)
	if mappingCostChanged {
		mapping.CostRatio = 20000
		_, err = f.repo.UpdateMappingDesired(f.ctx, mapping)
		must(t, err)
	}
	next := "3.000000"
	if !policyOnly && !mappingCostChanged {
		text.InputPrice = &next
	}
	_, err = f.prices.Update(f.ctx, f.actor, text.Model, first.Revision, text, "旧文本价格二", "p22-legacy-text-revise-0001")
	must(t, err)
	key, err := billing.NewID()
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id) VALUES(?,?,'synthetic',?,'77')", key, f.actor.UserID, key)
	must(t, err)
	// 日志完成时间不能证明无 accepted identity 的旧请求采用了哪个历史价。
	now := time.Now().UTC().Truncate(time.Second)
	prompt, completion := int64(1_000_000), int64(0)
	row := ingest.RawRow{ID: "p22-legacy-ambiguous", CreatedAt: now, TokenID: "77", UpstreamModel: "legacy-text", RequestPath: "/v1/chat/completions", PromptTokens: &prompt, CompletionTokens: &completion, Status: billing.RequestSuccess}
	worker, err := ingest.NewService(p2ImageSource{[]ingest.RawRow{row}}, ingestmysql.New(f.db), ingest.Config{Overlap: time.Second, PageSize: 100, HoldMaxRetry: 1, Now: func() time.Time { return now }})
	must(t, err)
	report, err := worker.RunOnce(f.ctx)
	must(t, err)
	if report.Inserted != 0 || report.Held != 1 {
		t.Fatalf("ambiguous legacy text must Hold instead of selecting current price: %+v", report)
	}
}

func TestP22StoredLegacyZeroTextReplaysWithoutCurrentCatalog(t *testing.T) {
	f := newP22Fixture(t)
	key, err := billing.NewID()
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id) VALUES(?,?,'synthetic',?,'77')", key, f.actor.UserID, key)
	must(t, err)
	zero := int64(0)
	oldPrice, cost := billing.Price(123456), billing.Price(0)
	now := time.Now().UTC().Truncate(time.Second)
	id, err := billing.NewID()
	must(t, err)
	stored := billing.RequestLog{ID: id, NewAPILogID: "p22-stored-zero", UserID: f.actor.UserID, APIKeyID: key, NewAPITokenID: "77", Model: "retired-text", UpstreamModel: "retired-upstream", RequestType: billing.RequestChat, PromptTokens: &zero, CompletionTokens: &zero, UncachedPromptTokens: &zero, InputPriceSnapshot: &oldPrice, OutputPriceSnapshot: &oldPrice, Cost: 0, UpstreamCost: &cost, GrossMargin: &cost, Status: billing.RequestSuccess, CreatedAt: now}
	_, inserted, err := f.repo.InsertIdempotent(f.ctx, stored)
	must(t, err)
	if !inserted {
		t.Fatal("missing original legacy zero fact")
	}
	row := ingest.RawRow{ID: stored.NewAPILogID, CreatedAt: now, TokenID: "77", UpstreamModel: stored.UpstreamModel, RequestPath: "/v1/chat/completions", PromptTokens: &zero, CompletionTokens: &zero, Status: billing.RequestSuccess}
	worker, err := ingest.NewService(p2ImageSource{[]ingest.RawRow{row}}, ingestmysql.New(f.db), ingest.Config{Overlap: time.Second, PageSize: 100, HoldMaxRetry: 1, Now: func() time.Time { return now }})
	must(t, err)
	report, err := worker.RunOnce(f.ctx)
	must(t, err)
	if report.Duplicate != 1 || report.Held != 0 || report.Inserted != 0 {
		t.Fatalf("stored legacy zero fact must replay immutable snapshot without current catalog: %+v", report)
	}
}

func TestP22LegacyOtherUnitKeepsOriginalZeroContractWithoutNewIdentity(t *testing.T) {
	f := newP22Fixture(t)
	zero := billing.Price(0)
	model := f.input.Model + "-legacy-audio"
	_, err := f.repo.UpsertPricing(f.ctx, billing.ModelPricing{Model: model, DisplayName: "旧单请求零元合同", Provider: "una", Type: billing.TypeAudio, Unit: billing.PerRequest, UnitPrice: &zero, CostUnitPrice: &zero, CacheHitRatio: billing.FullPrice, V1Status: billing.V1Candidate, Status: billing.PricingActive})
	must(t, err)
	_, err = f.repo.UpsertCapabilities(f.ctx, billing.ModelCapabilities{Model: model, MaxContext: 1, APIFormat: "openai"})
	must(t, err)
	_, err = f.repo.CreateMapping(f.ctx, billing.ChannelMapping{ChannelID: f.channel.ID, Model: model, ChannelName: f.channel.Name, UpstreamModel: "legacy-zero-audio", Priority: 100, Weight: 1, CostRatio: billing.FullPrice, Status: billing.MappingActive})
	must(t, err)
	key, err := billing.NewID()
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, `INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id) VALUES(?,?,'synthetic',?,'77')`, key, f.actor.UserID, key)
	must(t, err)
	now := time.Now().UTC().Truncate(time.Second)
	row := ingest.RawRow{ID: "p22-legacy-audio-zero", CreatedAt: now, TokenID: "77", UpstreamModel: "legacy-zero-audio", RequestID: "p22-legacy-audio", RequestPath: "/v1/audio/speech", Status: billing.RequestSuccess}
	worker, err := ingest.NewService(p2ImageSource{[]ingest.RawRow{row}}, ingestmysql.New(f.db), ingest.Config{Overlap: time.Second, PageSize: 100, HoldMaxRetry: 1, Now: func() time.Time { return now }})
	must(t, err)
	report, err := worker.RunOnce(f.ctx)
	must(t, err)
	if report.Inserted != 1 || report.Held != 0 {
		t.Fatalf("unaffected legacy audio/per_request zero contract must retain original collection: %+v", report)
	}
	stored, err := f.repo.GetAdminRequest(f.ctx, row.ID)
	must(t, err)
	if stored.Cost != 0 || stored.RequestPriceSnapshot != nil {
		t.Fatalf("other unit acquired unsolicited dynamic identity/pricing: %+v", stored)
	}
}

func TestP22NewImageUnknownAcceptanceOperationHolds(t *testing.T) {
	f := newP22Fixture(t)
	key, err := billing.NewID()
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id) VALUES(?,?,'synthetic',?,'77')", key, f.actor.UserID, key)
	must(t, err)
	mappings, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "UPDATE channel_mappings SET newapi_channel_id=7 WHERE id=?", mappings[0].ID)
	must(t, err)
	accepted := time.Now().UTC().Add(2 * time.Second)
	now, physical, count := accepted.Add(time.Second).Truncate(time.Second), uint64(7), int64(1)
	row := ingest.RawRow{ID: "p22-unknown-operation", CreatedAt: now, TokenID: "77", UpstreamModel: "sensenova-u1.5-lite", PublicModel: f.input.Model, RequestID: "p22-unknown-request", RequestPath: "/v1/images/generations", ChannelID: &physical, Status: billing.RequestSuccess, IdentityRequired: true, RequestPriceIdentity: &billing.RequestPriceIdentity{Version: 1, RequestID: "p22-unknown-request", AcceptedAt: accepted, PublicModel: f.input.Model, PricingID: f.published.ID, PricingRevision: f.published.Revision, AcceptanceOperationID: "missing-applied-operation", GateGeneration: 1}, ImageFacts: &billing.ImageFacts{Version: 1, Operation: "generation", RequestedCount: 1, OutputCount: &count, ObservedItems: &count, Source: "response_data", State: "complete", Submission: "responded"}}
	row.ExecutionIdentity = &billing.ExecutionIdentity{OperationID: "missing-success-operation", MappingID: mappings[0].ID, MappingVersion: mappings[0].DesiredVersion}
	worker, err := ingest.NewService(p2ImageSource{[]ingest.RawRow{row}}, ingestmysql.New(f.db), ingest.Config{Overlap: time.Second, PageSize: 100, HoldMaxRetry: 1, Now: func() time.Time { return now }})
	must(t, err)
	report, err := worker.RunOnce(f.ctx)
	must(t, err)
	if report.Inserted != 0 || report.Held != 1 {
		t.Fatalf("new image identity with unknown acceptance operation must Hold, never fall back to fixed current V2: %+v", report)
	}
}

func TestP22HistoricalTextIdentitySelectsOldRevisionAndUnitDiscount(t *testing.T) {
	p22HistoricalTextIdentity(t, p22HistoryOptions{})
}

func TestP22LateBusinessConfirmationRestoresHistoricalIdentity(t *testing.T) {
	p22HistoricalTextIdentity(t, p22HistoryOptions{LateConfirmation: true})
}

func TestP22TypedHistoricalHoldSurvivesRetryBudgetAndLateConfirmation(t *testing.T) {
	p22HistoricalTextIdentity(t, p22HistoryOptions{WaitForConfirmation: true})
}

func TestP22FreshPendingSuccessfulOperationWithNullRemoteHolds(t *testing.T) {
	p22HistoricalTextIdentity(t, p22HistoryOptions{PendingSuccessfulOperation: true})
}

type p22HistoryOptions struct{ LateConfirmation, WaitForConfirmation, PendingSuccessfulOperation bool }

func p22HistoricalTextIdentity(t *testing.T, options p22HistoryOptions) {
	t.Helper()
	f := newP22Fixture(t)
	accepted := time.Now().UTC().Add(2 * time.Second)
	local := accepted.In(time.FixedZone("fixture-shanghai", 8*60*60))
	policy := &billing.SalesPolicy{Timezone: "Asia/Shanghai", Start: local.Format("15:04"), End: local.Add(time.Hour).Format("15:04"), Multiplier: "0.5000"}
	input, output, buy, cache, costCache := "0.000003", "0.000005", "0.000001", "0.2500", "1.0000"
	text := billing.AdminPricingInput{Model: f.input.Model + "-text", DisplayName: "历史文本单价", Provider: "una", Type: billing.TypeText, Unit: billing.PerToken, InputPrice: &input, OutputPrice: &output, CostInputPrice: &buy, CostOutputPrice: &buy, CacheHitRatio: cache, CostCacheHitRatio: &costCache, SalesPolicy: policy, Status: billing.PricingActive}
	published, err := f.prices.CreateAndEnable(f.ctx, f.actor, text, billing.ManualAdmissionInput{ChannelID: f.channel.ID, UpstreamModel: "sensenova-u1.5-lite", CostRatio: "2.0000", Priority: 100, Weight: 1, MaxContext: 4096, APIFormat: "openai"}, "隔离文本历史价格", "p22-historical-text-create-0001")
	must(t, err)
	mappings, err := f.repo.ListMappingsByModel(f.ctx, text.Model)
	must(t, err)
	mapping := mappings[0]
	operation, err := billing.NewID()
	must(t, err)
	execution, err := json.Marshal(map[string]any{"version": 1, "gate_operation_id": published.ID, "pricing": published, "mapping_id": mapping.ID, "mapping_version": mapping.DesiredVersion, "upstream_model": mapping.UpstreamModel, "cost_ratio": "2.0000", "gate_generation": 1, "accepting": true})
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "INSERT INTO channel_mirror_operations(id,channel_id,mapping_id,mapping_version,channel_version,request_fingerprint,request_envelope,status,remote_channel_id,confirmed_at,execution_snapshot) VALUES(?,?,?,?,?,REPEAT('1',64),'{}','applied',7,UTC_TIMESTAMP(6),?)", operation, f.channel.ID, mapping.ID, mapping.DesiredVersion, f.channel.DesiredVersion, execution)
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "UPDATE channel_mappings SET newapi_channel_id=7,synced_version=desired_version,confirmed_mirror_operation_id=? WHERE id=?", operation, mapping.ID)
	must(t, err)
	// 隔离模拟完成 R2；本例验证旧接受事实，不替代受控切换的独立验收。
	later := published
	later.Revision++
	newInput := "9.000000"
	later.InputPrice = &newInput
	raw, err := json.Marshal(later)
	must(t, err)
	revisionID, err := billing.NewID()
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "UPDATE model_pricing SET input_price=9,revision=? WHERE model=?", later.Revision, text.Model)
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "INSERT INTO model_pricing_revisions(id,model,revision,snapshot,reason) VALUES(?,?,?,?,?)", revisionID, text.Model, later.Revision, raw, "隔离后续价格")
	must(t, err)
	key, err := billing.NewID()
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id) VALUES(?,?,'synthetic',?,'77')", key, f.actor.UserID, key)
	must(t, err)
	now, physical, prompt, cached, completion := accepted.Add(time.Second).Truncate(time.Second), uint64(7), int64(1_000_000), int64(500_000), int64(1_000_000)
	if options.LateConfirmation {
		// Fork 先提交并完成请求，Business 网络确认一小时后才恢复；不是生效时间。
		_, err = f.db.ExecContext(f.ctx, "UPDATE channel_mirror_operations SET confirmed_at=? WHERE id=?", now.Add(time.Hour), operation)
		must(t, err)
	}
	row := ingest.RawRow{ID: "p22-historical-text", CreatedAt: now, TokenID: "77", UpstreamModel: mapping.UpstreamModel, PublicModel: text.Model, RequestID: "p22-historical-request", RequestPath: "/v1/chat/completions", ChannelID: &physical, PromptTokens: &prompt, CachedPromptTokens: &cached, CompletionTokens: &completion, Status: billing.RequestSuccess, IdentityRequired: true, RequestPriceIdentity: &billing.RequestPriceIdentity{Version: 1, RequestID: "p22-historical-request", AcceptedAt: accepted, PublicModel: text.Model, PricingID: published.ID, PricingRevision: published.Revision, AcceptanceOperationID: published.ID, GateGeneration: 1}}
	raw, err = json.Marshal(row)
	must(t, err)
	var payload map[string]any
	must(t, json.Unmarshal(raw, &payload))
	payload["execution_identity"] = map[string]any{"operation_id": operation, "mapping_id": mapping.ID, "mapping_version": mapping.DesiredVersion}
	raw, err = json.Marshal(payload)
	must(t, err)
	must(t, json.Unmarshal(raw, &row))
	if options.PendingSuccessfulOperation {
		successID, err := billing.NewID()
		must(t, err)
		var snapshot map[string]any
		must(t, json.Unmarshal(execution, &snapshot))
		snapshot["mapping_version"] = mapping.DesiredVersion + 1
		pendingSnapshot, err := json.Marshal(snapshot)
		must(t, err)
		_, err = f.db.ExecContext(f.ctx, "INSERT INTO channel_mirror_operations(id,channel_id,mapping_id,mapping_version,channel_version,request_fingerprint,request_envelope,status,execution_snapshot) VALUES(?,?,?,?,?,REPEAT('2',64),'{}','pending',?)", successID, f.channel.ID, mapping.ID, mapping.DesiredVersion+1, f.channel.DesiredVersion, pendingSnapshot)
		must(t, err)
		row.ExecutionIdentity = &billing.ExecutionIdentity{OperationID: successID, MappingID: mapping.ID, MappingVersion: mapping.DesiredVersion + 1}
	}
	worker, err := ingest.NewService(p2ImageSource{[]ingest.RawRow{row}}, ingestmysql.New(f.db), ingest.Config{Overlap: time.Second, PageSize: 100, HoldMaxRetry: 1, Now: func() time.Time { return now }})
	must(t, err)
	if options.WaitForConfirmation {
		_, err = f.db.ExecContext(f.ctx, "UPDATE channel_mirror_operations SET status='pending',remote_channel_id=NULL,confirmed_at=NULL WHERE id=?", operation)
		must(t, err)
		report, err := worker.RunOnce(f.ctx)
		must(t, err)
		if report.Held != 1 || report.Inserted != 0 {
			t.Fatalf("unconfirmed typed contract must Hold: %+v", report)
		}
		for i := 0; i < 4; i++ {
			now = now.Add(time.Hour)
			_, _, err = worker.RetryHeld(f.ctx, 10)
			must(t, err)
		}
		_, err = f.db.ExecContext(f.ctx, "UPDATE channel_mirror_operations SET status='applied',remote_channel_id=7,confirmed_at=? WHERE id=?", now, operation)
		must(t, err)
		now = now.Add(time.Hour)
		resolved, _, err := worker.RetryHeld(f.ctx, 10)
		must(t, err)
		if resolved != 1 {
			t.Fatalf("typed identity awaiting confirmation must remain recoverable beyond ordinary retry budget: resolved=%d", resolved)
		}
	}
	report, err := worker.RunOnce(f.ctx)
	must(t, err)
	if options.PendingSuccessfulOperation {
		if report.Held != 1 || report.Inserted != 0 {
			t.Fatalf("fresh pending operation NULL result must Hold safely: %+v", report)
		}
		return
	}
	if (!options.WaitForConfirmation && report.Inserted != 1 || options.WaitForConfirmation && report.Duplicate != 1) || report.Held != 0 {
		t.Fatalf("known historical identity must use R1 after current R2: %+v", report)
	}
	stored, err := f.repo.GetAdminRequest(f.ctx, row.ID)
	must(t, err)
	if stored.Cost != 4 || stored.UpstreamCost == nil || *stored.UpstreamCost != 6 || stored.InputPriceSnapshot == nil || *stored.InputPriceSnapshot != 2 || stored.OutputPriceSnapshot == nil || *stored.OutputPriceSnapshot != 3 {
		t.Fatalf("old sales revision/unit rounding or independent successful Mapping cost drifted: %+v", stored)
	}
	var snapshot []byte
	must(t, f.db.QueryRowContext(f.ctx, "SELECT request_price_snapshot FROM request_logs WHERE newapi_log_id=?", row.ID).Scan(&snapshot))
	if len(snapshot) == 0 || string(snapshot) == "null" {
		t.Fatal("common immutable request price snapshot missing")
	}
}
