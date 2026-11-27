package isolation

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/gin-gonic/gin"
)

func TestP22PricingReadsRetainPersistentSwitchPhase(t *testing.T) {
	f := p22OpenImagePriceSwitch(t, false)
	view, err := f.prices.Get(f.ctx, f.input.Model)
	must(t, err)
	raw, _ := json.Marshal(view)
	var value map[string]any
	must(t, json.Unmarshal(raw, &value))
	if value["configuration_state"] != "pausing" || value["effective_revision"] != float64(f.published.Revision) {
		t.Fatalf("refresh lost persisted switch phase/effective revision: %s", raw)
	}
	page, err := f.prices.List(f.ctx, billing.AdminPricingQuery{Page: 1, PageSize: 20})
	must(t, err)
	raw, _ = json.Marshal(page)
	if !strings.Contains(string(raw), `"configuration_state":"pausing"`) {
		t.Fatalf("list refresh falsely hides active switch: %s", raw)
	}
}

func TestP22CompletedPriceSwitchHTTPRetryUsesOriginalReceipt(t *testing.T) {
	f := p22OpenImagePriceSwitch(t, true)
	router := p22PricingRouter(f)
	body := p22OriginalSwitchBody(t, f)
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/admin/models/detail?model="+f.input.Model, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Idempotency-Key", "p22-controlled-price-change-0001")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("same original HTTP price-switch command must replay after completion without new expected revision: %d %s", response.Code, response.Body.String())
	}
	var count int
	must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM admin_command_receipts WHERE command_scope='billing.pricing.switch' AND resource_id=?", f.input.Model).Scan(&count))
	if count != 1 {
		t.Fatal("HTTP retry created another switch owner")
	}
	current, err := f.repo.GetAdminPricing(f.ctx, f.input.Model)
	must(t, err)
	if current.Revision != f.published.Revision+1 {
		t.Fatal("HTTP replay appended another sales revision")
	}
}

func TestP22LostHTTPResponseRetryReactivatesOriginalPendingSwitch(t *testing.T) {
	f := p22OpenImagePriceSwitch(t, false)
	router := p22PricingRouter(f)
	body := p22OriginalSwitchBody(t, f)
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			recorded := httptest.NewRecorder()
			router.ServeHTTP(recorded, r)
			if recorded.Code != http.StatusAccepted {
				t.Errorf("original pending command status=%d body=%s", recorded.Code, recorded.Body.String())
			}
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		router.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	makeRequest := func() *http.Request {
		t.Helper()
		r, err := http.NewRequestWithContext(f.ctx, http.MethodPatch, server.URL+"/api/v1/admin/models/detail?model="+f.input.Model, strings.NewReader(body))
		must(t, err)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Idempotency-Key", "p22-controlled-price-change-0001")
		return r
	}
	response, err := http.DefaultClient.Do(makeRequest())
	if response != nil {
		response.Body.Close()
	}
	if err == nil {
		t.Fatal("synthetic lost response did not break HTTP connection")
	}
	var receipt string
	must(t, f.db.QueryRowContext(f.ctx, `SELECT active_price_operation_id FROM model_pricing WHERE model=?`, f.input.Model).Scan(&receipt))
	const exactEvents = `((event_type='billing.pricing_switch.advance' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.receipt_id'))=?) OR (event_type='billing.channel_mirror.requested' AND EXISTS(SELECT 1 FROM channel_mappings m WHERE m.id=outbox_events.aggregate_id AND m.model=? AND m.desired_version=CAST(JSON_UNQUOTE(JSON_EXTRACT(outbox_events.payload,'$.desired_version')) AS UNSIGNED))))`
	_, err = f.db.ExecContext(f.ctx, `UPDATE outbox_events SET status='dead_letter',attempts=3,last_error='synthetic mirror timeout' WHERE `+exactEvents, receipt, f.input.Model)
	must(t, err)
	response, err = http.DefaultClient.Do(makeRequest())
	must(t, err)
	response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("pending retry status=%d", response.StatusCode)
	}
	var dead, pending, owners int
	must(t, f.db.QueryRowContext(f.ctx, `SELECT COUNT(*) FROM outbox_events WHERE status='dead_letter' AND `+exactEvents, receipt, f.input.Model).Scan(&dead))
	must(t, f.db.QueryRowContext(f.ctx, `SELECT COUNT(*) FROM outbox_events WHERE status='pending' AND event_type='billing.pricing_switch.advance' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.receipt_id'))=?`, receipt).Scan(&pending))
	must(t, f.db.QueryRowContext(f.ctx, `SELECT COUNT(*) FROM admin_command_receipts WHERE command_scope='billing.pricing.switch' AND resource_id=?`, f.input.Model).Scan(&owners))
	if dead != 0 || pending != 1 || owners != 1 {
		t.Fatalf("same-key retry must resume original durable switch, receipt=%s dead=%d advancepending=%d owners=%d", receipt, dead, pending, owners)
	}
}

func p22PricingRouter(f p22Fixture) *gin.Engine {
	router := gin.New()
	identity := func(c *gin.Context) {
		c.Set("admin_principal", adminauth.Principal{UserID: f.actor.UserID, Role: "admin", Assurance: adminauth.AssuranceStepUp})
		c.Next()
	}
	billing.NewAdminPricingHandler(f.prices).RegisterRoutes(router.Group("/api/v1/admin"), identity, identity)
	return router
}

func p22OriginalSwitchBody(t *testing.T, f p22Fixture) string {
	t.Helper()
	input := f.input
	price := "0.400000"
	input.UnitPrice = &price
	raw, err := json.Marshal(struct {
		billing.AdminPricingInput
		ExpectedRevision uint64 `json:"expected_revision"`
		Reason           string `json:"reason"`
	}{input, f.published.Revision, "隔离受控图片改价"})
	must(t, err)
	return string(raw)
}
