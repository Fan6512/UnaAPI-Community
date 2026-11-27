package mysqlrepo

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"os"
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

type routingTestResolver struct{}

func (routingTestResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
}

func TestOnboardingChannelRoutingMySQLGuardAndCandidateRecovery(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	repo := New(db)
	actorID, err := billing.NewID()
	if err != nil {
		t.Fatal(err)
	}
	model := "routing-" + actorID[:12]
	exec := func(query string, args ...any) {
		t.Helper()
		if _, e := db.Exec(query, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec(`INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'admin','active','ready')`, actorID, model+"@una.test", "integration-only")
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{5}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	channels, err := channeladmin.NewService(repo, ring, channeladmin.ConnectionTester{Policy: channeladmin.TargetPolicy{AllowedHosts: []string{"api.example.com"}, Resolver: routingTestResolver{}}})
	if err != nil {
		t.Fatal(err)
	}
	actor := channeladmin.Actor{UserID: actorID, Role: "admin", Assurance: "step_up"}
	channel, err := channels.Create(ctx, actor, channeladmin.ChannelInput{Name: model, Provider: "una", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{}`), DefaultWeight: 1, Status: "active"}, "integration-only", "routing fixture", "routing-channel")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM outbox_events WHERE aggregate_id IN (SELECT id FROM channel_mappings WHERE channel_id=?)`, channel.ID)
		_, _ = db.Exec(`DELETE FROM channel_mappings WHERE channel_id=?`, channel.ID)
		_, _ = db.Exec(`DELETE FROM admin_command_receipts WHERE actor_user_id=?`, actorID)
		_, _ = db.Exec(`DELETE FROM audit_logs WHERE actor_user_id=?`, actorID)
		_, _ = db.Exec(`DELETE FROM channel_credentials WHERE channel_id=?`, channel.ID)
		_, _ = db.Exec(`DELETE FROM channel_mirror_state WHERE channel_id=?`, channel.ID)
		_, _ = db.Exec(`DELETE FROM upstream_channels WHERE id=?`, channel.ID)
		for _, name := range []string{model, model + "-same", model + "-candidate"} {
			_, _ = db.Exec(`DELETE FROM model_capabilities WHERE model=?`, name)
			_, _ = db.Exec(`DELETE FROM model_pricing_revisions WHERE model=?`, name)
			_, _ = db.Exec(`DELETE FROM model_pricing WHERE model=?`, name)
		}
		_, _ = db.Exec(`DELETE FROM users WHERE id=?`, actorID)
	})
	pricing, err := billing.NewAdminPricingService(repo, channels)
	if err != nil {
		t.Fatal(err)
	}
	pricingActor := billing.PricingActor{UserID: actorID, Role: "admin", Assurance: "step_up"}
	pricingInput := func(name string) billing.AdminPricingInput {
		input := integrationPricingInput(name)
		costInput, costOutput, costCache := "0.400000", "0.800000", "1.0000"
		input.CostInputPrice, input.CostOutputPrice, input.CostCacheHitRatio = &costInput, &costOutput, &costCache
		return input
	}
	admission := billing.ManualAdmissionInput{ChannelID: channel.ID, UpstreamModel: "upstream", Priority: 10, Weight: 2, CostRatio: "1", MaxContext: 1000, APIFormat: "openai", RequireConsistentRouting: true}
	if _, err = pricing.CreateAndEnable(ctx, pricingActor, pricingInput(model), admission, "first routing", "p1-routing-first-command"); err != nil {
		t.Fatal(err)
	}
	if _, err = pricing.CreateAndEnable(ctx, pricingActor, pricingInput(model+"-same"), admission, "same routing", "p1-routing-same-command"); err != nil {
		t.Fatal(err)
	}
	mappings, err := repo.ListChannelMappings(ctx, channel.ID)
	if err != nil || len(mappings) != 2 {
		t.Fatalf("same routing models: %+v %v", mappings, err)
	}
	exec(`UPDATE channel_mappings SET status='disabled' WHERE channel_id=?`, channel.ID)
	state := func() [6]int64 {
		t.Helper()
		var count, versions, events, audit, receipts, caps int64
		for query, target := range map[string]*int64{
			`SELECT COUNT(*) FROM channel_mappings WHERE channel_id=?`:                                                      &count,
			`SELECT COALESCE(SUM(desired_version),0) FROM channel_mappings WHERE channel_id=?`:                              &versions,
			`SELECT COUNT(*) FROM outbox_events WHERE aggregate_id IN (SELECT id FROM channel_mappings WHERE channel_id=?)`: &events,
			`SELECT COUNT(*) FROM audit_logs WHERE actor_user_id=?`:                                                         &audit,
			`SELECT COUNT(*) FROM admin_command_receipts WHERE actor_user_id=?`:                                             &receipts,
			`SELECT COUNT(*) FROM model_capabilities WHERE model=?`:                                                         &caps,
		} {
			id := channel.ID
			if target == &audit || target == &receipts {
				id = actorID
			}
			if target == &caps {
				id = model + "-candidate"
			}
			if e := db.QueryRow(query, id).Scan(target); e != nil {
				t.Fatal(e)
			}
		}
		return [6]int64{count, versions, events, audit, receipts, caps}
	}
	input := channeladmin.MappingInput{Model: model, UpstreamModel: "upstream", Priority: 11, Weight: 2, CostRatio: "1", Status: "active", RequireConsistentRouting: true}
	before := state()
	if _, err = channels.UpdateMapping(ctx, actor, channel.ID, mappings[0].ID, 1, input, "conflicting mapping", "routing-update-rejected"); !errors.Is(err, channeladmin.ErrRoutingConflict) {
		t.Fatalf("mapping routing guard: %v", err)
	}
	if after := state(); after != before {
		t.Fatalf("mapping conflict side effects: %v -> %v", before, after)
	}
	admission.Priority++
	create := func() error {
		_, e := pricing.CreateAndEnable(ctx, pricingActor, pricingInput(model+"-candidate"), admission, "conflicting candidate", "routing-candidate")
		return e
	}
	if err = create(); !errors.Is(err, billing.ErrOnboardingRoutingConflict) {
		t.Fatalf("candidate routing guard: %v", err)
	}
	candidate, err := repo.GetAdminPricing(ctx, model+"-candidate")
	if err != nil || candidate.Pricing.V1Status != billing.V1Candidate || candidate.Revision != 1 {
		t.Fatalf("candidate not saved: %+v %v", candidate, err)
	}
	afterCandidate := state()
	if afterCandidate[0] != before[0] || afterCandidate[1] != before[1] || afterCandidate[2] != before[2] || afterCandidate[5] != before[5] || afterCandidate[3] != before[3]+1 || afterCandidate[4] != before[4]+1 {
		t.Fatalf("candidate save/enable boundary: %v -> %v", before, afterCandidate)
	}
	if err = create(); !errors.Is(err, billing.ErrOnboardingRoutingConflict) {
		t.Fatalf("candidate retry lost error: %v", err)
	}
	if after := state(); after != afterCandidate {
		t.Fatalf("candidate retry duplicated side effects: %v -> %v", afterCandidate, after)
	}
	var caps int
	if err = db.QueryRow(`SELECT COUNT(*) FROM model_capabilities WHERE model=?`, model+"-candidate").Scan(&caps); err != nil || caps != 0 {
		t.Fatalf("failed enable capabilities: %d %v", caps, err)
	}
	exec(`UPDATE channel_mappings SET priority=? WHERE channel_id=?`, admission.Priority, channel.ID)
	if err = create(); err != nil {
		t.Fatalf("original receipt recovery failed: %v", err)
	}
	recovered, err := repo.GetAdminPricing(ctx, model+"-candidate")
	if err != nil || recovered.Pricing.V1Status != billing.V1Enabled {
		t.Fatalf("candidate not enabled: %+v %v", recovered, err)
	}
	beforeReplay := state()
	if err = create(); err != nil {
		t.Fatal(err)
	}
	if after := state(); after != beforeReplay {
		t.Fatalf("enabled replay side effects: %v -> %v", beforeReplay, after)
	}
}
