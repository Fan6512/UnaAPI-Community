package mysqlrepo

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
)

func TestListDailySettlementsFiltersInviterAndUsesStableCursor(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 9, 20, 1, 2, 3, 0, time.UTC)
	query := `SELECT id,business_date,rate_bps_snapshot,CAST(basis_total AS CHAR),CAST(rebate_target AS CHAR),CAST(rebate_applied AS CHAR),status,updated_at FROM referral_daily_settlements WHERE inviter_user_id=? AND (business_date<? OR (business_date=? AND id<?)) ORDER BY business_date DESC,id DESC LIMIT ?`
	mock.ExpectQuery(regexp.QuoteMeta(query)).
		WithArgs("inviter", "2026-09-19", "2026-09-19", "cursor-id", 21).
		WillReturnRows(sqlmock.NewRows([]string{"id", "business_date", "rate_bps_snapshot", "basis_total", "rebate_target", "rebate_applied", "status", "updated_at"}).
			AddRow("settlement-id", time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC), 1250, "12.3456", "1.5432", "1.5000", "manual_review", at))

	items, err := New(db).ListDailySettlements(context.Background(), "inviter", 21, &referral.DailySettlementCursor{BusinessDate: "2026-09-19", ID: "cursor-id"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "settlement-id" || items[0].Date != "2026-09-18" || items[0].Basis.String() != "12.3456" || items[0].Target.String() != "1.5432" || items[0].Applied.String() != "1.5000" {
		t.Fatalf("items=%#v", items)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
