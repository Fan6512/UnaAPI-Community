package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/gin-gonic/gin"
)

type testPublicationVerifier struct{}

func (testPublicationVerifier) VerifyUpstreamModel(_ context.Context, _, upstream string) (string, error) {
	return "test-channel", nil
}

func (v testPublicationVerifier) ValidateUpstreamModelConfiguration(ctx context.Context, channel, upstream string) (string, error) {
	return v.VerifyUpstreamModel(ctx, channel, upstream)
}

type convergencePricingRepository struct {
	*Memory
	result VersionedModelPricing
}

func (r *convergencePricingRepository) ApplyPricingMutation(_ context.Context, _ PricingMutation) (VersionedModelPricing, error) {
	pending := 0
	if r.result.ServingResult != nil {
		for _, mapping := range r.result.ServingResult.Mappings {
			if !mapping.Pushed {
				pending++
			}
		}
	}
	return r.result, &ServingConvergenceError{Model: r.result.Pricing.Model, Pending: pending}
}

func TestAdminPricingHandlerCreateAndConflict(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, _ := NewAdminPricingService(NewMemory(), testPublicationVerifier{})
	handler := NewAdminPricingHandler(service)
	router := gin.New()
	read := func(c *gin.Context) {
		c.Set("admin_principal", adminauth.Principal{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: adminauth.AssuranceStepUp})
		c.Next()
	}
	handler.RegisterRoutes(router.Group("/api/v1/admin"), read, read)

	body := map[string]any{
		"model": "una-http", "display_name": "Una HTTP", "provider": "una", "type": "text", "pricing_unit": "per_token",
		"input_price": "1.000000", "output_price": "2.000000", "unit_price": nil, "cache_hit_ratio": "1.0000",
		"cost_input_price": "0.400000", "cost_output_price": "0.800000", "cost_unit_price": nil, "cost_cache_hit_ratio": nil,
		"status": "active", "reason": "建立 HTTP 价格",
		"channel_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "upstream_model": "una-http", "cost_ratio": "1.0000",
		"supports_streaming": true, "max_context": 8192, "api_format": "openai",
	}
	created := performAdminPricingRequest(t, router, http.MethodPost, "/api/v1/admin/models", body, "idem-http-create-0001")
	if created.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}

	body["display_name"] = "Una HTTP 2"
	body["expected_revision"] = 1
	updated := performAdminPricingRequest(t, router, http.MethodPatch, "/api/v1/admin/models/detail?model=una-http", body, "idem-http-update-0001")
	if updated.Code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", updated.Code, updated.Body.String())
	}

	stale := performAdminPricingRequest(t, router, http.MethodPatch, "/api/v1/admin/models/detail?model=una-http", body, "idem-http-update-0002")
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale status=%d body=%s", stale.Code, stale.Body.String())
	}
	var stalePayload map[string]any
	if err := json.Unmarshal(stale.Body.Bytes(), &stalePayload); err != nil {
		t.Fatal(err)
	}
	if got, ok := stalePayload["resource_version"].(float64); !ok || got != 2 {
		t.Fatalf("stale response resource_version=%v body=%s", stalePayload["resource_version"], stale.Body.String())
	}
}

func TestAdminPricingHandlerServingIdempotencyAndCAS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := NewMemory()
	service, _ := NewAdminPricingService(repo, testPublicationVerifier{})
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	if _, err := service.Create(context.Background(), actor, adminPricingTestInput("una-serving-http"), "建立下架测试", "idem-serving-create-0001"); err != nil {
		t.Fatal(err)
	}
	ratio, err := ParseRatio("1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateMapping(context.Background(), ChannelMapping{ChannelID: "channel-1", Model: "una-serving-http", ChannelName: "测试通道", UpstreamModel: "una-serving-http", Weight: 1, CostRatio: ratio, Status: MappingActive}); err != nil {
		t.Fatal(err)
	}
	handler := NewAdminPricingHandler(service)
	router := gin.New()
	principal := func(c *gin.Context) {
		c.Set("admin_principal", adminauth.Principal{UserID: actor.UserID, Role: actor.Role, Assurance: adminauth.AssuranceStepUp})
		c.Next()
	}
	handler.RegisterRoutes(router.Group("/api/v1/admin"), principal, principal)
	body := map[string]any{"serving": false, "expected_revision": 1, "reason": "紧急暂时下架"}
	first := performAdminPricingRequest(t, router, http.MethodPatch, "/api/v1/admin/models/serving?model=una-serving-http", body, "idem-serving-toggle-0001")
	if first.Code != http.StatusOK {
		t.Fatalf("serving status=%d body=%s", first.Code, first.Body.String())
	}
	replay := performAdminPricingRequest(t, router, http.MethodPatch, "/api/v1/admin/models/serving?model=una-serving-http", body, "idem-serving-toggle-0001")
	if replay.Code != http.StatusOK || replay.Body.String() != first.Body.String() {
		t.Fatalf("idempotent replay status=%d body=%s first=%s", replay.Code, replay.Body.String(), first.Body.String())
	}
	body["reason"] = "过期修订冲突"
	stale := performAdminPricingRequest(t, router, http.MethodPatch, "/api/v1/admin/models/serving?model=una-serving-http", body, "idem-serving-toggle-0002")
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale serving status=%d body=%s", stale.Code, stale.Body.String())
	}
	var stalePayload map[string]any
	if err := json.Unmarshal(stale.Body.Bytes(), &stalePayload); err != nil {
		t.Fatal(err)
	}
	if got, ok := stalePayload["resource_version"].(float64); !ok || got != 2 {
		t.Fatalf("stale serving resource_version=%v body=%s", stalePayload["resource_version"], stale.Body.String())
	}
}

func TestAdminPricingHandlerServingConvergenceStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	base := NewMemory()
	seed, _ := NewAdminPricingService(base, testPublicationVerifier{})
	created, err := seed.Create(context.Background(), actor, adminPricingTestInput("una-serving-convergence"), "建立收敛测试", "idem-serving-convergence-create")
	if err != nil {
		t.Fatal(err)
	}
	current, err := base.GetAdminPricing(context.Background(), created.Model)
	if err != nil {
		t.Fatal(err)
	}
	channelID := uint64(41)
	tests := []struct {
		name     string
		mappings []ServingMappingResult
		status   int
	}{
		{name: "all pending", mappings: []ServingMappingResult{{MappingID: "mapping-a", NewAPIChannelID: &channelID, ErrorCode: "MIRROR_PENDING"}}, status: http.StatusAccepted},
		{name: "partial", mappings: []ServingMappingResult{{MappingID: "mapping-a", NewAPIChannelID: &channelID, Pushed: true}, {MappingID: "mapping-b", ErrorCode: "MIRROR_PENDING"}}, status: http.StatusMultiStatus},
	}
	for index, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo := &convergencePricingRepository{Memory: base, result: VersionedModelPricing{Pricing: current.Pricing, Revision: created.Revision + 1, ServingResult: &ServingResult{State: "partially_applied", Mappings: test.mappings, Converging: true}}}
			service, err := NewAdminPricingService(repo, testPublicationVerifier{})
			if err != nil {
				t.Fatal(err)
			}
			handler := NewAdminPricingHandler(service)
			router := gin.New()
			principal := func(c *gin.Context) {
				c.Set("admin_principal", adminauth.Principal{UserID: actor.UserID, Role: actor.Role, Assurance: adminauth.AssuranceStepUp})
				c.Next()
			}
			handler.RegisterRoutes(router.Group("/api/v1/admin"), principal, principal)
			body := map[string]any{"serving": false, "expected_revision": created.Revision, "reason": "验证镜像收敛状态"}
			response := performAdminPricingRequest(t, router, http.MethodPatch, "/api/v1/admin/models/serving?model=una-serving-convergence", body, "idem-serving-convergence-"+string(rune('a'+index)))
			if response.Code != test.status {
				t.Fatalf("status=%d want=%d body=%s", response.Code, test.status, response.Body.String())
			}
			var payload ServingCommandView
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			if payload.State != "partially_applied" || !payload.Converging || len(payload.Mappings) != len(test.mappings) {
				t.Fatalf("unexpected payload: %+v", payload)
			}
		})
	}
}

func TestAdminPricingHandlerRetriesServingMirrorWithoutRevisionMutation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := NewMemory()
	service, _ := NewAdminPricingService(repo, testPublicationVerifier{})
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	created, err := service.Create(context.Background(), actor, adminPricingTestInput("una-serving-retry"), "建立重试测试", "idem-serving-retry-create")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetServing(context.Background(), actor, created.Model, created.Revision, false, "首次下架", "idem-serving-retry-original"); err != nil {
		t.Fatal(err)
	}
	principal := func(c *gin.Context) {
		c.Set("admin_principal", adminauth.Principal{UserID: actor.UserID, Role: actor.Role, Assurance: adminauth.AssuranceStepUp})
		c.Next()
	}
	router := gin.New()
	NewAdminPricingHandler(service).RegisterRoutes(router.Group("/api/v1/admin"), principal, principal)
	body := map[string]any{"model": created.Model, "serving": false, "original_idempotency_key": "idem-serving-retry-original", "reason": "重试未收敛映射"}
	response := performAdminPricingRequest(t, router, http.MethodPost, "/api/v1/admin/models/serving/retry", body, "idem-serving-retry-command")
	if response.Code != http.StatusOK {
		t.Fatalf("retry status=%d body=%s", response.Code, response.Body.String())
	}
	current, err := repo.GetAdminPricing(context.Background(), created.Model)
	if err != nil || current.Revision != created.Revision+1 || current.Pricing.Serving {
		t.Fatalf("retry must not mutate revision: current=%+v err=%v", current, err)
	}
}

func performAdminPricingRequest(t *testing.T, router http.Handler, method, path string, body any, idempotencyKey string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(method, path, bytes.NewReader(raw))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Idempotency-Key", idempotencyKey)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}
