package paymenthttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	"github.com/gin-gonic/gin"
)

type unavailableQueryGateway struct {
	// Unused gateway operations must never be invoked by an order query.
	payment.Gateway
	calls int
}

func (*unavailableQueryGateway) Channel() string               { return payment.ChannelYouqianMain }
func (*unavailableQueryGateway) Method() payment.PaymentMethod { return payment.MethodAlipay }
func (g *unavailableQueryGateway) QueryOrder(context.Context, string) (payment.GatewayOrder, error) {
	g.calls++
	return payment.GatewayOrder{}, payment.ErrQueryUnavailable
}

func TestQueryUnavailableReturnsOnlyOwnedLocalPending(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		user          string
		status, calls int
	}{
		{"owner", http.StatusOK, 1},
		{"other-user", http.StatusForbidden, 0},
	} {
		t.Run(tc.user, func(t *testing.T) {
			ctx := context.Background()
			repo := payment.NewMemoryRepository(wallet.NewMemoryRepository())
			at := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
			original := payment.Order{ID: "synthetic", UserID: "owner", OrderNo: "M0000000000000000001", PaymentChannel: payment.ChannelYouqianMain, Amount: 1000, Status: payment.StatusPending, CreatedAt: at, UpdatedAt: at, ExpireAt: at.Add(time.Minute)}
			if err := repo.Create(ctx, original); err != nil {
				t.Fatal(err)
			}
			g := &unavailableQueryGateway{}
			svc, err := payment.NewService(repo, map[payment.PaymentMethod]string{g.Method(): g.Channel()}, g)
			if err != nil {
				t.Fatal(err)
			}
			router := gin.New()
			NewHandler(svc).RegisterRoutes(router.Group("/api/v1/payments"), func(c *gin.Context) {
				c.Set("auth_user", auth.User{ID: tc.user})
				c.Next()
			})
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/payments/orders/"+original.OrderNo, nil))
			if response.Code != tc.status || g.calls != tc.calls {
				t.Fatalf("status=%d query_calls=%d", response.Code, g.calls)
			}
			if tc.status == http.StatusOK {
				var returned payment.Order
				if json.Unmarshal(response.Body.Bytes(), &returned) != nil || returned.Status != payment.StatusPending || returned.Amount != 1000 || returned.UserID != "owner" || returned.PaymentMethod != "" || returned.PaidAt != nil || returned.CreditedAt != nil {
					t.Fatal("query unavailable misrepresented a payment fact")
				}
			}
			after, err := repo.GetByOrderNo(ctx, original.OrderNo)
			if err != nil || !reflect.DeepEqual(original, after) {
				t.Fatal("GET mutated local order")
			}
		})
	}
}
