package mysqlrepo

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/gin-gonic/gin"
	_ "github.com/go-sql-driver/mysql"
)

type integrationUpstreamVerifier struct{ calls int }

func (v *integrationUpstreamVerifier) ValidateUpstreamModelConfiguration(ctx context.Context, channel, upstream string) (string, error) {
	return v.VerifyUpstreamModel(ctx, channel, upstream)
}

func (v *integrationUpstreamVerifier) VerifyUpstreamModel(_ context.Context, _, _ string) (string, error) {
	v.calls++
	return "integration-channel", nil
}

func TestServingHTTPReportsMySQLMirrorOutcomes(t *testing.T) {
	dsn := os.Getenv("UNA_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("UNA_TEST_MYSQL_DSN is not configured")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	actorID, err := billing.NewID()
	if err != nil {
		t.Fatal(err)
	}
	modelID, err := billing.NewID()
	if err != nil {
		t.Fatal(err)
	}
	model := "una-mysql-serving-" + modelID[:12]
	channelID, err := billing.NewID()
	if err != nil {
		t.Fatal(err)
	}
	actor := billing.PricingActor{UserID: actorID, Role: "admin", Assurance: "step_up", RequestID: "integration", IP: "127.0.0.1"}
	if _, err := db.ExecContext(ctx, `INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'admin','active','ready')`, actorID, fmt.Sprintf("serving-%s@una.test", actorID[:12]), "integration-only"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO upstream_channels(id,name,provider,adapter_type,base_url,settings,status,created_by) VALUES(?,?,'una','openai','http://127.0.0.1','{}','active',?)`, channelID, "serving-"+channelID[:12], actorID); err != nil {
		t.Fatal(err)
	}
	// 手工插入的合成渠道也必须具备现役 Mirror owner 状态。
	if _, err := db.ExecContext(ctx, `INSERT INTO channel_mirror_state(channel_id,classification) VALUES(?,'ready')`, channelID); err != nil {
		t.Fatal(err)
	}
	verifier := &integrationUpstreamVerifier{}
	service, err := billing.NewAdminPricingService(repo, verifier)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Create(ctx, actor, integrationPricingInput(model), "建立 MySQL serving 演练", "idem-mysql-serving-create"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = db.ExecContext(context.Background(), "DELETE FROM outbox_events WHERE aggregate_type='channel_mapping' AND aggregate_id IN (SELECT id FROM channel_mappings WHERE model=?)", model)
		_, _ = db.ExecContext(context.Background(), "DELETE FROM channel_mappings WHERE model=?", model)
		_, _ = db.ExecContext(context.Background(), "DELETE FROM admin_command_receipts WHERE actor_user_id=?", actorID)
		_, _ = db.ExecContext(context.Background(), "DELETE FROM audit_logs WHERE actor_user_id=? AND resource_id=?", actorID, model)
		_, _ = db.ExecContext(context.Background(), "DELETE FROM model_pricing_revisions WHERE model=?", model)
		_, _ = db.ExecContext(context.Background(), "DELETE FROM model_pricing WHERE model=?", model)
		_, _ = db.ExecContext(context.Background(), "DELETE FROM channel_mirror_state WHERE channel_id=?", channelID)
		_, _ = db.ExecContext(context.Background(), "DELETE FROM upstream_channels WHERE id=?", channelID)
		_, _ = db.ExecContext(context.Background(), "DELETE FROM users WHERE id=?", actorID)
	}()
	mappingIDs := make([]string, 2)
	for index := range mappingIDs {
		mappingIDs[index], err = billing.NewID()
		if err != nil {
			t.Fatal(err)
		}
	}
	for index, mappingID := range mappingIDs {
		if _, err := db.ExecContext(ctx, `INSERT INTO channel_mappings(id,channel_id,model,channel_name,upstream_model,priority,weight,cost_ratio,status,desired_version,verification_evidence) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, mappingID, channelID, model, "channel-"+fmt.Sprint(index+1), "upstream-"+fmt.Sprint(index+1), index, 1, "1.0000", "active", 1, "{}"); err != nil {
			t.Fatal(err)
		}
	}

	gin.SetMode(gin.TestMode)
	handler := billing.NewAdminPricingHandler(service)
	router := gin.New()
	principal := func(c *gin.Context) {
		c.Set("admin_principal", adminauth.Principal{UserID: actor.UserID, Role: actor.Role, Assurance: adminauth.AssuranceStepUp})
		c.Next()
	}
	handler.RegisterRoutes(router.Group("/api/v1/admin"), principal, principal)

	marked := markPendingServingEvents(db, model, 2, 1)
	first := performServingRequest(t, router, model, false, 1, "MySQL 实机下架", "idem-mysql-serving-takedown")
	if first.Code != http.StatusMultiStatus {
		t.Fatalf("takedown status=%d body=%s", first.Code, first.Body.String())
	}
	waitForServingMarker(t, marked)
	var view billing.ServingCommandView
	if err := json.Unmarshal(first.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.State != "partially_applied" || !view.Converging || len(view.Mappings) != 2 {
		t.Fatalf("unexpected serving view: %+v", view)
	}
	pushed := 0
	for _, mapping := range view.Mappings {
		if mapping.Pushed {
			pushed++
		} else if mapping.ErrorCode != "MIRROR_PENDING" {
			t.Fatalf("unexpected pending mapping: %+v", mapping)
		}
	}
	if pushed != 1 {
		t.Fatalf("expected one pushed mapping, pushed=%d view=%+v", pushed, view)
	}
	replay := performServingRequest(t, router, model, false, 1, "MySQL 实机下架", "idem-mysql-serving-takedown")
	if replay.Code != http.StatusMultiStatus || replay.Body.String() != first.Body.String() {
		t.Fatalf("takedown replay status=%d body=%s first=%s", replay.Code, replay.Body.String(), first.Body.String())
	}
	stale := performServingRequest(t, router, model, false, 1, "过期修订冲突", "idem-mysql-serving-stale")
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale status=%d body=%s", stale.Code, stale.Body.String())
	}
	var eventCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox_events o JOIN channel_mappings m ON m.id=o.aggregate_id WHERE o.event_type='billing.channel_mirror.requested' AND m.model=?`, model).Scan(&eventCount); err != nil {
		t.Fatal(err)
	}
	if eventCount != 2 {
		t.Fatalf("stale command queued events: count=%d want=2", eventCount)
	}

	recovered := markPendingServingEvents(db, model, 3, 3)
	recovery := performServingRequest(t, router, model, true, 2, "MySQL 实机恢复", "idem-mysql-serving-recovery")
	if recovery.Code != http.StatusOK {
		t.Fatalf("recovery status=%d body=%s", recovery.Code, recovery.Body.String())
	}
	waitForServingMarker(t, recovered)
	var recoveryView billing.ServingCommandView
	if err := json.Unmarshal(recovery.Body.Bytes(), &recoveryView); err != nil {
		t.Fatal(err)
	}
	if recoveryView.State != "applied" || recoveryView.Converging || !recoveryView.Data.Serving || recoveryView.Data.Revision != 3 || len(recoveryView.Mappings) != 2 {
		t.Fatalf("unexpected recovery view: %+v", recoveryView)
	}
	for _, mapping := range recoveryView.Mappings {
		if !mapping.Pushed || mapping.ErrorCode != "" {
			t.Fatalf("unexpected recovered mapping: %+v", mapping)
		}
	}
	recoveryReplay := performServingRequest(t, router, model, true, 2, "MySQL 实机恢复", "idem-mysql-serving-recovery")
	if recoveryReplay.Code != http.StatusOK || recoveryReplay.Body.String() != recovery.Body.String() {
		t.Fatalf("recovery replay status=%d body=%s first=%s", recoveryReplay.Code, recoveryReplay.Body.String(), recovery.Body.String())
	}
	if verifier.calls != 2 {
		t.Fatalf("recovery replay repeated upstream verification: calls=%d want=2", verifier.calls)
	}
	// 故障触发器仅用于本轮专属空库，不在其他集成数据库安装。
	var databaseName string
	if err := db.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&databaseName); err != nil {
		t.Fatal(err)
	}
	if databaseName == "unaapi_model_onboarding" {
		t.Run("pricing_fanout_outbox_rollback_and_retry", func(t *testing.T) {
			if _, err := db.ExecContext(ctx, "UPDATE model_pricing SET v1_status='enabled' WHERE model=?", model); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, "UPDATE upstream_channels SET synced_version=desired_version WHERE id=?", channelID); err != nil {
				t.Fatal(err)
			}
			snapshot := func() [8]string {
				t.Helper()
				var state [8]string
				err := db.QueryRowContext(ctx, `SELECT p.revision,CAST(p.input_price AS CHAR),
				(SELECT SUM(desired_version) FROM channel_mappings WHERE model=p.model),
				(SELECT COUNT(*) FROM outbox_events o JOIN channel_mappings m ON m.id=o.aggregate_id WHERE m.model=p.model),
				(SELECT COUNT(*) FROM model_pricing_revisions WHERE model=p.model),
				(SELECT COUNT(*) FROM admin_command_receipts WHERE actor_user_id=?),
				(SELECT COUNT(*) FROM audit_logs WHERE actor_user_id=?),COALESCE(c.synced_version,0)
				FROM model_pricing p JOIN upstream_channels c ON c.id=? WHERE p.model=?`, actorID, actorID, channelID, model).
					Scan(&state[0], &state[1], &state[2], &state[3], &state[4], &state[5], &state[6], &state[7])
				if err != nil {
					t.Fatal(err)
				}
				return state
			}
			before := snapshot()
			var secondMapping string
			if err := db.QueryRowContext(ctx, "SELECT MAX(id) FROM channel_mappings WHERE model=?", model).Scan(&secondMapping); err != nil {
				t.Fatal(err)
			}
			trigger := "una_b_outbox_" + modelID[:12]
			if _, err := db.ExecContext(ctx, fmt.Sprintf(`CREATE TRIGGER %s BEFORE INSERT ON outbox_events FOR EACH ROW BEGIN
			IF NEW.aggregate_id='%s' AND NEW.event_type='billing.channel_mirror.requested' THEN
			SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='una-b-outbox-fault'; END IF; END`, trigger, secondMapping)); err != nil {
				t.Fatal(err)
			}
			defer db.ExecContext(context.Background(), "DROP TRIGGER IF EXISTS "+trigger)
			changed := integrationPricingInput(model)
			input, costInput, costOutput := "3.000000", "0.400000", "0.800000"
			changed.InputPrice, changed.CostInputPrice, changed.CostOutputPrice = &input, &costInput, &costOutput
			_, err := service.Update(ctx, actor, model, 3, changed, "实库价格扇出回滚", "idem-mysql-price-outbox-fault")
			if err == nil || !strings.Contains(err.Error(), "una-b-outbox-fault") {
				t.Fatalf("expected actual second-outbox fault: %v", err)
			}
			if after := snapshot(); after != before {
				t.Fatalf("partial price/outbox transaction: before=%v after=%v", before, after)
			}
			if _, err := db.ExecContext(ctx, "DROP TRIGGER "+trigger); err != nil {
				t.Fatal(err)
			}
			priceMarked := markPendingServingEvents(db, model, 2, 2)
			retried, err := service.Update(ctx, actor, model, 3, changed, "实库价格扇出回滚", "idem-mysql-price-outbox-fault")
			waitForServingMarker(t, priceMarked)
			if err != nil || retried.Revision != 4 {
				t.Fatalf("same-command recovery: %+v %v", retried, err)
			}
			if after := snapshot(); after[0] != "4" || after[2] != "8" || after[3] != "6" || after[4] != "4" || after[7] != "0" {
				t.Fatalf("incomplete price fanout recovery: %v", after)
			}
			replay, err := service.Update(ctx, actor, model, 3, changed, "实库价格扇出回滚", "idem-mysql-price-outbox-fault")
			if err != nil || replay.Revision != 4 || snapshot()[3] != "6" {
				t.Fatalf("price retry duplicated outbox: %+v %v", replay, err)
			}
		})
	}
}

func markPendingServingEvents(db *sql.DB, model string, expected, complete int) <-chan error {
	result := make(chan error, 1)
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			rows, err := db.QueryContext(context.Background(), `SELECT o.id FROM outbox_events o JOIN channel_mappings m ON m.id=o.aggregate_id WHERE o.event_type='billing.channel_mirror.requested' AND o.status='pending' AND m.model=? ORDER BY o.created_at ASC,o.id ASC`, model)
			if err != nil {
				result <- err
				return
			}
			var ids []string
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					result <- err
					return
				}
				ids = append(ids, id)
			}
			rowsErr := rows.Err()
			rows.Close()
			if rowsErr != nil {
				result <- rowsErr
				return
			}
			if len(ids) == expected {
				for _, id := range ids[:complete] {
					updated, err := db.ExecContext(context.Background(), "UPDATE outbox_events SET status='completed' WHERE id=? AND status='pending'", id)
					if err != nil {
						result <- err
						return
					}
					if affected, err := updated.RowsAffected(); err != nil || affected != 1 {
						result <- fmt.Errorf("complete mirror event %s: affected=%d err=%v", id, affected, err)
						return
					}
				}
				result <- nil
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		result <- fmt.Errorf("pending mirror events did not reach %d", expected)
	}()
	return result
}

func waitForServingMarker(t *testing.T, marked <-chan error) {
	t.Helper()
	select {
	case err := <-marked:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("mirror outcome marker timed out")
	}
}

func performServingRequest(t *testing.T, router http.Handler, model string, serving bool, revision uint64, reason, idempotencyKey string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"serving": serving, "expected_revision": revision, "reason": reason})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/admin/models/serving?model="+model, bytes.NewReader(raw))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Idempotency-Key", idempotencyKey)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func integrationPricingInput(model string) billing.AdminPricingInput {
	input, output := "1.000000", "2.000000"
	return billing.AdminPricingInput{Model: model, DisplayName: "Una MySQL Serving", Provider: "una", Type: billing.TypeText, Unit: billing.PerToken, InputPrice: &input, OutputPrice: &output, CacheHitRatio: "1.0000", Status: billing.PricingActive}
}
