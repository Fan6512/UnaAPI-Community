package mysqlrepo

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
)

func TestListCreditedRechargesUsesFundsProjectionAndStableCursor(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 9, 20, 1, 2, 3, 0, time.UTC)
	query := `SELECT p.id,p.credited_at,CASE WHEN p.business_type='recharge_code' THEN CAST(CAST(p.amount/100 AS DECIMAL(12,4)) AS CHAR) ELSE CAST(f.credited_amount AS CHAR) END,p.business_type FROM payment_orders p LEFT JOIN payment_order_funds f ON f.order_id=p.id AND f.user_id=p.user_id AND f.credited_at=p.credited_at WHERE p.user_id=? AND p.status='credited' AND p.credited_at IS NOT NULL AND (p.business_type='recharge_code' OR (p.business_type='recharge' AND f.order_id IS NOT NULL)) AND (p.credited_at<? OR (p.credited_at=? AND p.id<?)) ORDER BY p.credited_at DESC,p.id DESC LIMIT ?`
	mock.ExpectQuery(regexp.QuoteMeta(query)).
		WithArgs("owner", at, at, "cursor-id", 21).
		WillReturnRows(sqlmock.NewRows([]string{"order_id", "credited_at", "credited_amount", "business_type"}).
			AddRow("order-id", at.Add(-time.Second), "12.3400", "recharge").
			AddRow("code-id", at.Add(-time.Second), "1.2500", "recharge_code"))

	items, err := New(db).ListCreditedRecharges(context.Background(), "owner", 21, &payment.RechargeRecordCursor{CreditedAt: at, OrderID: "cursor-id"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].OrderID != "order-id" || items[0].Amount.String() != "12.3400" || items[0].Source != "recharge" || items[1].Source != "recharge_code" || items[1].Amount.String() != "1.2500" {
		t.Fatalf("items=%#v", items)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
