package mysqlrepo

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
)

func TestScanUncreditedPreservesCodeProjectionAndAllAges(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := sqlmock.NewRows(strings.Split("id,user_id,order_no,payment_method,payment_channel,amount,status,payment_url,transaction_id,paid_at,credited_at,expire_at,created_at,updated_at,callback_data,failure_message,business_type,recharge_code_id,public_token_hash", ",")).
		AddRow("id", "owner", "M2", nil, payment.ChannelYouqianMain, 100, payment.StatusPending, nil, nil, nil, nil, at, at, at, nil, nil, "recharge_code", "code", strings.Repeat("a", 64))
	query := "SELECT " + orderColumns + " FROM payment_orders WHERE payment_channel=? AND status IN ('pending','paid') AND order_no>? ORDER BY order_no LIMIT ?"
	mock.ExpectQuery(regexp.QuoteMeta(query)).WithArgs(payment.ChannelYouqianMain, "M1", 100).WillReturnRows(rows)
	orders, err := New(db).ScanUncredited(context.Background(), "M1", 100)
	if err != nil || len(orders) != 1 {
		t.Fatalf("orders=%+v err=%v", orders, err)
	}
	got := orders[0]
	if got.BusinessType != "recharge_code" || got.RechargeCodeID != "code" || got.PublicTokenHash != strings.Repeat("a", 64) || got.PaymentMethod != "" || !got.ExpireAt.Equal(at) {
		t.Fatalf("lost persisted payment projection: %+v", got)
	}
	for _, limit := range []int{0, 101} {
		if _, err := New(db).ScanUncredited(context.Background(), "", limit); err != payment.ErrValidation {
			t.Fatalf("limit=%d err=%v", limit, err)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
