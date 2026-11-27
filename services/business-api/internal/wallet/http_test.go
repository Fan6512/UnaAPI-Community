package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

type publicReadFailureRepository struct {
	*MemoryRepository
	err error
}

func (r publicReadFailureRepository) GetByUser(context.Context, string) (Wallet, error) {
	return Wallet{}, r.err
}

func TestWalletPublicHTTPFailuresAndEmptyRead(t *testing.T) {
	for name, test := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"not found": {ErrNotFound, 404, "WALLET_NOT_FOUND"},
		"storage":   {errors.New("sql secret"), 500, "INTERNAL_ERROR"},
	} {
		t.Run(name, func(t *testing.T) {
			service, _ := NewService(publicReadFailureRepository{NewMemoryRepository(), test.err})
			router := gin.New()
			NewHandler(service).RegisterRoutes(router.Group("/api/v1/wallet"), func(c *gin.Context) { c.Set("auth_user", auth.User{ID: "owner"}); c.Next() })
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/wallet", nil))
			if response.Code != test.status || !strings.Contains(response.Body.String(), test.code) || strings.Contains(response.Body.String(), "sql secret") {
				t.Fatalf("response=%d %s", response.Code, response.Body.String())
			}
		})
	}
	repo := NewMemoryRepository()
	service, _ := NewService(repo)
	router := gin.New()
	NewHandler(service).RegisterRoutes(router.Group("/api/v1/wallet"), func(c *gin.Context) { c.Set("auth_user", auth.User{ID: "owner"}); c.Next() })
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/wallet/transactions", nil))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"transactions":[]`) || len(repo.wallets) != 0 || len(repo.outboxEvents) != 0 {
		t.Fatalf("empty read mutated state: %d %s", response.Code, response.Body.String())
	}
	repo.wallets["owner"] = Wallet{Balance: -1}
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/wallet", nil))
	if response.Code != 500 || !strings.Contains(response.Body.String(), "INTERNAL_ERROR") || strings.Contains(response.Body.String(), "-0.0001") {
		t.Fatalf("corrupt wallet leaked: %d %s", response.Code, response.Body.String())
	}
}

func TestWalletHandlerUsesAuthenticatedUserAndIgnoresInjectedUserID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := NewMemoryRepository()
	service, _ := NewService(repo)
	router := gin.New()
	middleware := func(c *gin.Context) { c.Set("auth_user", auth.User{ID: "owner", Status: "active"}); c.Next() }
	NewHandler(service).RegisterRoutes(router.Group("/api/v1/wallet"), middleware)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/wallet?user_id=attacker", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "0.0000") {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
	for _, forbidden := range []string{"user_id", "rebate_eligible_balance", "recharge_frozen_balance", "promo_frozen_balance", "sources"} {
		if strings.Contains(response.Body.String(), `"`+forbidden+`"`) {
			t.Fatalf("internal field %q leaked: %s", forbidden, response.Body.String())
		}
	}
	if _, ok := repo.wallets["owner"]; !ok {
		t.Fatal("authenticated owner wallet was not read")
	}
	if _, ok := repo.wallets["attacker"]; ok {
		t.Fatal("query user_id changed wallet ownership")
	}
}
func TestWalletHandlerRequiresAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := NewMemoryRepository()
	service, _ := NewService(repo)
	router := gin.New()
	NewHandler(service).RegisterRoutes(router.Group("/api/v1/wallet"), func(c *gin.Context) { c.Next() })
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/wallet", nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", response.Code)
	}
}

func TestWalletTransactionsExposeOnlyPublicFieldsAndKeepAuthIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := NewMemoryRepository()
	at := time.Date(2026, 9, 20, 8, 0, 0, 0, time.UTC)
	repo.wallets["owner"] = Wallet{ID: "wallet-owner", UserID: "owner", Balance: 20000, PromoBalance: 30000, RebateEligibleBalance: 10000, Version: 4, UpdatedAt: at}
	repo.transactions["owner"] = []Transaction{{
		ID: "tx-owner", UserID: "owner", WalletID: "wallet-owner", Type: TransactionConsume,
		BalanceScope: ScopeAvailable, Amount: -10000, BalanceAfter: 20000, PromoBalanceAfter: 30000,
		RebateEligibleBalanceAfter: 10000, FundingSource: FundingSourcePayment,
		RebateEligibleDelta: -10000, RebateBasisDelta: 10000, TransactionNo: "billing:owner", CreatedAt: at,
		Sources: SourceAmounts{Recharge: 10000}, RequestedSources: SourceAmounts{Recharge: 10000},
	}}
	repo.transactions["attacker"] = []Transaction{{ID: "tx-attacker", UserID: "attacker", TransactionNo: "billing:attacker", CreatedAt: at}}
	beforeWallet := repo.wallets["owner"]
	beforeTransaction := repo.transactions["owner"][0]
	service, _ := NewService(repo)
	router := gin.New()
	NewHandler(service).RegisterRoutes(router.Group("/api/v1/wallet"), func(c *gin.Context) {
		c.Set("auth_user", auth.User{ID: "owner", Status: "active"})
		c.Next()
	})

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/wallet/transactions?limit=20&user_id=attacker", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	items, ok := payload["transactions"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("transactions=%#v", payload["transactions"])
	}
	item := items[0].(map[string]any)
	if item["id"] != "tx-owner" || item["amount"] != "-1.0000" || item["promo_balance_after"] != "3.0000" {
		t.Fatalf("public transaction=%#v", item)
	}
	for _, forbidden := range []string{"user_id", "wallet_id", "funding_source", "rebate_eligible_balance_after", "rebate_eligible_delta", "rebate_basis_delta", "rebate_business_date", "sources", "requested_sources", "related_transaction_id"} {
		if _, leaked := item[forbidden]; leaked {
			t.Fatalf("internal field %q leaked: %#v", forbidden, item)
		}
	}
	if !reflect.DeepEqual(beforeWallet, repo.wallets["owner"]) || !reflect.DeepEqual(beforeTransaction, repo.transactions["owner"][0]) || len(repo.outboxEvents) != 0 {
		t.Fatal("read changed wallet, transaction, or outbox")
	}
	repo.transactions["owner"][0].Type = "secret_corrupt_type"
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/wallet/transactions", nil))
	if response.Code != 500 || !strings.Contains(response.Body.String(), "INTERNAL_ERROR") || strings.Contains(response.Body.String(), "secret_corrupt_type") {
		t.Fatalf("corrupt enum leaked: %d %s", response.Code, response.Body.String())
	}
}

func TestWalletTransactionsValidatePagination(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, _ := NewService(NewMemoryRepository())
	router := gin.New()
	NewHandler(service).RegisterRoutes(router.Group("/api/v1/wallet"), func(c *gin.Context) {
		c.Set("auth_user", auth.User{ID: "owner", Status: "active"})
		c.Next()
	})
	for path, code := range map[string]string{
		"/api/v1/wallet/transactions?limit=101":          "VALIDATION_ERROR",
		"/api/v1/wallet/transactions?cursor=not-base64!": "INVALID_CURSOR",
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), code) {
			t.Fatalf("path=%s status=%d body=%s", path, response.Code, response.Body.String())
		}
	}
}
