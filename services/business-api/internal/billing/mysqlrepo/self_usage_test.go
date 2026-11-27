package mysqlrepo

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

func TestListSelfUsageSQLScopeAndExactLedgerAmount(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	at := time.Date(2026, 10, 20, 1, 0, 0, 0, time.UTC)
	columns := []string{"id", "model", "created_at", "prompt_tokens", "completion_tokens", "cached_prompt_tokens", "cost", "is_billed", "charged_amount", "status"}
	for _, owner := range []string{"alice", "bob"} {
		mock.ExpectQuery(regexp.QuoteMeta(selfUsageSelect+" ORDER BY u.created_at DESC,u.id DESC LIMIT ?")).WithArgs(owner, owner, 21).WillReturnRows(sqlmock.NewRows(columns).AddRow(owner+"-log", "model", at, 103, 1352, 0, "0.002910", true, "0.0029", "success"))
		items, err := repo.ListSelfUsage(context.Background(), owner, 21, nil)
		if err != nil || len(items) != 1 || items[0].ID != owner+"-log" || items[0].Cost != "0.002910" || *items[0].ChargedAmount != "0.0029" {
			t.Fatalf("wrong owner/precision: %+v %v", items, err)
		}
	}
	cursor := &billing.LogCursor{CreatedAt: at, ID: "cursor-log"}
	query := selfUsageSelect + " WHERE (u.created_at<? OR (u.created_at=? AND u.id<?)) ORDER BY u.created_at DESC,u.id DESC LIMIT ?"
	mock.ExpectQuery(regexp.QuoteMeta(query)).WithArgs("alice", "alice", at, at, "cursor-log", 2).WillReturnRows(sqlmock.NewRows(columns).AddRow("pending", "model", at, nil, nil, nil, "0.000001", false, nil, "success"))
	items, err := repo.ListSelfUsage(context.Background(), "alice", 2, cursor)
	if err != nil || len(items) != 1 || items[0].ChargedAmount != nil || items[0].PromptTokens != nil {
		t.Fatalf("pending/null facts lost: %+v %v", items, err)
	}
	for _, limit := range []int{0, -1, 102} {
		if _, err := repo.ListSelfUsage(context.Background(), "alice", limit, nil); err == nil {
			t.Fatalf("limit %d accepted", limit)
		}
	}
	if _, err := repo.ListSelfUsage(context.Background(), "", 1, nil); err == nil {
		t.Fatal("empty owner accepted")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestListSelfUsageIncludesChargedReservationWithoutForkLog(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 11, 18, 1, 0, 0, 0, time.UTC)
	columns := []string{"id", "model", "created_at", "prompt_tokens", "completion_tokens", "cached_prompt_tokens", "cost", "is_billed", "charged_amount", "status"}
	mock.ExpectQuery(regexp.QuoteMeta(selfUsageSelect+" ORDER BY u.created_at DESC,u.id DESC LIMIT ?")).WithArgs("alice", "alice", 21).WillReturnRows(sqlmock.NewRows(columns).AddRow("reservation-id", "sensenova-u1.5-lite", at, nil, nil, nil, "0.500000", true, "0.5000", "failed"))
	items, err := New(db).ListSelfUsage(context.Background(), "alice", 21, nil)
	if err != nil || len(items) != 1 || items[0].ID != "reservation-id" || items[0].Cost != "0.500000" || items[0].ChargedAmount == nil || *items[0].ChargedAmount != "0.5000" || items[0].Status != billing.RequestFailed || items[0].PromptTokens != nil {
		t.Fatalf("charged failed reservation missing or fabricated usage: %+v %v", items, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
