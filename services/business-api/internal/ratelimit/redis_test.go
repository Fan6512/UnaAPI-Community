package ratelimit

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func TestFixedWindowAndRetryAfter(t *testing.T) {
	server := miniredis.RunT(t)
	limiter, err := New(redis.NewClient(&redis.Options{Addr: server.Addr()}), "test")
	if err != nil {
		t.Fatal(err)
	}
	first, err := limiter.Take(context.Background(), "ip:127.0.0.1", 1, 30)
	if err != nil || !first.Allowed {
		t.Fatalf("first request: %+v %v", first, err)
	}
	second, err := limiter.Take(context.Background(), "ip:127.0.0.1", 1, 30)
	if err != nil || second.Allowed || second.RetryAfter <= 0 {
		t.Fatalf("second request: %+v %v", second, err)
	}
}

func TestFixedWindowConcurrentRequestsRespectLimit(t *testing.T) {
	server := miniredis.RunT(t)
	limiter, err := New(redis.NewClient(&redis.Options{Addr: server.Addr()}), "concurrent")
	if err != nil {
		t.Fatal(err)
	}
	const total, limit = 1000, 100
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, callErr := limiter.Take(context.Background(), "same-key", limit, 60)
			if callErr != nil {
				t.Errorf("concurrent take: %v", callErr)
				return
			}
			if result.Allowed {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != limit {
		t.Fatalf("allowed requests = %d, want %d", allowed, limit)
	}
}

func TestMiddlewareWritesRetryAfter(t *testing.T) {
	server := miniredis.RunT(t)
	limiter, _ := New(redis.NewClient(&redis.Options{Addr: server.Addr()}), "test")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Middleware(limiter, 1, 30, func(*gin.Context) string { return "same" }))
	r.GET("/", func(c *gin.Context) { c.Status(204) })
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if i == 1 && (w.Code != 429 || w.Header().Get("Retry-After") == "") {
			t.Fatalf("response %d: %d %q", i, w.Code, w.Header().Get("Retry-After"))
		}
	}
}

func TestMiddlewareFailsClosedWhenRedisUnavailable(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	limiter, err := New(client, "failure")
	if err != nil {
		t.Fatal(err)
	}
	server.Close()

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Middleware(limiter, 1, 30, func(*gin.Context) string { return "same" }))
	r.GET("/", func(c *gin.Context) { c.Status(204) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 500 {
		t.Fatalf("unavailable Redis status = %d, want 500", w.Code)
	}
	if strings.Contains(strings.ToLower(w.Body.String()), "redis") || strings.Contains(strings.ToLower(w.Body.String()), "dial") {
		t.Fatalf("internal Redis error leaked: %s", w.Body.String())
	}
}
