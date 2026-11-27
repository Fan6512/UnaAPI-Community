package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestAdminMetricsHandlerUsesReadGateAndReturnsAggregateSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	collector := NewCollector()
	collector.Observe("/api/v1/models", http.StatusOK, 2*time.Millisecond)
	gateCalls := 0
	read := func(c *gin.Context) {
		gateCalls++
		c.Next()
	}
	router := gin.New()
	NewAdminHandler(collector).RegisterRoutes(router.Group("/api/v1/admin"), read)

	request := httptest.NewRequest(http.MethodGet, "/api/v1/admin/metrics", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK || gateCalls != 1 {
		t.Fatalf("metrics response: status=%d gate_calls=%d body=%s", response.Code, gateCalls, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("metrics cache control: %#v", response.Header())
	}
	body := response.Body.String()
	if !strings.Contains(body, `"/api/v1/models"`) || !strings.Contains(body, `"requests":1`) {
		t.Fatalf("metrics snapshot missing aggregate: %s", body)
	}
	for _, forbidden := range []string{"authorization", "api_key", "user_id", "request_body"} {
		if strings.Contains(strings.ToLower(body), forbidden) {
			t.Fatalf("metrics snapshot leaked %q: %s", forbidden, body)
		}
	}
}

func TestAdminMetricsHandlerReturnsOnlyNumericResourceSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	collector := NewCollector()
	resources := func() ResourceSnapshot {
		return ResourceSnapshot{
			Goroutines: 7, HeapAllocBytes: 11, HeapInUseBytes: 13, SystemBytes: 17,
			MySQLConnection: &MySQLPoolSnapshot{MaxOpenConnections: 25, OpenConnections: 3, InUse: 2, Idle: 1, WaitCount: 5, WaitDurationNanos: 19},
		}
	}
	router := gin.New()
	NewAdminHandler(collector, resources).RegisterRoutes(router.Group("/api/v1/admin"), func(c *gin.Context) { c.Next() })

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/admin/metrics", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("metrics response: status=%d body=%s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, expected := range []string{"\"goroutines\":7", "\"max_open_connections\":25", "\"wait_duration_nanos\":19"} {
		if !strings.Contains(body, expected) {
			t.Fatalf("resource snapshot missing %s: %s", expected, body)
		}
	}
	for _, forbidden := range []string{"dsn", "password", "authorization", "api_key", "query", "request_body"} {
		if strings.Contains(strings.ToLower(body), forbidden) {
			t.Fatalf("resource snapshot leaked %q: %s", forbidden, body)
		}
	}
}
