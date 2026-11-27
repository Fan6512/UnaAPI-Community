package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// structuredRequestLogger 统一输出可检索的 JSON 请求日志，不记录请求体、Token 或完整设备标识。
func structuredRequestLogger(logger *slog.Logger, hmacSecret []byte) gin.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}
	return func(c *gin.Context) {
		started := time.Now()
		c.Next()

		requestID := strings.TrimSpace(c.GetString("request_id"))
		clientIP := strings.TrimSpace(c.GetString("client_ip"))
		if clientIP == "" {
			clientIP = c.ClientIP()
		}
		path := c.FullPath()
		if path == "" {
			path = c.Request.URL.Path
		}
		event := strings.TrimSpace(c.GetString("log_event"))
		if event == "" {
			event = "http_request"
		}
		attrs := []any{
			"event", event,
			"request_id", requestID,
			"method", c.Request.Method,
			"path", path,
			"status", c.Writer.Status(),
			"business_code", strings.TrimSpace(c.GetString("business_code")),
			"latency_ms", time.Since(started).Milliseconds(),
			"client_ip", clientIP,
		}
		if deviceID := strings.TrimSpace(c.GetString("client_device_id")); deviceID != "" && len(hmacSecret) > 0 {
			attrs = append(attrs, "device_id_hash", shortHMAC(hmacSecret, deviceID))
		}
		if userID := strings.TrimSpace(c.GetString("user_id")); userID != "" {
			attrs = append(attrs, "user_id", userID)
		}
		status := c.Writer.Status()
		switch {
		case status >= 500:
			logger.ErrorContext(c.Request.Context(), "HTTP 请求完成", attrs...)
		case status >= 400:
			logger.WarnContext(c.Request.Context(), "HTTP 请求完成", attrs...)
		default:
			logger.InfoContext(c.Request.Context(), "HTTP 请求完成", attrs...)
		}
	}
}

func shortHMAC(secret []byte, value string) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(value))
	return hex.EncodeToString(mac.Sum(nil))[:16]
}
