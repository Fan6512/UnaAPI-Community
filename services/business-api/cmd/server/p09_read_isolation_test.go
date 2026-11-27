package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/captcha"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	"github.com/gin-gonic/gin"
)

// This fixture uses synthetic users and in-memory writes, never production funds.
func TestP09ReadIsolationWithNormalUserTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	store := auth.NewMemoryStore()
	login, err := auth.NewService(store, store, auth.Config{
		Issuer: "p09-local", Secret: []byte("synthetic-p09-signing-secret-32-bytes"),
		AccessTTL: time.Minute, RefreshTTL: time.Hour, BcryptCost: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	keys, err := apikey.NewService(apikey.NewMemoryRepository(), apikey.UnavailableDeliveryStore{})
	if err != nil {
		t.Fatal(err)
	}
	wallets, err := wallet.NewService(wallet.NewMemoryRepository())
	if err != nil {
		t.Fatal(err)
	}
	usage := billing.NewMemory()
	router := gin.New()
	authHTTP := auth.NewHandler(login, captcha.DisabledProvider{})
	protect := func(path string) *gin.RouterGroup { return router.Group(path, authHTTP.RequireUser()) }
	noop := func(c *gin.Context) { c.Next() }
	apikey.NewHandler(keys).RegisterRoutes(protect("/api/v1/api-keys"), noop)
	wallet.NewHandler(wallets).RegisterRoutes(protect("/api/v1/wallet"), noop)
	billing.NewSelfUsageHandler(usage).RegisterRoutes(protect("/api/v1/wallet"), noop)
	type owner struct{ name, id, token, keyID, amount string }
	owners := make([]owner, 0, 2)
	for i, name := range []string{"alice", "bob"} {
		registered, err := login.Register(ctx, name+"@example.test", "synthetic-password-123", "")
		if err != nil {
			t.Fatal(err)
		}
		session, err := login.Login(ctx, name+"@example.test", "synthetic-password-123")
		if err != nil {
			t.Fatal(err)
		}
		if session.User.ID != registered.User.ID || session.User.Role == "admin" {
			t.Fatal("unexpected ordinary-user login")
		}
		key, err := keys.Create(ctx, registered.User.ID, name+"-key")
		if err != nil {
			t.Fatal(err)
		}
		_, err = wallets.CreditIneligible(ctx, wallet.WriteCommand{
			UserID: registered.User.ID, TransactionNo: name + "-synthetic-credit",
			Amount: wallet.Amount((i + 1) * 10000), FundingSource: wallet.FundingSourceOther,
		})
		if err != nil {
			t.Fatal(err)
		}
		prompt, output := int64(100+i), int64(10+i)
		_, _, err = usage.InsertIdempotent(ctx, billing.RequestLog{
			NewAPILogID: name + "-synthetic-source", UserID: registered.User.ID, APIKeyID: key.APIKey.ID,
			Model: name + "-model", RequestType: billing.RequestChat, Status: billing.RequestSuccess,
			PromptTokens: &prompt, CompletionTokens: &output, Cost: billing.Price(100 + i), CreatedAt: time.Now().UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
		owners = append(owners, owner{name, registered.User.ID, session.AccessToken, key.APIKey.ID, fmt.Sprintf("%d.0000", i+1)})
	}
	get := func(path, token string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}
	for i, owner := range owners {
		other := owners[1-i]
		for _, check := range []struct{ path, own, foreign string }{
			{"/api/v1/api-keys", owner.name + "-key", other.name + "-key"},
			{"/api/v1/wallet", owner.amount, other.amount},
			{"/api/v1/wallet/transactions", owner.name + "-synthetic-credit", other.name + "-synthetic-credit"},
			{"/api/v1/wallet/usage", owner.name + "-model", other.name + "-model"},
			{"/api/v1/wallet/usage?user_id=" + other.id, owner.name + "-model", other.name + "-model"},
		} {
			t.Run(owner.name+check.path, func(t *testing.T) {
				response := get(check.path+"?user_id="+other.id+"&limit=20", owner.token)
				body := response.Body.String()
				if response.Code != 200 || !strings.Contains(body, check.own) || strings.Contains(body, check.foreign) {
					t.Fatalf("owner read/isolation failed: status=%d body=%s", response.Code, body)
				}
				if unauthenticated := get(check.path, ""); unauthenticated.Code != 401 {
					t.Fatalf("unauthenticated status=%d", unauthenticated.Code)
				}
			})
		}
		if response := get("/api/v1/api-keys/"+owner.keyID, owner.token); response.Code != 200 {
			t.Fatalf("own key status=%d", response.Code)
		}
		if response := get("/api/v1/api-keys/"+other.keyID, owner.token); response.Code != 404 {
			t.Fatalf("cross-owner key status=%d", response.Code)
		}
	}
}
