package main

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestStructuredRequestLoggerCapturesBusinessCodeWithoutRawDeviceID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	router := gin.New()
	router.Use(requestID(), func(c *gin.Context) {
		c.Set("client_ip", "203.0.113.8")
		c.Set("client_device_id", "raw-device-id")
		c.Next()
	}, structuredRequestLogger(logger, []byte("0123456789abcdef0123456789abcdef")))
	router.GET("/test", func(c *gin.Context) {
		c.Set("log_event", "auth.test")
		c.Set("business_code", "TEST_OK")
		c.Set("user_id", "user-1")
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	request := httptest.NewRequest(http.MethodGet, "/test", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d", response.Code)
	}
	logText := output.String()
	for _, expected := range []string{"auth.test", "TEST_OK", "203.0.113.8", "device_id_hash", "user-1"} {
		if !strings.Contains(logText, expected) {
			t.Fatalf("missing %q in structured log: %s", expected, logText)
		}
	}
	if strings.Contains(logText, "raw-device-id") {
		t.Fatalf("raw device ID leaked to structured log: %s", logText)
	}
}
