package metrics

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestPrometheusHandlerExportsLowCardinalityAggregates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	collector := NewCollector()
	collector.Observe(`/api/v1/models/:model`, http.StatusOK, 2*time.Second)
	resources := func() ResourceSnapshot {
		return ResourceSnapshot{Goroutines: 7, HeapAllocBytes: 11, HeapInUseBytes: 13, SystemBytes: 17}
	}
	business := func(context.Context) (BusinessSnapshot, error) {
		return BusinessSnapshot{UnbilledRequests: 3, OldestUnbilledAgeSeconds: 601, PaidUncreditedOrders: 1, ChannelMirrorDrift: 2, IngestLastSuccessAgeSeconds: 45, ReferralIncomplete: 4, PreviousDayIncompleteAfter0030: 1, ReferralRetryBacklog: 2, ReferralManualReview: 3, ReferralManualReviewTotal: 9, WalletInvariantFailures: 1}, nil
	}
	router := gin.New()
	NewPrometheusHandler(collector, resources, business).RegisterRoutes(router)

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != prometheusContentType {
		t.Fatalf("metrics response: status=%d headers=%v", response.Code, response.Header())
	}
	body := response.Body.String()
	for _, expected := range []string{
		`unaapi_business_http_requests_total{route="/api/v1/models/:model"} 1`,
		"unaapi_business_snapshot_success 1",
		"unaapi_billing_unbilled_requests 3",
		"unaapi_payment_paid_uncredited_orders 1",
		"unaapi_channel_mirror_drift 2",
		"unaapi_referral_incomplete_settlements 4",
		"unaapi_referral_previous_day_incomplete_after_0030 1",
		"unaapi_referral_retry_backlog 2",
		"unaapi_referral_manual_review 3",
		"# TYPE unaapi_referral_manual_review_total counter",
		"unaapi_referral_manual_review_total 9",
		"unaapi_wallet_invariant_failures 1",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("missing %q in metrics body:\n%s", expected, body)
		}
	}
	for _, forbidden := range []string{"user_id", "email", "order_no", "api_key", "dsn", "password"} {
		if strings.Contains(strings.ToLower(body), forbidden) {
			t.Fatalf("metrics body leaked forbidden field %q: %s", forbidden, body)
		}
	}
}

func TestPrometheusHandlerMarksBusinessSnapshotFailureWithoutLeakingError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	provider := func(context.Context) (BusinessSnapshot, error) {
		return BusinessSnapshot{}, errors.New("dsn password SELECT user_id FROM wallets should stay private")
	}
	NewPrometheusHandler(NewCollector(), nil, provider).RegisterRoutes(router)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := response.Body.String()
	if !strings.Contains(body, "unaapi_business_snapshot_success 0") {
		t.Fatalf("snapshot failure metric missing: %s", body)
	}
	for _, forbidden := range []string{"password", "dsn", "select", "user_id", "wallets"} {
		if strings.Contains(strings.ToLower(body), forbidden) {
			t.Fatalf("snapshot error leaked %q: %s", forbidden, body)
		}
	}
}
