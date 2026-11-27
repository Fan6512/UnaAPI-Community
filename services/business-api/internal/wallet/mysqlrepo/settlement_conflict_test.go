package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

func TestSettlementConflictIsKnownBeforeWritesButDatabaseFailureIsNot(t *testing.T) {
	for _, dbFailure := range []bool{false, true} {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC()
		m := wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: "user-a", TransactionNo: "bill:collision", Type: wallet.TransactionConsume, Amount: 10000}, TransactionID: "new-tx", OutboxEventID: "outbox", CreatedAt: at}
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT id,user_id,CAST\\(balance AS CHAR\\)").WithArgs("user-a").WillReturnRows(sqlmock.NewRows([]string{"id", "user", "balance", "frozen", "promo", "eligible", "version", "at", "recharge_frozen", "promo_frozen"}).AddRow("wallet-a", "user-a", "1.0000", "0.0000", "0.0000", "0.0000", 1, at, "0.0000", "0.0000"))
		lookup := mock.ExpectQuery("SELECT id,user_id,wallet_id,type,balance_scope").WithArgs("bill:collision")
		if dbFailure {
			lookup.WillReturnError(sql.ErrConnDone)
		} else {
			lookup.WillReturnRows(sqlmock.NewRows([]string{"id", "user", "wallet", "type", "scope", "amount", "balance", "frozen", "promo", "eligible", "funding", "eligible_delta", "basis", "date", "no", "order", "log", "related", "at", "sources", "requested_sources"}).AddRow("old-tx", "user-a", "wallet-a", "recharge", "available", "1.0000", "1.0000", "0.0000", "0.0000", "0.0000", nil, "0.0000", "0.0000", nil, "bill:collision", nil, nil, nil, at, nil, nil))
		}
		// 未预期任何 UPDATE/INSERT/COMMIT：确定语义冲突必须在写入前回滚。
		mock.ExpectRollback()
		_, err = New(db).ApplyMutation(context.Background(), m)
		want := wallet.ErrIdempotencyConflict
		if dbFailure {
			want = sql.ErrConnDone
		}
		if !errors.Is(err, want) || (dbFailure && errors.Is(err, wallet.ErrIdempotencyConflict)) {
			t.Fatalf("dbFailure=%v err=%v", dbFailure, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
}
