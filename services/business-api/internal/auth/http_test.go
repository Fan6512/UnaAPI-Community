package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/captcha"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
	"github.com/gin-gonic/gin"
)

type recordingCaptchaProvider struct {
	err            error
	calls          int
	token          string
	remoteIP       string
	action         string
	idempotencyKey string
}

func (p *recordingCaptchaProvider) Verify(_ context.Context, token, remoteIP, action, idempotencyKey string) error {
	p.calls++
	p.token = token
	p.remoteIP = remoteIP
	p.action = action
	p.idempotencyKey = idempotencyKey
	return p.err
}

func TestVerifyCaptchaMarksContextOnlyAfterProviderSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	request := risk.RequestContext{RequestID: "req-123", IP: "203.0.113.8"}
	provider := &recordingCaptchaProvider{}
	handler := NewHandler(nil, provider)
	context, _ := gin.CreateTestContext(nil)
	context.Request = httptest.NewRequest("POST", "/", nil)

	if err := handler.verifyCaptcha(context, "verified-token", "login", &request); err != nil {
		t.Fatal(err)
	}
	if !request.CaptchaVerified {
		t.Fatal("successful server-side CAPTCHA verification did not mark the request")
	}
	if provider.calls != 1 || provider.token != "verified-token" || provider.remoteIP != request.IP || provider.action != "login" || provider.idempotencyKey != request.RequestID {
		t.Fatalf("unexpected provider call: %#v", provider)
	}
}

func TestVerifyCaptchaRejectsProviderFailureWithoutMarkingContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	request := risk.RequestContext{RequestID: "req-456", IP: "198.51.100.9"}
	provider := &recordingCaptchaProvider{err: captcha.ErrVerificationFailed}
	handler := NewHandler(nil, provider)
	context, _ := gin.CreateTestContext(nil)
	context.Request = httptest.NewRequest("POST", "/", nil)

	if err := handler.verifyCaptcha(context, "invalid-token", "register", &request); !errors.Is(err, ErrCaptchaRequired) {
		t.Fatalf("expected CAPTCHA_REQUIRED, got %v", err)
	}
	if request.CaptchaVerified {
		t.Fatal("failed provider verification marked the request as verified")
	}
	if provider.calls != 1 || provider.action != "register" {
		t.Fatalf("unexpected provider call: %#v", provider)
	}
}

func TestVerifyCaptchaWithoutTokenCannotSetVerifiedFlag(t *testing.T) {
	gin.SetMode(gin.TestMode)
	request := risk.RequestContext{}
	provider := &recordingCaptchaProvider{}
	handler := NewHandler(nil, provider)
	context, _ := gin.CreateTestContext(nil)
	context.Request = httptest.NewRequest("POST", "/", nil)

	if err := handler.verifyCaptcha(context, "", "register", &request); err != nil {
		t.Fatal(err)
	}
	if request.CaptchaVerified || provider.calls != 0 {
		t.Fatalf("empty token unexpectedly verified: request=%#v calls=%d", request, provider.calls)
	}
}

func TestChangePasswordHTTPRequiresAuthentication(t *testing.T) {
	router, _ := newAuthHTTPTestRouter(t)
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/auth/password", strings.NewReader(`{"current_password":"secure123","new_password":"strong456"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), "INVALID_TOKEN") {
		t.Fatalf("unexpected unauthenticated response: %d %s", response.Code, response.Body.String())
	}
}

func TestChangePasswordHTTPIgnoresClientUserIDAndDoesNotLeakSecrets(t *testing.T) {
	router, service := newAuthHTTPTestRouter(t)
	ctx := context.Background()
	attacker, err := service.Register(ctx, "owner@example.com", "secure123", "")
	if err != nil {
		t.Fatal(err)
	}
	victim, err := service.Register(ctx, "victim@example.com", "victim123", "")
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]string{"current_password": "secure123", "new_password": "strong456", "user_id": victim.User.ID}
	encoded, _ := json.Marshal(body)
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/auth/password", bytes.NewReader(encoded))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+attacker.AccessToken)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
	text := response.Body.String()
	if strings.Contains(text, "secure123") || strings.Contains(text, "strong456") || strings.Contains(strings.ToLower(text), "hash") {
		t.Fatalf("response leaked password material: %s", text)
	}
	if _, err := service.Login(ctx, attacker.User.Email, "strong456"); err != nil {
		t.Fatalf("authenticated user's password was not changed: %v", err)
	}
	if _, err := service.Login(ctx, victim.User.Email, "victim123"); err != nil {
		t.Fatalf("client-supplied user_id changed another user: %v", err)
	}
}

func TestChangePasswordHTTPMapsDomainErrors(t *testing.T) {
	router, service := newAuthHTTPTestRouter(t)
	pair, err := service.Register(context.Background(), "errors@example.com", "secure123", "")
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/auth/password", strings.NewReader(`{"current_password":"wrong123","new_password":"strong456"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+pair.AccessToken)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "INVALID_CURRENT_PASSWORD") || !strings.Contains(response.Body.String(), "当前密码不正确") {
		t.Fatalf("unexpected domain error response: %d %s", response.Code, response.Body.String())
	}
}

func TestRegisterHTTPAcceptsOptionalReferralCode(t *testing.T) {
	router, tracker := newAuthHTTPTestRouterWithTracker(t, &recordingReferralTracker{})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(`{"email":"referral@example.com","password":"secure123","referral_code":"invite-code"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
	if tracker.calls != 1 || tracker.referralCode != "invite-code" {
		t.Fatalf("referral code was not forwarded: %#v", tracker)
	}
}

func TestRegisterHTTPWithoutReferralCodeStillWorks(t *testing.T) {
	router, _ := newAuthHTTPTestRouter(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(`{"email":"noref@example.com","password":"secure123"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("unexpected response without referral code: %d %s", response.Code, response.Body.String())
	}
}

func newAuthHTTPTestRouter(t *testing.T) (*gin.Engine, *Service) {
	t.Helper()
	service := newTestService(t)
	router := gin.New()
	NewHandler(service, captcha.DisabledProvider{}).RegisterRoutes(router.Group("/api/v1/auth"))
	return router, service
}

func newAuthHTTPTestRouterWithTracker(t *testing.T, tracker ReferralTracker) (*gin.Engine, *recordingReferralTracker) {
	t.Helper()
	if tracker == nil {
		tracker = &recordingReferralTracker{}
	}
	recorder, ok := tracker.(*recordingReferralTracker)
	if !ok {
		t.Fatal("tracker must be *recordingReferralTracker in this test helper")
	}
	store := NewMemoryStore()
	service, err := NewService(store, store, Config{
		Issuer: "test", Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: time.Minute,
		RefreshTTL: time.Hour, BcryptCost: 4, Referral: recorder,
	})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	NewHandler(service, captcha.DisabledProvider{}).RegisterRoutes(router.Group("/api/v1/auth"))
	return router, recorder
}
