package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

func TestReserveRefundRejectsNonFullAmountBeforeMutation(t *testing.T) {
	for _, amount := range []wallet.Amount{5000, 10100} {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT CAST.*FROM wallets").WithArgs("owner").WillReturnRows(sqlmock.NewRows([]string{"recharge", "rebate"}).AddRow("1.0000", "0.0000"))
		mock.ExpectQuery(regexp.QuoteMeta(outflowSelect + " FOR UPDATE")).WithArgs("refund").WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery("SELECT user_id,status,payment_method,payment_channel,order_no,.*amount FROM payment_orders").WithArgs("order").WillReturnRows(sqlmock.NewRows([]string{"user_id", "status", "payment_method", "payment_channel", "order_no", "transaction_id", "amount"}).AddRow("owner", "credited", "alipay", "alipay_main", "M0000000000000000001", "paid", 100))
		mock.ExpectRollback()
		_, err = New(db).ReserveOutflow(context.Background(), payment.Outflow{ID: "refund", UserID: "owner", Kind: payment.OutflowRefund, OrderID: "order", Amount: amount, CreatedAt: time.Now()})
		if !errors.Is(err, payment.ErrValidation) {
			t.Fatalf("amount=%v err=%v", amount, err)
		}
		if err = mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
}
