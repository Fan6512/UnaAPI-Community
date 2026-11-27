package main

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
)

type recordingSettler struct {
	dates  []referral.BusinessDate
	errFor referral.BusinessDate
}

func (s *recordingSettler) SettleBusinessDate(_ context.Context, d referral.BusinessDate) error {
	s.dates = append(s.dates, d)
	if d == s.errFor {
		return errors.New("temporary settlement failure")
	}
	return nil
}

func TestSettlePassScansPreviousAndHistoricalDatesAndContinuesAfterUserFailure(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT business_date FROM (
SELECT CAST(? AS DATE) AS business_date
UNION SELECT rebate_business_date FROM transactions WHERE rebate_business_date < ?
UNION SELECT business_date FROM referral_daily_settlements WHERE business_date < ?
) dates ORDER BY business_date`)).
		WithArgs("2026-09-09", "2026-09-10", "2026-09-10").
		WillReturnRows(sqlmock.NewRows([]string{"business_date"}).AddRow(time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC)).AddRow(time.Date(2026, 9, 9, 0, 0, 0, 0, time.UTC)))
	settler := &recordingSettler{errFor: referral.BusinessDate("2026-09-08")}
	err = settlePass(context.Background(), db, settler, time.Date(2026, 9, 10, 0, 5, 0, 0, time.FixedZone("CST", 8*3600)))
	if err == nil || len(settler.dates) != 2 {
		t.Fatalf("err=%v dates=%v", err, settler.dates)
	}
	if settler.dates[0] != "2026-09-08" || settler.dates[1] != "2026-09-09" {
		t.Fatalf("dates=%v", settler.dates)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSettlePassStopsWhenContextCancelled(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT business_date FROM (
SELECT CAST(? AS DATE) AS business_date
UNION SELECT rebate_business_date FROM transactions WHERE rebate_business_date < ?
UNION SELECT business_date FROM referral_daily_settlements WHERE business_date < ?
) dates ORDER BY business_date`)).
		WithArgs("2026-09-09", "2026-09-10", "2026-09-10").
		WillReturnError(context.Canceled)
	if err := settlePass(context.Background(), db, &recordingSettler{}, time.Date(2026, 9, 10, 0, 5, 0, 0, time.FixedZone("CST", 8*3600))); err == nil {
		t.Fatal("expected cancellation")
	}
}
