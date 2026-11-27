package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

type riskCommandRecorder struct {
	*risk.MemoryStore
	commands []risk.EventCommand
}

func (r *riskCommandRecorder) ApplyRiskEventCommand(_ context.Context, command risk.EventCommand) (risk.Event, error) {
	r.commands = append(r.commands, command)
	return risk.Event{ID: command.EventID}, nil
}

func TestAdminReferralAndRiskWriteBoundaries(t *testing.T) {
	now := time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)
	secret := bytes.Repeat([]byte{7}, 32)
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{3}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	accounts := adminauth.NewMemoryStore()
	accounts.AddAccount(adminauth.Account{ID: "admin", Role: "admin", Status: "active", TokenVersion: 1})
	accounts.AddAccount(adminauth.Account{ID: "viewer", Role: "viewer", Status: "active", TokenVersion: 1})
	accounts.Permissions["viewer"] = map[adminauth.Permission]adminauth.PermissionGrant{adminauth.PermLogsRead: {Permission: adminauth.PermLogsRead}}
	sessions, err := adminauth.NewService(accounts, accounts, accounts, adminauth.Config{JWTSecret: secret, ChallengeHMAC: secret, RecoveryHMAC: secret, Keyring: ring, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	auth := adminauth.NewHandler(sessions, accounts)
	referrals, err := referral.NewService(referral.NewMemoryStore())
	if err != nil {
		t.Fatal(err)
	}
	recorder := &riskCommandRecorder{MemoryStore: risk.NewMemoryStore()}
	risks, err := risk.NewAdminService(recorder, recorder)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	referralHandler := referral.NewHandler(referrals)
	// Mirrors production registration; user middleware must never grant Admin access.
	referralHandler.RegisterRoutes(router.Group("/api/v1"), func(c *gin.Context) { c.Set("user_id", "forged-user"); c.Set("user_role", "admin"); c.Next() })
	referralHandler.RegisterAdminRoutes(router.Group("/api/v1/admin"), auth.Require("admin", false), auth.Require("admin", true))
	risk.NewAdminHandler(risks).RegisterRoutes(router.Group("/api/v1/admin"), auth.RequirePermission(adminauth.PermLogsRead), auth.RequirePermissionStepUp(adminauth.PermRiskWrite))

	for _, tc := range []struct {
		name, subject, issuer, audience, assurance string
		age                                        time.Duration
		status                                     int
	}{
		{"anonymous", "", "", "", "", 0, http.StatusUnauthorized},
		{"user_jwt_with_admin_role", "admin", "unaapi-business-api", "una-console", "step_up", 0, http.StatusUnauthorized},
		{"viewer", "viewer", "unaapi-admin", "una-admin", "step_up", 0, http.StatusForbidden},
		{"mfa_without_step_up", "admin", "unaapi-admin", "una-admin", "mfa", 0, http.StatusForbidden},
		{"expired_step_up", "admin", "unaapi-admin", "una-admin", "step_up", 6 * time.Minute, http.StatusForbidden},
		{"fresh_admin", "admin", "unaapi-admin", "una-admin", "step_up", 0, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := ""
			if tc.subject != "" {
				role := "admin"
				if tc.subject == "viewer" {
					role = "viewer"
				}
				token, err = jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": tc.subject, "iss": tc.issuer, "aud": tc.audience, "role": role, "token_version": 1, "assurance": tc.assurance, "auth_time": now.Add(-tc.age).Unix(), "exp": now.Add(time.Minute).Unix()}).SignedString(secret)
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, route := range []struct{ path, body string }{
				{"/api/v1/admin/referral/profiles/target/mark-agent", `{"reason":"manual review"}`},
				{"/api/v1/admin/risk/events/action", `{"id":1,"expected_version":1,"action":"accept","reason":"manual review"}`},
			} {
				request := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(route.body))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Authorization", "Bearer "+token)
				response := httptest.NewRecorder()
				router.ServeHTTP(response, request)
				if response.Code != tc.status {
					t.Fatalf("%s: %d %s", route.path, response.Code, response.Body.String())
				}
				if tc.age > 0 && !strings.Contains(response.Body.String(), "STEP_UP_REQUIRED") {
					t.Fatal(response.Body.String())
				}
			}
		})
	}
	if len(recorder.commands) != 1 || recorder.commands[0].Actor.UserID != "admin" || recorder.commands[0].Actor.Assurance != "step_up" {
		t.Fatalf("commands: %#v", recorder.commands)
	}
	profiles, err := referrals.AdminProfiles(context.Background(), referral.ProfileFilter{})
	if err != nil || len(profiles) != 1 || profiles[0].AgentMarkedBy == nil || *profiles[0].AgentMarkedBy != "admin" {
		t.Fatalf("profiles: %#v %v", profiles, err)
	}
}
