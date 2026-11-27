package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestTrustedClientMetadataAcceptsValidSignatureAndRejectsTamper(t *testing.T) {
	gin.SetMode(gin.TestMode)
	secret := "0123456789abcdef0123456789abcdef"
	router := gin.New()
	router.Use(requestID(), trustedClientMetadata(secret))
	router.GET("/", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ip": c.GetString("client_ip"), "ua": c.GetString("client_user_agent"), "device": c.GetString("client_device_id")})
	})
	makeRequest := func(ip, signature string) *httptest.ResponseRecorder {
		stamp := strconv.FormatInt(time.Now().Unix(), 10)
		requestID := "req-1"
		ua := "browser"
		device := "device"
		if signature == "" {
			signature = metadataSignature(secret, stamp, requestID, ip, ua, device)
		}
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-Request-ID", requestID)
		req.Header.Set("X-Una-Metadata-Timestamp", stamp)
		req.Header.Set("X-Una-Client-IP", ip)
		req.Header.Set("X-Una-Client-User-Agent", ua)
		req.Header.Set("X-Una-Client-Device-ID", device)
		req.Header.Set("X-Una-Metadata-Signature", signature)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	valid := makeRequest("203.0.113.9", "")
	if valid.Code != http.StatusOK || !strings.Contains(valid.Body.String(), "203.0.113.9") || !strings.Contains(valid.Body.String(), "device") {
		t.Fatalf("valid metadata rejected: %s", valid.Body.String())
	}
	tampered := makeRequest("203.0.113.10", metadataSignature(secret, strconv.FormatInt(time.Now().Unix(), 10), "req-1", "203.0.113.9", "browser", "device"))
	if strings.Contains(tampered.Body.String(), "203.0.113.10") {
		t.Fatalf("tampered metadata accepted: %s", tampered.Body.String())
	}
}
func metadataSignature(secret, timestamp, requestID, ip, ua, device string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strings.Join([]string{timestamp, requestID, ip, ua, device}, "\n")))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestTrustedClientMetadataAcceptsIndependentAdminSecret(t *testing.T) {
	gin.SetMode(gin.TestMode)
	consoleSecret := "0123456789abcdef0123456789abcdef"
	adminSecret := "abcdef0123456789abcdef0123456789"
	router := gin.New()
	router.Use(requestID(), trustedClientMetadata(consoleSecret, adminSecret))
	router.GET("/", func(c *gin.Context) { c.String(http.StatusOK, c.GetString("client_ip")) })
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Request-ID", "req-admin")
	req.Header.Set("X-Una-Metadata-Timestamp", stamp)
	req.Header.Set("X-Una-Client-IP", "203.0.113.20")
	req.Header.Set("X-Una-Metadata-Signature", metadataSignature(adminSecret, stamp, "req-admin", "203.0.113.20", "", ""))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "203.0.113.20" {
		t.Fatalf("admin metadata secret rejected: %s", rec.Body.String())
	}
}

func TestRequestIDReplacesUnsafeValue(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(requestID())
	router.GET("/", func(c *gin.Context) { c.String(http.StatusOK, c.GetString("request_id")) })
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Request-ID", "bad\r\nid")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Body.String() == "bad\r\nid" || len(rec.Body.String()) != 32 {
		t.Fatalf("unsafe request id not replaced: %q", rec.Body.String())
	}
}

func TestProductionRiskSecretsMustBeLongAndDistinct(t *testing.T) {
	goodA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	goodB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	goodC := "cccccccccccccccccccccccccccccccc"
	if err := validateProductionRiskSecrets(true, goodA, goodB, goodC); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, jwt, risk, metadata string }{
		{"short risk", goodA, "short", goodC},
		{"short metadata", goodA, goodB, "short"},
		{"reused secret", goodA, goodA, goodC},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateProductionRiskSecrets(true, tc.jwt, tc.risk, tc.metadata); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
	if err := validateProductionRiskSecrets(false, "", "", ""); err != nil {
		t.Fatalf("development should allow local fallback: %v", err)
	}
}

func TestProductionAdminSecretsMustBeLongAndDistinct(t *testing.T) {
	secrets := []string{
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		"cccccccccccccccccccccccccccccccc",
		"dddddddddddddddddddddddddddddddd",
		"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		"ffffffffffffffffffffffffffffffff",
		"gggggggggggggggggggggggggggggggg",
	}
	if err := validateProductionAdminSecrets(true, true, secrets...); err != nil {
		t.Fatal(err)
	}
	short := append([]string(nil), secrets...)
	short[3] = "short"
	if err := validateProductionAdminSecrets(true, true, short...); err == nil {
		t.Fatal("expected short Admin BFF secret rejection")
	}
	reused := append([]string(nil), secrets...)
	reused[4] = reused[0]
	if err := validateProductionAdminSecrets(true, true, reused...); err == nil {
		t.Fatal("expected reused administrator secret rejection")
	}
	if err := validateProductionAdminSecrets(false, true); err != nil {
		t.Fatalf("development should not require production secrets: %v", err)
	}
	if err := validateProductionAdminSecrets(true, false); err != nil {
		t.Fatalf("disabled administrator authentication should not require secrets: %v", err)
	}
}
