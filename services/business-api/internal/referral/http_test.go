package referral

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

type dailyReadFailureStore struct{ *MemoryStore }

func (s dailyReadFailureStore) ListDailySettlements(context.Context, string, int, *DailySettlementCursor) ([]DailySettlement, error) {
	return nil, errors.New("sql secret")
}

func TestDailySettlementsUseAuthenticatedInviterAndExposePersistedSnapshot(t *testing.T) {
	router, service := newReferralHTTPTestRouter(t, testReferralAuthMiddleware("inviter-a", "user"))
	store := service.repo.(*MemoryStore)
	store.dailySettlements["2026-09-19\x00invited-a"] = DailySettlement{
		ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", InvitedUserID: "invited-a", InviterUserID: "inviter-a",
		Date: "2026-09-19", RateBPS: 1250, Basis: 123456, Target: 15432, Applied: 15000,
		Status: DailyManualReview, LastError: DailyErrorTargetBelowApplied, PendingTransactionNo: "internal-secret", UpdatedAt: time.Date(2026, 9, 20, 1, 2, 3, 0, time.UTC),
	}
	store.dailySettlements["2026-09-19\x00invited-b"] = DailySettlement{
		ID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", InvitedUserID: "invited-b", InviterUserID: "inviter-b", Date: "2026-09-19", Status: DailySettled,
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/referral/daily-settlements?limit=1&user_id=inviter-b", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	items := payload["settlements"].([]any)
	if len(items) != 1 {
		t.Fatalf("settlements=%#v", items)
	}
	item := items[0].(map[string]any)
	if item["id"] != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || item["basis_amount"] != "12.3456" || item["rate_bps"] != float64(1250) || item["status"] != string(DailyManualReview) {
		t.Fatalf("settlement=%#v", item)
	}
	for _, forbidden := range []string{"invited_user_id", "inviter_user_id", "rule_version", "inviter_role", "pending_delta", "pending_transaction_no", "last_error"} {
		if _, leaked := item[forbidden]; leaked {
			t.Fatalf("internal field %q leaked: %#v", forbidden, item)
		}
	}
}

func TestDailySettlementsPaginationAndErrors(t *testing.T) {
	router, service := newReferralHTTPTestRouter(t, testReferralAuthMiddleware("inviter", "user"))
	store := service.repo.(*MemoryStore)
	for _, id := range []string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"} {
		store.dailySettlements[id] = DailySettlement{ID: id, InviterUserID: "inviter", Date: "2026-09-19", Status: DailySettled}
	}
	first := httptest.NewRecorder()
	router.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/api/v1/referral/daily-settlements?limit=1", nil))
	var payload struct {
		Settlements []struct {
			ID string `json:"id"`
		} `json:"settlements"`
		NextCursor string `json:"next_cursor"`
	}
	if first.Code != http.StatusOK || json.Unmarshal(first.Body.Bytes(), &payload) != nil || len(payload.Settlements) != 1 || payload.NextCursor == "" {
		t.Fatalf("first page=%d %s", first.Code, first.Body.String())
	}
	second := httptest.NewRecorder()
	router.ServeHTTP(second, httptest.NewRequest(http.MethodGet, "/api/v1/referral/daily-settlements?limit=1&cursor="+payload.NextCursor, nil))
	if second.Code != http.StatusOK || strings.Contains(second.Body.String(), payload.Settlements[0].ID) {
		t.Fatalf("second page=%d %s", second.Code, second.Body.String())
	}
	for path, code := range map[string]string{
		"/api/v1/referral/daily-settlements?limit=101":         "VALIDATION_ERROR",
		"/api/v1/referral/daily-settlements?cursor=not-valid!": "INVALID_CURSOR",
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), code) {
			t.Fatalf("path=%s status=%d body=%s", path, response.Code, response.Body.String())
		}
	}
}

