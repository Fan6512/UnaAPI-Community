package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestCORSAllowsAdminMutationMethods(t *testing.T) {
	handler := cors("http://console.test")
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/admin/settings/admin-permissions", nil)
	req.Header.Set("Origin", "http://console.test")
	req.Header.Set("Access-Control-Request-Method", http.MethodPut)
	rec := httptest.NewRecorder()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	handler(c)
	if c.Writer.Status() != http.StatusNoContent {
		t.Fatalf("preflight status=%d", c.Writer.Status())
	}
	if !strings.Contains(rec.Header().Get("Access-Control-Allow-Methods"), "PUT") {
		t.Fatal("PUT is not allowed by CORS")
	}
}
