package mysqlrepo

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

func TestExecutionCategoryMySQLAtomicRollbackAndConcurrentMapping(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(8)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	repo := New(db)
	actorID, _ := billing.NewID()
	model := "transition-" + actorID[:12]
	replacementModel := model + "-new"
	actor := billing.PricingActor{UserID: actorID, Role: "admin", Assurance: "step_up"}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'admin','active','ready')`, actorID, model+"@una.test", "integration-only")
	pricingService, _ := billing.NewAdminPricingService(repo)
	input := integrationPricingInput(model)
	costInput, costOutput := "0.400000", "0.800000"
	input.CostInputPrice, input.CostOutputPrice = &costInput, &costOutput
	created, err := pricingService.Create(ctx, actor, input, "category fixture", "transition-create-001")
	if err != nil {
		t.Fatal(err)
	}
	ring, _ := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	channels, _ := channeladmin.NewService(repo, ring, channeladmin.ConnectionTester{})
	channelActor := channeladmin.Actor{UserID: actorID, Role: "admin", Assurance: "step_up"}
	channel, err := channels.Create(ctx, channelActor, channeladmin.ChannelInput{Name: model, Provider: "una", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), DefaultWeight: 1, Status: "active"}, "integration-only", "category fixture", "transition-channel-001")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM outbox_events WHERE aggregate_id IN (SELECT id FROM channel_mappings WHERE channel_id=?)`, channel.ID)
		_, _ = db.Exec(`UPDATE channel_mappings SET confirmed_mirror_operation_id=NULL WHERE channel_id=?`, channel.ID)
		_, _ = db.Exec(`UPDATE channel_mirror_state SET inflight_operation_id=NULL,bootstrap_operation_id=NULL WHERE channel_id=?`, channel.ID)
		_, _ = db.Exec(`DELETE FROM channel_mirror_operations WHERE channel_id=?`, channel.ID)
		_, _ = db.Exec(`DELETE FROM channel_mappings WHERE channel_id=?`, channel.ID)
		_, _ = db.Exec(`DELETE FROM admin_command_receipts WHERE actor_user_id=?`, actorID)
		_, _ = db.Exec(`DELETE FROM audit_logs WHERE actor_user_id=?`, actorID)
		_, _ = db.Exec(`DELETE FROM channel_credentials WHERE channel_id=?`, channel.ID)
		_, _ = db.Exec(`DELETE FROM channel_mirror_state WHERE channel_id=?`, channel.ID)
		_, _ = db.Exec(`DELETE FROM upstream_channels WHERE id=?`, channel.ID)
		_, _ = db.Exec(`DELETE FROM model_pricing_revisions WHERE model IN (?,?)`, model, replacementModel)
		_, _ = db.Exec(`DELETE FROM model_pricing WHERE model IN (?,?)`, model, replacementModel)
		_, _ = db.Exec(`DELETE FROM users WHERE id=?`, actorID)
	})
	// A stopped candidate with no mappings is still the same durable model identity.
	exec(`UPDATE model_pricing SET serving=FALSE WHERE model=?`, model)
	current, err := repo.GetAdminPricing(ctx, model)
	if err != nil {
		t.Fatal(err)
	}
	changed := current.Pricing
	changed.Type, changed.Unit = billing.TypeImage, billing.PerImage
	changed.InputPrice, changed.OutputPrice, changed.CostInputPrice, changed.CostOutputPrice = nil, nil, nil, nil
	unit, cost := billing.Price(1_000_000), billing.Price(400_000)
	changed.UnitPrice, changed.CostUnitPrice = &unit, &cost
	counts := func() string {
		t.Helper()
		var revisions, receipts, audit, mappings, events int
		for query, value := range map[string]*int{
			`SELECT COUNT(*) FROM model_pricing_revisions WHERE model=?`:                                               &revisions,
			`SELECT COUNT(*) FROM admin_command_receipts WHERE actor_user_id=?`:                                        &receipts,
			`SELECT COUNT(*) FROM audit_logs WHERE actor_user_id=?`:                                                    &audit,
			`SELECT COUNT(*) FROM channel_mappings WHERE model=?`:                                                      &mappings,
			`SELECT COUNT(*) FROM outbox_events WHERE aggregate_id IN (SELECT id FROM channel_mappings WHERE model=?)`: &events,
		} {
			arg := any(model)
			if value == &receipts || value == &audit {
				arg = actorID
			}
			if err := db.QueryRowContext(ctx, query, arg).Scan(value); err != nil {
				t.Fatal(err)
			}
		}
		return fmt.Sprint(revisions, receipts, audit, mappings, events)
	}
	before := counts()
	for name, write := range map[string]func() error{
		"admin": func() error {
			_, err := repo.ApplyPricingMutation(ctx, billing.PricingMutation{Pricing: changed, ExpectedRevision: current.Revision, Actor: actor, Reason: "reject category", IdempotencyKey: "transition-reject-001", RequestHash: "reject-category", At: time.Now()})
			return err
		},
		"upsert": func() error { _, err := repo.UpsertPricing(ctx, changed); return err },
		"import": func() error { return repo.ImportCandidatePricing(ctx, []billing.ModelPricing{changed}) },
		"admission": func() error {
			enabled := changed
			enabled.V1Status = billing.V1Enabled
			return repo.EnableCandidate(ctx, billing.AdmissionEnableCommand{Pricing: enabled, Capabilities: billing.ModelCapabilities{Model: model, MaxContext: 1000, APIFormat: "openai"}, Mapping: billing.ChannelMapping{ChannelID: channel.ID, ChannelName: channel.Name, Model: model, UpstreamModel: "upstream", Weight: 1, CostRatio: billing.FullPrice, Status: billing.MappingActive}, OperatorID: actorID})
		},
	} {
		if err := write(); !errors.Is(err, billing.ErrExecutionPricingIdentity) {
			t.Fatalf("%s accepted category change: %v", name, err)
		}
		if after := counts(); after != before {
			t.Fatalf("%s left writes: %s -> %s", name, before, after)
		}
		stored, err := repo.GetAdminPricing(ctx, model)
		if err != nil || stored.Revision != current.Revision || stored.Pricing.Type != billing.TypeText || stored.Pricing.Unit != billing.PerToken || stored.Pricing.InputPrice == nil || *stored.Pricing.InputPrice != *current.Pricing.InputPrice {
			t.Fatalf("%s changed pricing: %+v %v", name, stored, err)
		}
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, err := repo.ApplyPricingMutation(ctx, billing.PricingMutation{Pricing: changed, ExpectedRevision: created.Revision, Actor: actor, Reason: "concurrent category", IdempotencyKey: "transition-concurrent-001", RequestHash: "concurrent-category", At: time.Now()})
		if !errors.Is(err, billing.ErrExecutionPricingIdentity) {
			results <- fmt.Errorf("category result: %w", err)
			return
		}
		results <- nil
	}()
	go func() {
		defer wg.Done()
		<-start
		_, err := channels.CreateMapping(ctx, channelActor, channel.ID, channeladmin.MappingInput{Model: model, UpstreamModel: "upstream", Weight: 1, CostRatio: "1", Status: "active"}, "concurrent mapping", "transition-map-001")
		results <- err
	}()
	close(start)
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	updated, err := pricingService.Update(ctx, actor, model, current.Revision, input, "normal text revision", "transition-valid-001")
	if err != nil || updated.Revision != current.Revision+1 || updated.Type != billing.TypeText || updated.Serving {
		t.Fatalf("normal revision broken: %+v %v", updated, err)
	}
	// A retained encrypted command keeps its old model even after status change and mapping rename.
	exec(`UPDATE model_pricing SET v1_status='enabled',serving=TRUE WHERE model=?`, model)
	mappings, err := repo.ListMappingsByModel(ctx, model)
	if err != nil || len(mappings) != 1 {
		t.Fatalf("mapping fixture: %+v %v", mappings, err)
	}
	op, err := repo.PrepareMirrorOperation(ctx, mappings[0].ID, mappings[0].DesiredVersion, ring)
	if err != nil || op.Command.ExecutionPricing == nil {
		t.Fatalf("pending priced operation: %+v %v", op, err)
	}
	var envelopeBefore, envelopeAfter, fingerprintBefore, fingerprintAfter string
	if err := db.QueryRowContext(ctx, `SELECT CAST(request_envelope AS CHAR),request_fingerprint FROM channel_mirror_operations WHERE id=?`, op.ID).Scan(&envelopeBefore, &fingerprintBefore); err != nil {
		t.Fatal(err)
	}
	old, err := repo.GetAdminPricing(ctx, model)
	if err != nil {
		t.Fatal(err)
	}
	old.Pricing.V1Status = billing.V1Unsupported
	if _, err := repo.UpsertPricing(ctx, old.Pricing); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE model_pricing SET serving=FALSE WHERE model=?`, model)
	if _, err := pricingService.Create(ctx, actor, integrationPricingInput(replacementModel), "rename target", "transition-target-001"); err != nil {
		t.Fatal(err)
	}
	if _, err := channels.UpdateMapping(ctx, channelActor, channel.ID, mappings[0].ID, mappings[0].DesiredVersion, channeladmin.MappingInput{Model: replacementModel, UpstreamModel: "upstream", Weight: 1, CostRatio: "1", Status: "active"}, "rename retained mapping", "transition-rename-001"); err != nil {
		t.Fatal(err)
	}
	changed.V1Status = billing.V1Unsupported
	if _, err := repo.ApplyPricingMutation(ctx, billing.PricingMutation{Pricing: changed, ExpectedRevision: updated.Revision, Actor: actor, Reason: "reject after rename", IdempotencyKey: "transition-renamed-001", RequestHash: "renamed-category", At: time.Now()}); !errors.Is(err, billing.ErrExecutionPricingIdentity) {
		t.Fatalf("renamed pending command bypassed guard: %v", err)
	}
	var pending string
	if err := db.QueryRowContext(ctx, `SELECT CAST(request_envelope AS CHAR),request_fingerprint,status FROM channel_mirror_operations WHERE id=?`, op.ID).Scan(&envelopeAfter, &fingerprintAfter, &pending); err != nil {
		t.Fatal(err)
	}
	if envelopeAfter != envelopeBefore || fingerprintAfter != fingerprintBefore || pending != "pending" {
		t.Fatal("failed category change rewrote retained mirror operation")
	}
}
