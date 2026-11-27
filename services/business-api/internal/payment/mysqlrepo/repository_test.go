package mysqlrepo

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
)

func TestGetHistoricalYouqianOrderAcceptsNullMethod(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	rows := sqlmock.NewRows([]string{"id", "user_id", "order_no", "payment_method", "payment_channel", "amount", "status", "payment_url", "transaction_id", "paid_at", "credited_at", "expire_at", "created_at", "updated_at", "callback_data", "failure_message", "business_type", "recharge_code_id", "public_token_hash"}).AddRow("synthetic", "owner", "M0000000000000000001", nil, payment.ChannelYouqianMain, 100, payment.StatusPending, nil, nil, nil, nil, at.Add(time.Minute), at, at, nil, nil, "recharge", "", "")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + orderColumns + " FROM payment_orders WHERE order_no=?")).WithArgs("M0000000000000000001").WillReturnRows(rows)
	got, err := New(db).GetByOrderNo(context.Background(), "M0000000000000000001")
	if err != nil || got.PaymentMethod != "" || got.PaymentChannel != payment.ChannelYouqianMain || got.Amount != 100 || got.Status != payment.StatusPending {
		t.Fatalf("nullable historical order not preserved: %+v, err=%v", got, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGetPendingOrderAcceptsNullableCallbackData(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC()
	rows := sqlmock.NewRows([]string{"id", "user_id", "order_no", "payment_method", "payment_channel", "amount", "status", "payment_url", "transaction_id", "paid_at", "credited_at", "expire_at", "created_at", "updated_at", "callback_data", "failure_message", "business_type", "recharge_code_id", "public_token_hash"}).AddRow("id", "user", "order", payment.MethodAlipay, payment.ChannelAlipayMain, 100, payment.StatusPending, nil, nil, nil, nil, now.Add(time.Minute), now, now, nil, nil, "recharge", "", "")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + orderColumns + " FROM payment_orders WHERE order_no=?")).WithArgs("order").WillReturnRows(rows)
	repo := New(db)
	got, err := repo.GetByOrderNo(context.Background(), "order")
	if err != nil {
		t.Fatal(err)
	}
	if got.CallbackData != "" || got.Status != payment.StatusPending {
		t.Fatalf("unexpected order: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