func TestDailySettlementsEmptyAndStorageErrorContracts(t *testing.T) {
	emptyRouter, _ := newReferralHTTPTestRouter(t, testReferralAuthMiddleware("inviter", "user"))
	empty := httptest.NewRecorder()
	emptyRouter.ServeHTTP(empty, httptest.NewRequest(http.MethodGet, "/api/v1/referral/daily-settlements", nil))
	if empty.Code != http.StatusOK || !strings.Contains(empty.Body.String(), `"settlements":[]`) {
		t.Fatalf("empty=%d %s", empty.Code, empty.Body.String())
	}

	service, err := NewService(dailyReadFailureStore{MemoryStore: NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	NewHandler(service).RegisterRoutes(router.Group("/api/v1"), testReferralAuthMiddleware("inviter", "user"))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/referral/daily-settlements", nil))
	if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "INTERNAL_ERROR") || strings.Contains(response.Body.String(), "sql secret") {
		t.Fatalf("error=%d %s", response.Code, response.Body.String())
	}
}

func TestDailySettlementsRejectUnauthenticatedAndCorruptSnapshots(t *testing.T) {
	router, _ := newReferralHTTPTestRouter(t, func(c *gin.Context) { c.Next() })
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/referral/daily-settlements", nil))
	if response.Code != 401 || !strings.Contains(response.Body.String(), "INVALID_TOKEN") {
		t.Fatalf("auth=%d %s", response.Code, response.Body.String())
	}
	router, service := newReferralHTTPTestRouter(t, testReferralAuthMiddleware("owner", "user"))
	store := service.repo.(*MemoryStore)
	store.dailySettlements["corrupt"] = DailySettlement{ID: "corrupt", Date: "2026-09-19", InviterUserID: "owner", Status: "secret_corrupt_status"}
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/referral/daily-settlements", nil))
	if response.Code != 500 || !strings.Contains(response.Body.String(), "INTERNAL_ERROR") || strings.Contains(response.Body.String(), "secret_corrupt_status") {
		t.Fatalf("corruption=%d %s", response.Code, response.Body.String())
	}
}

func TestReferralMeRequiresAuthentication(t *testing.T) {
	router, _ := newReferralHTTPTestRouter(t, func(c *gin.Context) { c.Next() })
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/referral/me", nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
}

func TestReferralMeReturnsOverview(t *testing.T) {
	router, service := newReferralHTTPTestRouter(t, testReferralAuthMiddleware("user-id", "user"))
	if _, err := service.GetOverview(context.Background(), "user-id"); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/referral/me", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "invite_count") || !strings.Contains(response.Body.String(), "current_rule") {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
	for _, forbidden := range []string{"user_id", "agent_marked_by", "promo_max_discount_bps", "daily_withdraw_count_limit", "reversed_amount"} {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Fatalf("internal field %q leaked: %s", forbidden, response.Body.String())
		}
	}
}

func TestCommissionWithdrawalWriteRoutesAreRetired(t *testing.T) {
	cases := []struct{ role, method, path string }{
		{"user", http.MethodPost, "/api/v1/agent/withdrawals"},
		{"admin", http.MethodPost, "/api/v1/admin/referral/withdrawals/legacy/approve"},
		{"admin", http.MethodPost, "/api/v1/admin/referral/withdrawals/legacy/reject"},
		{"admin", http.MethodPost, "/api/v1/admin/referral/withdrawals/legacy/mark-paid"},
		{"admin", http.MethodPost, "/api/v1/admin/referral/withdrawals/legacy/recovery"},
	}
	for _, test := range cases {
		router, service := newReferralHTTPTestRouter(t, testReferralAuthMiddleware("actor", test.role))
		NewHandler(service).RegisterAdminRoutes(router.Group("/api/v1/admin"), func(c *gin.Context) { c.Next() }, func(c *gin.Context) { c.Next() })
		request := httptest.NewRequest(test.method, test.path, strings.NewReader(`{}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusGone || !strings.Contains(response.Body.String(), "COMMISSION_WITHDRAWAL_RETIRED") {
			t.Fatalf("path=%s response=%d %s", test.path, response.Code, response.Body.String())
		}
	}
}

func TestHistoricalCommissionAndWithdrawalReadsRemainAvailable(t *testing.T) {
	router, service := newReferralHTTPTestRouter(t, testReferralAuthMiddleware("agent-id", "user"))
	if _, err := service.GetOverview(context.Background(), "agent-id"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.MarkAgent(context.Background(), "agent-id", "admin-id", "test", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/referral/ledger/commission?limit=5", "/api/v1/agent/withdrawals"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("path=%s response=%d %s", path, response.Code, response.Body.String())
		}
	}
}

func newReferralHTTPTestRouter(t *testing.T, auth gin.HandlerFunc) (*gin.Engine, *Service) {
	t.Helper()
	service, err := NewService(NewMemoryStore())
	if err != nil {
		t.Fatal(err)
	}
	service.now = func() time.Time { return time.Date(2026, 8, 5, 10, 11, 12, 0, time.UTC) }
	router := gin.New()
	NewHandler(service).RegisterRoutes(router.Group("/api/v1"), auth)
	return router, service
}

func testReferralAuthMiddleware(userID, role string) gin.HandlerFunc {
	return func(c *gin.Context) { c.Set("user_id", userID); c.Set("user_role", role); c.Next() }
}

func TestAdminSessionReadRoutesPreserveWithdrawalWriteRetirement(t *testing.T) {
	router, service := newReferralHTTPTestRouter(t, testReferralAuthMiddleware("admin", "admin"))
	NewHandler(service).RegisterAdminReadRoutes(router.Group("/api/v1/admin"), func(c *gin.Context) {
		if c.GetHeader("X-Test-Admin") != "yes" {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Next()
	})
	for _, path := range []string{"/agents?role=agent&limit=20", "/withdrawals?limit=20"} {
		denied := httptest.NewRecorder()
		router.ServeHTTP(denied, httptest.NewRequest(http.MethodGet, "/api/v1/admin"+path, nil))
		if denied.Code != http.StatusForbidden {
			t.Fatalf("unguarded read: %d", denied.Code)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin"+path, nil)
		req.Header.Set("X-Test-Admin", "yes")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != http.StatusOK {
			t.Fatalf("read %s: %d %s", path, response.Code, response.Body.String())
		}
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPatch, "/api/v1/admin/withdrawals/legacy", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("unexpected new payout write: %d", response.Code)
	}
}
