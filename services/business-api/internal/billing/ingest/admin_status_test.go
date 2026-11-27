package ingest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/gin-gonic/gin"
)

type statusReaderStub struct {
	state State
	err   error
}

func (s statusReaderStub) ReadState(context.Context, string) (State, error) {
	return s.state, s.err
}

func TestAdminStatusReportsPersistedWatermarkWithoutCallingItLag(t *testing.T) {
	now := time.Date(2026, 9, 1, 1, 0, 0, 0, time.UTC)
	watermarkAt := now.Add(-45 * time.Second)
	lastSuccess := now.Add(-5 * time.Second)
	lastSweep := now.Add(-time.Hour)
	service, err := NewAdminStatusService(statusReaderStub{state: State{
		Source: DefaultSource, Watermark: &Cursor{CreatedAt: watermarkAt, ID: "log-42"},
		LastSuccess: &lastSuccess, LastSweep: &lastSweep,
	}})
	if err != nil {
		t.Fatal(err)
	}
	service.now = func() time.Time { return now }

	value, err := service.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !value.Initialized || value.Watermark == nil || value.Watermark.ID != "log-42" {
		t.Fatalf("unexpected status: %+v", value)
	}
	if value.WatermarkAgeSeconds == nil || *value.WatermarkAgeSeconds != 45 {
		t.Fatalf("unexpected watermark age: %+v", value.WatermarkAgeSeconds)
	}
	if value.LastSuccessAgeSeconds == nil || *value.LastSuccessAgeSeconds != 5 {
		t.Fatalf("unexpected success age: %+v", value.LastSuccessAgeSeconds)
	}
}

func TestAdminStatusTreatsMissingStateAsUninitialized(t *testing.T) {
	service, err := NewAdminStatusService(statusReaderStub{err: billing.ErrNotFound})
	if err != nil {
		t.Fatal(err)
	}
	value, err := service.Status(context.Background())
	if err != nil || value.Initialized || value.Source != DefaultSource {
		t.Fatalf("unexpected missing state result: %+v %v", value, err)
	}
}

func TestAdminStatusHandlerUsesReadGateAndNoStore(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, err := NewAdminStatusService(statusReaderStub{state: State{Source: DefaultSource}})
	if err != nil {
		t.Fatal(err)
	}
	gateCalls := 0
	router := gin.New()
	NewAdminStatusHandler(service).RegisterRoutes(router.Group("/api/v1/admin"), func(c *gin.Context) {
		gateCalls++
		c.Next()
	})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/admin/billing/ingest-status", nil))
	if response.Code != http.StatusOK || gateCalls != 1 {
		t.Fatalf("status=%d gate_calls=%d body=%s", response.Code, gateCalls, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" || !strings.Contains(response.Body.String(), `"source":"newapi"`) {
		t.Fatalf("unexpected response headers/body: %#v %s", response.Header(), response.Body.String())
	}
}

func TestAdminStatusHandlerReturnsSafeUnavailableError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, err := NewAdminStatusService(statusReaderStub{err: errors.New("database secret detail")})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	NewAdminStatusHandler(service).RegisterRoutes(router.Group("/api/v1/admin"), func(c *gin.Context) { c.Next() })
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/admin/billing/ingest-status", nil))
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "database secret detail") {
		t.Fatalf("unsafe error response: status=%d body=%s", response.Code, response.Body.String())
	}
}
