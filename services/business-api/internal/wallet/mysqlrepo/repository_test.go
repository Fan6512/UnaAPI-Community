package mysqlrepo

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

func TestGetWalletIsScopedByUserAndParsesDecimal(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now().UTC()
	query := walletSelect
	mock.ExpectQuery(regexp.QuoteMeta(query)).WithArgs("user-a").WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "balance", "freeze_balance", "promo_balance", "rebate_eligible_balance", "version", "updated_at", "recharge_frozen_balance", "promo_frozen_balance"}).AddRow("wallet-a", "user-a", "12.3400", "0.5000", "0.0000", "0.0000", 3, at, "0.0000", "0.0000"))
	value, err := New(db).GetByUser(context.Background(), "user-a")
	if err != nil || value.Balance.String() != "12.3400" || value.FreezeBalance.String() != "0.5000" {
		t.Fatalf("unexpected wallet: %+v %v", value, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
func TestListTransactionsUsesOwnershipAndStableCursor(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now().UTC()
	query := transactionSelect + " WHERE user_id=? AND (created_at<? OR (created_at=? AND id<?)) ORDER BY created_at DESC,id DESC LIMIT ?"
	mock.ExpectQuery(regexp.QuoteMeta(query)).WithArgs("user-a", at, at, "tx-cursor", 21).WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "wallet_id", "type", "balance_scope", "amount", "balance_after", "freeze_balance_after", "promo_balance_after", "rebate_eligible_balance_after", "funding_source", "rebate_eligible_delta", "rebate_basis_delta", "rebate_business_date", "transaction_no", "related_order_id", "related_log_id", "related_transaction_id", "created_at", "sources", "requested_sources"}).AddRow("tx-1", "user-a", "wallet-a", "recharge", "available", "1.0000", "2.0000", "0.0000", "0.0000", "0.0000", nil, "0.0000", "0.0000", nil, "R1", nil, nil, nil, at.Add(-time.Second), nil, nil))
	items, err := New(db).ListTransactions(context.Background(), "user-a", 21, &wallet.Cursor{CreatedAt: at, ID: "tx-cursor"})
	if err != nil || len(items) != 1 || items[0].Amount.String() != "1.0000" {
		t.Fatalf("unexpected list: %+v %v", items, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyMutationCommitsWalletLedgerAndOutboxAtomically(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 12, 2, 3, 4, 0, time.UTC)
	mutation := wallet.Mutation{
		WriteCommand:  wallet.WriteCommand{UserID: "0123456789abcdef0123456789abcdef", TransactionNo: "recharge:order-1", Type: wallet.TransactionRecharge, Amount: wallet.Amount(25000)},
		TransactionID: "11111111111111111111111111111111", OutboxEventID: "22222222222222222222222222222222", CreatedAt: at,
	}
	walletQuery := walletSelect + " FOR UPDATE"
	transactionQuery := transactionSelect + " WHERE transaction_no=? LIMIT 1 FOR UPDATE"
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(walletQuery)).WithArgs(mutation.UserID).WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "balance", "freeze_balance", "promo_balance", "rebate_eligible_balance", "version", "updated_at", "recharge_frozen_balance", "promo_frozen_balance"}).AddRow("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", mutation.UserID, "1.0000", "0.0000", "0.0000", "0.0000", 7, at.Add(-time.Minute), "0.0000", "0.0000"))
	mock.ExpectQuery(regexp.QuoteMeta(transactionQuery)).WithArgs(mutation.TransactionNo).WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "wallet_id", "type", "balance_scope", "amount", "balance_after", "freeze_balance_after", "promo_balance_after", "rebate_eligible_balance_after", "funding_source", "rebate_eligible_delta", "rebate_basis_delta", "rebate_business_date", "transaction_no", "related_order_id", "related_log_id", "related_transaction_id", "created_at", "sources", "requested_sources"}))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE wallets SET balance=?,freeze_balance=?,promo_balance=?,rebate_eligible_balance=?,version=version+1,updated_at=?,recharge_frozen_balance=?,promo_frozen_balance=? WHERE id=? AND user_id=? AND version=?")).WithArgs("3.5000", "0.0000", "0.0000", "0.0000", at, "0.0000", "0.0000", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", mutation.UserID, uint64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO transactions").WithArgs(mutation.TransactionID, mutation.UserID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", mutation.TransactionNo, wallet.TransactionRecharge, wallet.ScopeAvailable, "2.5000", "3.5000", "0.0000", "0.0000", "0.0000", nil, "0.0000", "0.0000", nil, nil, nil, nil, at).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("UPDATE transactions SET sources=").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), mutation.TransactionID).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO outbox_events").WithArgs(mutation.OutboxEventID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", sqlmock.AnyArg(), at, at).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	result, err := New(db).ApplyMutation(context.Background(), mutation)
	if err != nil || result.Wallet.Balance.String() != "3.5000" || result.Wallet.Version != 8 || result.Transaction.Amount.String() != "2.5000" || result.Idempotent {
		t.Fatalf("unexpected result: %+v %v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyMutationRollsBackWalletAndLedgerWhenOutboxFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 12, 2, 3, 4, 0, time.UTC)
	mutation := wallet.Mutation{
		WriteCommand:  wallet.WriteCommand{UserID: "0123456789abcdef0123456789abcdef", TransactionNo: "consume:log-1", Type: wallet.TransactionConsume, Amount: wallet.Amount(5000)},
		TransactionID: "11111111111111111111111111111111", OutboxEventID: "22222222222222222222222222222222", CreatedAt: at,
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id,user_id,CAST\\(balance AS CHAR\\)").WithArgs(mutation.UserID).WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "balance", "freeze_balance", "promo_balance", "rebate_eligible_balance", "version", "updated_at", "recharge_frozen_balance", "promo_frozen_balance"}).AddRow("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", mutation.UserID, "1.0000", "0.0000", "0.0000", "0.0000", 2, at, "0.0000", "0.0000"))
	mock.ExpectQuery("SELECT id,user_id,wallet_id,type,balance_scope").WithArgs(mutation.TransactionNo).WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "wallet_id", "type", "balance_scope", "amount", "balance_after", "freeze_balance_after", "promo_balance_after", "rebate_eligible_balance_after", "funding_source", "rebate_eligible_delta", "rebate_basis_delta", "rebate_business_date", "transaction_no", "related_order_id", "related_log_id", "related_transaction_id", "created_at", "sources", "requested_sources"}))
	mock.ExpectExec("UPDATE wallets").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO transactions").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("UPDATE transactions SET sources=").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO outbox_events").WillReturnError(errors.New("outbox unavailable"))
	mock.ExpectRollback()

	_, err = New(db).ApplyMutation(context.Background(), mutation)
	if err == nil || !strings.Contains(err.Error(), "outbox") {
		t.Fatalf("expected outbox failure, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyMutationReturnsCommittedReplayWithoutWritingAgain(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 12, 2, 3, 4, 0, time.UTC)
	mutation := wallet.Mutation{
		WriteCommand:  wallet.WriteCommand{UserID: "0123456789abcdef0123456789abcdef", TransactionNo: "consume:order-1", Type: wallet.TransactionConsume, Amount: wallet.Amount(10000)},
		TransactionID: "11111111111111111111111111111111", OutboxEventID: "22222222222222222222222222222222", CreatedAt: at,
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id,user_id,CAST\\(balance AS CHAR\\)").WithArgs(mutation.UserID).WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "balance", "freeze_balance", "promo_balance", "rebate_eligible_balance", "version", "updated_at", "recharge_frozen_balance", "promo_frozen_balance"}).AddRow("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", mutation.UserID, "5.0000", "0.0000", "0.0000", "0.0000", 4, at, "0.0000", "0.0000"))
	mock.ExpectQuery("SELECT id,user_id,wallet_id,type,balance_scope").WithArgs(mutation.TransactionNo).WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "wallet_id", "type", "balance_scope", "amount", "balance_after", "freeze_balance_after", "promo_balance_after", "rebate_eligible_balance_after", "funding_source", "rebate_eligible_delta", "rebate_basis_delta", "rebate_business_date", "transaction_no", "related_order_id", "related_log_id", "related_transaction_id", "created_at", "sources", "requested_sources"}).AddRow(mutation.TransactionID, mutation.UserID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "consume", "available", "-1.0000", "5.0000", "0.0000", "0.0000", "0.0000", nil, "0.0000", "0.0000", nil, mutation.TransactionNo, nil, nil, nil, at, nil, nil))
	mock.ExpectCommit()

	result, err := New(db).ApplyMutation(context.Background(), mutation)
	if err != nil || !result.Idempotent || result.Transaction.TransactionNo != mutation.TransactionNo {
		t.Fatalf("unexpected replay: %+v %v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAdminAdjustmentWritesLedgerOutboxAndAuditAtomically(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	m := wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: "0123456789abcdef0123456789abcdef", TransactionNo: "admin-adjust:1234567890abcdef1234567890abcdef1234567890abcdef", Type: wallet.TransactionAdjust, Amount: wallet.Amount(-15000), Admin: &wallet.AdminMutationContext{ActorUserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ActorRole: "admin", Reason: "人工扣减", RequestID: "request-1", IP: "127.0.0.1", PreventNegative: true}}, TransactionID: "11111111111111111111111111111111", OutboxEventID: "22222222222222222222222222222222", CreatedAt: at}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id,user_id,CAST\\(balance AS CHAR\\)").WithArgs(m.UserID).WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "balance", "freeze_balance", "promo_balance", "rebate_eligible_balance", "version", "updated_at", "recharge_frozen_balance", "promo_frozen_balance"}).AddRow("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", m.UserID, "2.0000", "0.0000", "0.0000", "0.0000", 4, at, "0.0000", "0.0000"))
	mock.ExpectQuery("SELECT id,user_id,wallet_id,type,balance_scope").WithArgs(m.TransactionNo).WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "wallet_id", "type", "balance_scope", "amount", "balance_after", "freeze_balance_after", "promo_balance_after", "rebate_eligible_balance_after", "funding_source", "rebate_eligible_delta", "rebate_basis_delta", "rebate_business_date", "transaction_no", "related_order_id", "related_log_id", "related_transaction_id", "created_at", "sources", "requested_sources"}))
	mock.ExpectExec("UPDATE wallets").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO transactions").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("UPDATE transactions SET sources=").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO outbox_events").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO audit_logs").WithArgs(m.Admin.ActorUserID, m.Admin.ActorRole, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", m.Admin.Reason, m.TransactionNo, uint64(5), sqlmock.AnyArg(), sqlmock.AnyArg(), m.Admin.RequestID, m.Admin.IP, at).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	result, err := New(db).ApplyMutation(context.Background(), m)
	if err != nil || result.Wallet.Balance.String() != "0.5000" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestEligibleTransactionsReplaySavedBasisWithoutWriting(t *testing.T) {
	at := time.Date(2026, 9, 9, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name                    string
		kind                    wallet.TransactionType
		source                  wallet.FundingSource
		amount, eligible, basis string
		date                    any
	}{
		{"credit", wallet.TransactionRecharge, wallet.FundingSourcePayment, "7.0000", "7.0000", "0.0000", nil},
		{"consume", wallet.TransactionConsume, "", "-7.0000", "-7.0000", "7.0000", at},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			m := wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: "0123456789abcdef0123456789abcdef", TransactionNo: "replay:" + tc.name, Type: tc.kind, Amount: 70000, FundingSource: tc.source}, TransactionID: "11111111111111111111111111111111", OutboxEventID: "22222222222222222222222222222222", CreatedAt: at.Add(time.Hour)}
			if tc.date != nil {
				m.RebateBusinessDate = &at
			}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT id,user_id,CAST").WithArgs(m.UserID).WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "balance", "freeze_balance", "promo_balance", "rebate_eligible_balance", "version", "updated_at", "recharge_frozen_balance", "promo_frozen_balance"}).AddRow("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", m.UserID, "20.0000", "0.0000", "0.0000", "1.0000", 9, at, "0.0000", "0.0000"))
			mock.ExpectQuery("SELECT id,user_id,wallet_id,type,balance_scope").WithArgs(m.TransactionNo).WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "wallet_id", "type", "balance_scope", "amount", "balance_after", "freeze_balance_after", "promo_balance_after", "rebate_eligible_balance_after", "funding_source", "rebate_eligible_delta", "rebate_basis_delta", "rebate_business_date", "transaction_no", "related_order_id", "related_log_id", "related_transaction_id", "created_at", "sources", "requested_sources"}).AddRow("33333333333333333333333333333333", m.UserID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", string(tc.kind), "available", tc.amount, "10.0000", "0.0000", "0.0000", "0.0000", string(tc.source), tc.eligible, tc.basis, tc.date, m.TransactionNo, nil, nil, nil, at, nil, nil))
			mock.ExpectCommit()
			result, err := New(db).ApplyMutation(context.Background(), m)
			if err != nil || !result.Idempotent || result.Transaction.RebateBasisDelta.String() != tc.basis || result.Transaction.BalanceAfter.String() != "10.0000" || result.Wallet.Balance.String() != "20.0000" {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
