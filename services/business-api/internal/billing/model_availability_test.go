package billing

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/gin-gonic/gin"
)

type modelAvailabilityFixture struct {
	items []ModelAvailability
	err   error
	calls int
}

func (r *modelAvailabilityFixture) ListModelAvailability(context.Context) ([]ModelAvailability, error) {
	r.calls++
	return append([]ModelAvailability(nil), r.items...), r.err
}

func availabilityRouter(repo ModelAvailabilityRepository, authenticated bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	NewModelAvailabilityHandler(repo).RegisterRoutes(router.Group("/api/v1"), func(c *gin.Context) {
		if authenticated {
			c.Set("auth_user", auth.User{ID: "synthetic-owner", Role: "user"})
		}
		c.Next()
	})
	return router
}

func TestModelAvailabilitySafeConfigurationStates(t *testing.T) {
	repo := &modelAvailabilityFixture{items: []ModelAvailability{
		{Model: "ready", Serving: true, HasPricing: true, HasSyncedChannel: true, RuntimeStatus: "PASS"},
		{Model: "paused", Serving: false, HasPricing: true, HasSyncedChannel: true},
		{Model: "missing-price", Serving: true, HasSyncedChannel: true},
		{Model: "unsynced", Serving: true, HasPricing: true},
	}}
	router := availabilityRouter(repo, true)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/model-status?serving=true&input_price=0", strings.NewReader(`{"model":"paused","serving":true}`))
	router.ServeHTTP(response, request)
	if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
	var body struct {
		Data []ModelAvailability `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 4 {
		t.Fatalf("lost configured models: %+v", body.Data)
	}
	for i, want := range []struct{ state, reason string }{{"ready", "CONFIGURED"}, {"paused", "PAUSED"}, {"unavailable", "PRICING_MISSING"}, {"unavailable", "NO_SYNCED_CHANNEL"}} {
		got := body.Data[i]
		if got.ConfigurationStatus != want.state || got.Reason != want.reason || got.RuntimeStatus != "unverified" {
			t.Fatalf("wrong state: %+v", got)
		}
	}
	for _, forbidden := range []string{"Serving", "HasPricing", "HasSyncedChannel", "input_price", "provider", "credential"} {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Fatalf("internal field leaked: %s", forbidden)
		}
	}
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/model-status", strings.NewReader(`{"serving":true}`)))
	if response.Code != 404 || repo.calls != 1 {
		t.Fatal("read-only endpoint accepted a write")
	}
}

func TestModelAvailabilityAuthenticationAndErrors(t *testing.T) {
	repo := &modelAvailabilityFixture{}
	response := httptest.NewRecorder()
	availabilityRouter(repo, false).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/model-status", nil))
	if response.Code != 401 || repo.calls != 0 {
		t.Fatal("unauthenticated read reached repository")
	}
	repo.err = errors.New("secret database detail")
	response = httptest.NewRecorder()
	availabilityRouter(repo, true).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/model-status", nil))
	if response.Code != 500 || strings.Contains(response.Body.String(), "secret") {
		t.Fatal("storage error leaked")
	}
}

func TestModelAvailabilityMemoryCannotInventChannelReadiness(t *testing.T) {
	repo := NewMemory()
	price := Price(0)
	repo.pricing["visible"] = ModelPricing{Model: "visible", Status: PricingActive, V1Status: V1Enabled, Serving: true, Unit: PerToken, InputPrice: &price, OutputPrice: &price}
	repo.pricing["candidate"] = ModelPricing{Model: "candidate", Status: PricingActive, V1Status: V1Candidate}
	items, err := repo.ListModelAvailability(context.Background())
	if err != nil || len(items) != 1 || !items[0].HasPricing || items[0].HasSyncedChannel {
		t.Fatalf("memory readiness invented: %+v %v", items, err)
	}
}
