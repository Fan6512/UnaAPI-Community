package youqian

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/mysqlrepo"
)

func TestMissingQueryDataIsUnavailableNotAPaymentFact(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
		warn       bool
	}{
		{"missing", `{"code":0,"sign":"sensitive-signature","msg":"sensitive-provider-message"}`, 200, payment.ErrQueryUnavailable, true},
		{"provider_failure", `{"code":1}`, 200, payment.ErrGatewayUnavailable, false},
		{"explicit_null", `{"code":0,"data":null}`, 200, payment.ErrValidation, false},
		{"empty_string", `{"code":0,"data":""}`, 200, payment.ErrValidation, false},
		{"array", `{"code":0,"data":[]}`, 200, payment.ErrValidation, false},
		{"bad_signature", `{"code":0,"data":{},"sign":"bad"}`, 200, payment.ErrInvalidSignature, false},
		{"rate_limit", `{"code":0}`, 429, payment.ErrGatewayUnavailable, false},
		{"unauthorized", `{"code":0}`, 401, payment.ErrGatewayUnavailable, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			prior := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
			t.Cleanup(func() { slog.SetDefault(prior) })
			g, _ := NewGateway(testConfig(), payment.MethodAlipay)
			calls := 0
			g.client.Transport = queryTransport(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			order, err := g.QueryOrder(context.Background(), "M0000000000000000001")
			if !errors.Is(err, tc.want) || calls != 1 || order.State != "" || order.Amount != 0 || order.RawData != "" || order.TransactionID != "" || order.PaymentMethod != "" || !order.PaidAt.IsZero() {
				t.Fatalf("unexpected payment fact: %+v, err=%v calls=%d", order, err, calls)
			}
			if !tc.warn {
				if output.Len() != 0 {
					t.Fatal("non-missing response logged as missing")
				}
				return
			}
			var event map[string]any
			if json.Unmarshal(output.Bytes(), &event) != nil || event["event"] != "payment_query_data_missing" || event["gateway"] != payment.ChannelYouqianMain {
				t.Fatal("missing-data diagnostic absent")
			}
			for _, secret := range []string{"M0000000000000000001", testConfig().MD5Key, testConfig().MchNo, "sensitive-signature", "sensitive-provider-message"} {
				if strings.Contains(output.String(), secret) {
					t.Fatal("payment diagnostic exposed sensitive data")
				}
			}
		})
	}
}

func TestMissingDataReadsOwnedLegacyPendingWithoutWrites(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	rows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "user_id", "order_no", "payment_method", "payment_channel", "amount", "status", "payment_url", "transaction_id", "paid_at", "credited_at", "expire_at", "created_at", "updated_at", "callback_data", "failure_message", "business_type", "recharge_code_id", "public_token_hash"}).AddRow("synthetic", "owner", "M0000000000000000001", nil, payment.ChannelYouqianMain, 1000, payment.StatusPending, nil, nil, nil, nil, at.Add(time.Minute), at, at, nil, nil, "recharge", "", "")
	}
	// Exactly three SELECTs: foreign ownership check, own read, then fresh own read. Any write fails.
	for i := 0; i < 3; i++ {
		mock.ExpectQuery(`SELECT .* FROM payment_orders WHERE order_no=\?`).WithArgs("M0000000000000000001").WillReturnRows(rows())
	}
	g, _ := NewGateway(testConfig(), payment.MethodAlipay)
	calls := 0
	g.client.Transport = queryTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":0}`))}, nil
	})
	svc, err := payment.NewService(mysqlrepo.New(db), map[payment.PaymentMethod]string{g.Method(): g.Channel()}, g)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.QueryOrderStatus(context.Background(), "other-user", "M0000000000000000001"); !errors.Is(err, payment.ErrForbidden) || calls != 0 {
		t.Fatal("foreign order reached provider")
	}
	order, err := svc.QueryOrderStatus(context.Background(), "owner", "M0000000000000000001")
	if err != nil || calls != 1 || order.Status != payment.StatusPending || order.PaymentMethod != "" || order.Amount != 1000 || order.TransactionID != nil || order.PaidAt != nil || order.CreditedAt != nil || !order.UpdatedAt.Equal(at) {
		t.Fatalf("local pending order changed: %+v err=%v calls=%d", order, err, calls)
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
