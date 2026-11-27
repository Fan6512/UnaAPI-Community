package adminauth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

func TestAdminRoutesReturnChallengeAndRejectAnonymousMe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, _, _ := testService(t, false)
	router := gin.New()
	NewHandler(service).RegisterRoutes(router.Group("/api/v1/admin/auth"))

	body, err := json.Marshal(map[string]string{"email": "admin@una.test", "password": "InitialPass123"})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/auth/login", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "mfa_enrollment") || strings.Contains(response.Body.String(), "access_token") {
		t.Fatalf("login response: %d %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("login cache control: %#v", response.Header())
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/auth/me", nil)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("anonymous me: %d %#v", response.Code, response.Header())
	}
}

func TestUserTokenCannotAccessAdminRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, _, now := testService(t, false)
	router := gin.New()
	NewHandler(service).RegisterRoutes(router.Group("/api/v1/admin/auth"))

	claims := jwt.RegisteredClaims{
		Issuer:    "unaapi-business-api",
		Subject:   "admin-1",
		Audience:  jwt.ClaimStrings{"una-console"},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(10 * time.Minute)),
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(service.config.JWTSecret)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/admin/auth/me", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), "INVALID_ADMIN_SESSION") {
		t.Fatalf("user token response: %d %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("user token cache control: %#v", response.Header())
	}
}

func TestPermissionMiddlewareEnforcesViewerGrantAndStepUpFreshness(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, store, now := testService(t, false)
	viewerID := "11111111111111111111111111111111"
	store.AddAccount(Account{ID: viewerID, Email: "viewer@una.test", Role: "viewer", Status: "active", TokenVersion: 1})
	store.Permissions[viewerID] = map[Permission]PermissionGrant{PermLogsRead: {Permission: PermLogsRead, GrantedBy: "admin-1", GrantedAt: now}}
	handler := NewHandler(service, store)
	router := gin.New()
	router.GET("/logs", handler.RequirePermission(PermLogsRead), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	router.POST("/pricing", handler.RequirePermissionStepUp(PermPricingWrite), func(c *gin.Context) { c.Status(http.StatusNoContent) })

	viewer, err := service.issueAccess(store.Accounts[viewerID], AssuranceMFA, now)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/logs", nil)
	request.Header.Set("Authorization", "Bearer "+viewer)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("granted viewer read: %d %s", response.Code, response.Body.String())
	}

	delete(store.Permissions, viewerID)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("ungranted viewer read: %d %s", response.Code, response.Body.String())
	}

	admin := store.Accounts["admin-1"]
	mfaToken, err := service.issueAccess(admin, AssuranceMFA, now)
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodPost, "/pricing", nil)
	request.Header.Set("Authorization", "Bearer "+mfaToken)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "STEP_UP_REQUIRED") {
		t.Fatalf("mfa assurance must require step-up: %d %s", response.Code, response.Body.String())
	}

	staleToken, err := service.issueAccess(admin, AssuranceStepUp, now.Add(-service.config.StepUpTTL-time.Second))
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodPost, "/pricing", nil)
	request.Header.Set("Authorization", "Bearer "+staleToken)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "STEP_UP_REQUIRED") {
		t.Fatalf("stale step-up must be rejected: %d %s", response.Code, response.Body.String())
	}

	freshToken, err := service.issueAccess(admin, AssuranceStepUp, now)
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodPost, "/pricing", nil)
	request.Header.Set("Authorization", "Bearer "+freshToken)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("fresh step-up should pass: %d %s", response.Code, response.Body.String())
	}
}
