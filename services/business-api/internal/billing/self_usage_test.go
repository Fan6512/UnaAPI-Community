package billing

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/gin-gonic/gin"
)

type selfUsageFixture struct {
	users map[string][]SelfUsage
	err   error
	calls int
}

func (r *selfUsageFixture) ListSelfUsage(_ context.Context, userID string, limit int, cursor *LogCursor) ([]SelfUsage, error) {
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	var result []SelfUsage
	for _, item := range r.users[userID] {
		if cursor != nil && !(item.CreatedAt.Before(cursor.CreatedAt) || (item.CreatedAt.Equal(cursor.CreatedAt) && item.ID < cursor.ID)) {
			continue
		}
		result = append(result, item)
		if len(result) == limit {
			break
		}
	}
	return result, nil
}

func selfUsageRouter(repo SelfUsageRepository, owner string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	NewSelfUsageHandler(repo).RegisterRoutes(router.Group("/api/v1/wallet"), func(c *gin.Context) {
		if owner != "" {
			c.Set("auth_user", auth.User{ID: owner, Role: "user"})
		}
		c.Next()
	})
	return router
}

func usageGET(router http.Handler, suffix string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/wallet/usage"+suffix, nil))
	return response
}

func TestSelfUsageOwnRecordsAndPagination(t *testing.T) {
	at := time.Date(2026, 10, 20, 1, 0, 0, 0, time.UTC)
	charge := "0.0029"
	repo := &selfUsageFixture{users: map[string][]SelfUsage{
		"alice": {{ID: "alice-new-log", Model: "public-model", CreatedAt: at, Cost: "0.002910", ChargedAmount: &charge, IsBilled: true}, {ID: "alice-old-log", Model: "older-model", CreatedAt: at.Add(-time.Second)}},
		"bob":   {{ID: "bob-log", Model: "bob-private-model", CreatedAt: at}},
	}}
	router := selfUsageRouter(repo, "alice")
	response := usageGET(router, "?limit=1&user_id=bob")
	if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
	var page struct {
		Usage  []SelfUsage `json:"usage"`
		Cursor string      `json:"next_cursor"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Usage) != 1 || page.Usage[0].Model != "public-model" || page.Usage[0].Cost != "0.002910" || *page.Usage[0].ChargedAmount != charge || page.Cursor == "" {
		t.Fatalf("wrong page: %+v", page)
	}
	if strings.Contains(response.Body.String(), "alice-new-log") || strings.Contains(response.Body.String(), "bob-private-model") || page.Usage[0].RequestIDDisplay == "" {
		t.Fatalf("private identifiers leaked: %s", response.Body.String())
	}
	response = usageGET(router, "?limit=1&cursor="+page.Cursor)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "older-model") || strings.Contains(response.Body.String(), "public-model") {
		t.Fatalf("wrong second page: %s", response.Body.String())
	}
	bob := usageGET(selfUsageRouter(repo, "bob"), "?user_id=alice")
	if bob.Code != 200 || strings.Contains(bob.Body.String(), "public-model") || !strings.Contains(bob.Body.String(), "bob-private-model") {
		t.Fatalf("cross-user leak: %s", bob.Body.String())
	}
}

func TestSelfUsageRejectsUnauthenticatedAndBadPagination(t *testing.T) {
	repo := &selfUsageFixture{}
	if got := usageGET(selfUsageRouter(repo, ""), ""); got.Code != 401 || repo.calls != 0 {
		t.Fatalf("unauthenticated read: %d", got.Code)
	}
	router := selfUsageRouter(repo, "alice")
	for _, query := range []string{"?limit=0", "?limit=-1", "?limit=101", "?limit=bad", "?limit=", "?cursor=bad", "?cursor=" + strings.Repeat("a", 513), "?cursor=" + base64.RawURLEncoding.EncodeToString([]byte(`{"ID":"bob"}`))} {
		if got := usageGET(router, query); got.Code != 400 {
			t.Fatalf("query %q returned %d", query, got.Code)
		}
	}
	if repo.calls != 0 {
		t.Fatal("invalid requests reached storage")
	}
	if got := usageGET(router, "?limit=100"); got.Code != 200 || !strings.Contains(got.Body.String(), `"usage":[]`) {
		t.Fatalf("empty read: %s", got.Body.String())
	}
}

func TestSelfUsageDoesNotLeakStorageErrors(t *testing.T) {
	repo := &selfUsageFixture{err: errors.New("sensitive connection detail")}
	got := usageGET(selfUsageRouter(repo, "alice"), "")
	if got.Code != 500 || strings.Contains(got.Body.String(), "sensitive") {
		t.Fatalf("error leaked: %s", got.Body.String())
	}
}
