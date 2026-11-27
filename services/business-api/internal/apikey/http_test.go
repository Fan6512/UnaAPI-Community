package apikey

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/gin-gonic/gin"
)

func TestAsyncHTTPContractDoesNotExposeSecretOrUpstreamState(t *testing.T) {
	repo := NewMemoryRepository()
	service := newTestService(t, repo, UnavailableDeliveryStore{})
	router := apiKeyTestRouter(service, "user-a")

	created := performAPIKeyRequest(router, http.MethodPost, "/api/v1/api-keys", `{"name":"default"}`)
	if created.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}
	body := created.Body.String()
	for _, forbidden := range []string{`"key"`, "raw_key", "sync_status", "newapi", "external_id"} {
		if strings.Contains(strings.ToLower(body), forbidden) {
			t.Fatalf("create leaked retired or sensitive field %q: %s", forbidden, body)
		}
	}
	var payload struct {
		APIKeyID    string `json:"api_key_id"`
		OperationID string `json:"operation_id"`
		StatusURL   string `json:"status_url"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.APIKeyID == "" || payload.OperationID == "" || payload.StatusURL != "/api/v1/api-keys/"+payload.APIKeyID {
		t.Fatalf("unexpected create payload: %+v", payload)
	}

	status := performAPIKeyRequest(router, http.MethodGet, payload.StatusURL, "")
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"operation_status":"pending"`) {
		t.Fatalf("status response=%d body=%s", status.Code, status.Body.String())
	}
	if strings.Contains(status.Body.String(), "sync_status") || strings.Contains(status.Body.String(), "newapi") {
		t.Fatalf("status leaked internal state: %s", status.Body.String())
	}

	revoked := performAPIKeyRequest(router, http.MethodDelete, payload.StatusURL, "")
	if revoked.Code != http.StatusAccepted || !strings.Contains(revoked.Body.String(), `"operation_status":"revocation_pending"`) {
		t.Fatalf("revoke response=%d body=%s", revoked.Code, revoked.Body.String())
	}
}

func TestConsumeHTTPIsNoStoreAndReturnsSecretOnce(t *testing.T) {
	now := time.Date(2026, 7, 14, 1, 0, 0, 0, time.UTC)
	repo := NewMemoryRepository()
	key := activateMemoryKey(t, repo, now)
	delivery := &fakeDeliveryStore{secrets: map[string][]byte{key.ID: []byte("sk-una-once")}}
	service := newTestService(t, repo, delivery)
	service.now = func() time.Time { return now }
	router := apiKeyTestRouter(service, key.UserID)
	path := "/api/v1/api-keys/" + key.ID + "/secret/consume"

	first := performAPIKeyRequest(router, http.MethodPost, path, "")
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), "sk-una-once") {
		t.Fatalf("first consume=%d body=%s", first.Code, first.Body.String())
	}
	assertNoStoreHeaders(t, first)
	second := performAPIKeyRequest(router, http.MethodPost, path, "")
	if second.Code != http.StatusConflict || strings.Contains(second.Body.String(), "sk-una-once") {
		t.Fatalf("second consume=%d body=%s", second.Code, second.Body.String())
	}
	assertNoStoreHeaders(t, second)
}

func TestConsumeMissingDeliveryReturnsRecoveryAccepted(t *testing.T) {
	now := time.Date(2026, 7, 14, 1, 0, 0, 0, time.UTC)
	repo := NewMemoryRepository()
	key := activateMemoryKey(t, repo, now)
	service := newTestService(t, repo, &fakeDeliveryStore{secrets: make(map[string][]byte)})
	service.now = func() time.Time { return now }
	recorder := performAPIKeyRequest(apiKeyTestRouter(service, key.UserID), http.MethodPost, "/api/v1/api-keys/"+key.ID+"/secret/consume", "")
	if recorder.Code != http.StatusAccepted || !strings.Contains(recorder.Body.String(), "SECRET_RECOVERY_PENDING") {
		t.Fatalf("recovery response=%d body=%s", recorder.Code, recorder.Body.String())
	}
	assertNoStoreHeaders(t, recorder)
}

func TestStatusHTTPHidesOtherUsersAPIKey(t *testing.T) {
	repo := NewMemoryRepository()
	service := newTestService(t, repo, UnavailableDeliveryStore{})
	created, err := service.Create(context.Background(), "user-a", "default")
	if err != nil {
		t.Fatal(err)
	}
	recorder := performAPIKeyRequest(apiKeyTestRouter(service, "user-b"), http.MethodGet, "/api/v1/api-keys/"+created.APIKey.ID, "")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("cross-owner status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func apiKeyTestRouter(service *Service, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	middleware := func(c *gin.Context) {
		c.Set("auth_user", auth.User{ID: userID})
		c.Next()
	}
	NewHandler(service).RegisterRoutes(router.Group("/api/v1/api-keys"), middleware)
	return router
}

func performAPIKeyRequest(router http.Handler, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

func assertNoStoreHeaders(t *testing.T, recorder *httptest.ResponseRecorder) {
	t.Helper()
	for key, want := range map[string]string{
		"Cache-Control":          "no-store, no-cache, must-revalidate",
		"Pragma":                 "no-cache",
		"Referrer-Policy":        "no-referrer",
		"X-Content-Type-Options": "nosniff",
	} {
		if got := recorder.Header().Get(key); got != want {
			t.Fatalf("%s=%q want %q", key, got, want)
		}
	}
}
