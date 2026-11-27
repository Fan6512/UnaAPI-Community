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

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

func TestChannelAdminRepositoryMySQLSecurityAndConcurrency(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(8)
	if err = db.PingContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	actorID, _ := billing.NewID()
	email := fmt.Sprintf("admin-channel-%s@una.test", actorID[:12])
	if _, err = db.Exec(`INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'admin','active','ready')`, actorID, email, "integration-only"); err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{5}, 32), "v2": bytes.Repeat([]byte{6}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	service, err := channeladmin.NewService(repo, ring, channeladmin.ConnectionTester{Policy: channeladmin.TargetPolicy{AllowedHosts: []string{"api.example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	actor := channeladmin.Actor{UserID: actorID, Role: "admin", Assurance: "step_up", RequestID: "integration", IP: "127.0.0.1"}
	input := channeladmin.ChannelInput{Name: "integration-" + actorID[:8], Provider: "cmcc", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Region: "cn-north", Settings: json.RawMessage(`{"group":"default"}`), DefaultPriority: 10, DefaultWeight: 2, Status: "active"}
	channel, err := service.Create(context.Background(), actor, input, "integration-secret-one", "创建集成渠道", "idem-channel-create-0001")
	if err != nil {
		t.Fatal(err)
	}
	var mappingID string
	model := "integration-model-" + actorID[:8]
	t.Cleanup(func() {
		if mappingID != "" {
			_, _ = db.Exec(`DELETE FROM outbox_events WHERE aggregate_id=?`, mappingID)
			_, _ = db.Exec(`DELETE FROM channel_mappings WHERE id=?`, mappingID)
		}
		_, _ = db.Exec(`DELETE FROM admin_command_receipts WHERE actor_user_id=?`, actorID)
		_, _ = db.Exec(`DELETE FROM audit_logs WHERE actor_user_id=?`, actorID)
		_, _ = db.Exec(`DELETE FROM channel_credentials WHERE channel_id=?`, channel.ID)
		_, _ = db.Exec(`DELETE FROM channel_mirror_state WHERE channel_id=?`, channel.ID)
		_, _ = db.Exec(`DELETE FROM upstream_channels WHERE id=?`, channel.ID)
		_, _ = db.Exec(`DELETE FROM model_pricing_revisions WHERE model=?`, model)
		_, _ = db.Exec(`DELETE FROM model_pricing WHERE model=?`, model)
		_, _ = db.Exec(`DELETE FROM users WHERE id=?`, actorID)
		_ = db.Close()
	})
	replay, err := service.Create(context.Background(), actor, input, "integration-secret-one", "创建集成渠道", "idem-channel-create-0001")
	if err != nil || replay.ID != channel.ID {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	if _, err = service.Create(context.Background(), actor, input, "different-secret", "创建集成渠道", "idem-channel-create-0001"); !errors.Is(err, channeladmin.ErrIdempotencyConflict) {
		t.Fatalf("expected idempotency conflict: %v", err)
	}
	var envelope string
	if err = db.QueryRow(`SELECT CAST(secret_envelope AS CHAR) FROM channel_credentials WHERE channel_id=?`, channel.ID).Scan(&envelope); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains([]byte(envelope), []byte("integration-secret-one")) {
		t.Fatal("plaintext credential persisted")
	}
	// 映射复用已有模型价格；夹具先通过正式价格 owner 建立模型。
	pricingService, err := billing.NewAdminPricingService(repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pricingService.Create(context.Background(), billing.PricingActor{UserID: actorID, Role: "admin", Assurance: "step_up"}, integrationPricingInput(model), "建立映射测试模型", "idem-map-pricing-create-0001"); err != nil {
		t.Fatal(err)
	}
	mappingInput := channeladmin.MappingInput{Model: model, UpstreamModel: "Upstream-Model", Priority: 10, Weight: 2, CostRatio: "1.0000", Status: "active", VerificationEvidence: json.RawMessage(`{"verified":true}`)}
	mapping, err := service.CreateMapping(context.Background(), actor, channel.ID, mappingInput, "创建集成映射", "idem-map-create-0001")
	if err != nil {
		t.Fatal(err)
	}
	mappingID = mapping.ID
	var secretEvents int
	if err = db.QueryRow(`SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=? AND CAST(payload AS CHAR) LIKE '%integration-secret%'`, mapping.ID).Scan(&secretEvents); err != nil || secretEvents != 0 {
		t.Fatalf("secret in outbox=%d err=%v", secretEvents, err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			changed := mappingInput
			changed.Weight = int64(index + 3)
			_, updateErr := service.UpdateMapping(context.Background(), actor, channel.ID, mapping.ID, 1, changed, "并发更新映射", fmt.Sprintf("idem-map-update-%04d", index))
			results <- updateErr
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for result := range results {
		if result == nil {
			success++
		} else if errors.Is(result, channeladmin.ErrVersionConflict) {
			conflict++
		} else {
			t.Fatalf("unexpected update: %v", result)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("success=%d conflict=%d", success, conflict)
	}
	current, err := repo.GetChannel(context.Background(), channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := service.RotateCredential(context.Background(), actor, channel.ID, 1, "integration-secret-two", "轮换集成凭据", "idem-channel-rotate-0001")
	if err != nil {
		t.Fatal(err)
	}
	if rotated.DesiredVersion != current.DesiredVersion+1 || rotated.Credential == nil || rotated.Credential.Version != 2 {
		t.Fatalf("unexpected rotation: %+v", rotated)
	}
	mappings, err := repo.ListChannelMappings(context.Background(), channel.ID)
	if err != nil || len(mappings) != 1 || mappings[0].DesiredVersion != 3 {
		t.Fatalf("unexpected mapping bump: %+v %v", mappings, err)
	}
	beforeReceipts := 0
	_ = db.QueryRow(`SELECT COUNT(*) FROM admin_command_receipts WHERE actor_user_id=?`, actorID).Scan(&beforeReceipts)
	_, err = service.Update(context.Background(), actor, channel.ID, 1, input, "过期更新", "idem-channel-stale-0001")
	if !errors.Is(err, channeladmin.ErrVersionConflict) {
		t.Fatalf("expected stale conflict: %v", err)
	}
	afterReceipts := 0
	_ = db.QueryRow(`SELECT COUNT(*) FROM admin_command_receipts WHERE actor_user_id=?`, actorID).Scan(&afterReceipts)
	if beforeReceipts != afterReceipts {
		t.Fatalf("failed transaction left receipt: before=%d after=%d", beforeReceipts, afterReceipts)
	}
	// 旧零版本调用保持兼容；受保护写入复用同一价格行锁。
	state := func() [5]string {
		t.Helper()
		var result [5]string
		queries := []struct {
			query string
			id    string
		}{
			{`SELECT COUNT(*) FROM channel_mappings WHERE channel_id=?`, channel.ID},
			{`SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=?`, mapping.ID},
			{`SELECT COUNT(*) FROM audit_logs WHERE actor_user_id=?`, actorID},
			{`SELECT COUNT(*) FROM admin_command_receipts WHERE actor_user_id=?`, actorID},
			{`SELECT CONCAT(desired_version,':',weight,':',cost_ratio) FROM channel_mappings WHERE id=?`, mapping.ID},
		}
		for i, query := range queries {
			if e := db.QueryRow(query.query, query.id).Scan(&result[i]); e != nil {
				t.Fatal(e)
			}
		}
		return result
	}
	guarded := mappingInput
	guarded.ExpectedPricingRevision = 2
	before := state()
	if _, err = service.CreateMapping(context.Background(), actor, channel.ID, guarded, "stale create", "idem-pricing-stale-create"); !errors.Is(err, channeladmin.ErrPricingRevisionConflict) {
		t.Fatalf("stale create pricing accepted: %v", err)
	}
	if after := state(); after != before {
		t.Fatalf("stale create side effects: %v -> %v", before, after)
	}
	guarded.ExpectedPricingRevision = 1
	accepted, err := service.UpdateMapping(context.Background(), actor, channel.ID, mapping.ID, 3, guarded, "guarded mapping", "idem-pricing-guarded-update")
	if err != nil {
		t.Fatal(err)
	}
	pricingInput := integrationPricingInput(model)
	if _, err = pricingService.Update(context.Background(), billing.PricingActor{UserID: actorID, Role: "admin", Assurance: "step_up"}, model, 1, pricingInput, "reprice for replay", "idem-pricing-reprice"); err != nil {
		t.Fatal(err)
	}
	before = state()
	replayedMapping, err := service.UpdateMapping(context.Background(), actor, channel.ID, mapping.ID, 3, guarded, "guarded mapping", "idem-pricing-guarded-update")
	// 比较完整响应JSON语义；MySQL JSON会规范化RawMessage空白，time会丢弃单调时钟元数据。
	acceptedJSON, marshalErr := json.Marshal(accepted)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	replayedJSON, replayMarshalErr := json.Marshal(replayedMapping)
	if err != nil || replayMarshalErr != nil || !bytes.Equal(acceptedJSON, replayedJSON) {
		t.Fatalf("repriced replay mismatch: expected=%s actual=%s err=%v marshal=%v", acceptedJSON, replayedJSON, err, replayMarshalErr)
	}
	if after := state(); after != before {
		t.Fatalf("replay side effects: %v -> %v", before, after)
	}
	guarded.ExpectedPricingRevision = 2
	if _, err = service.UpdateMapping(context.Background(), actor, channel.ID, mapping.ID, 3, guarded, "guarded mapping", "idem-pricing-guarded-update"); !errors.Is(err, channeladmin.ErrIdempotencyConflict) {
		t.Fatalf("changed revision replay accepted: %v", err)
	}
	guarded.ExpectedPricingRevision = 1
	if _, err = service.UpdateMapping(context.Background(), actor, channel.ID, mapping.ID, 4, guarded, "stale update", "idem-pricing-stale-update"); !errors.Is(err, channeladmin.ErrPricingRevisionConflict) {
		t.Fatalf("stale update pricing accepted: %v", err)
	}
	if after := state(); after != before {
		t.Fatalf("rejected update side effects: %v -> %v", before, after)
	}
}
