package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	authmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
	referralmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral/mysqlrepo"
)

func main() {
	if err := run(); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func run() error {
	dsn := strings.TrimSpace(os.Getenv("MYSQL_DSN"))
	if dsn == "" {
		return errors.New("MYSQL_DSN is required")
	}
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return err
	}
	db, err := authmysql.Open(dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	service, err := referral.NewDailySettlementService(referralmysql.New(db))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// First pass repairs missed runs; every later pass also picks up late facts.
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		passCtx, cancel := context.WithTimeout(ctx, 55*time.Second)
		err := settlePass(passCtx, db, service, time.Now().In(loc))
		cancel()
		if err != nil {
			log.Print("referral_daily_settlement status=error; retry next pass")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

type dateSettler interface {
	SettleBusinessDate(context.Context, referral.BusinessDate) error
}

func settlePass(ctx context.Context, db *sql.DB, service dateSettler, now time.Time) error {
	today := referral.BusinessDateFromTime(now)
	start, _, err := referral.BusinessDateBounds(today)
	if err != nil {
		return err
	}
	previous := referral.BusinessDateFromTime(start.AddDate(0, 0, -1))
	rows, err := db.QueryContext(ctx, `SELECT business_date FROM (
SELECT CAST(? AS DATE) AS business_date
UNION SELECT rebate_business_date FROM transactions WHERE rebate_business_date < ?
UNION SELECT business_date FROM referral_daily_settlements WHERE business_date < ?
) dates ORDER BY business_date`, string(previous), string(today), string(today))
	if err != nil {
		return fmt.Errorf("load daily dates: %w", err)
	}
	var dates []referral.BusinessDate
	for rows.Next() {
		var date time.Time
		if err := rows.Scan(&date); err != nil {
			rows.Close()
			return err
		}
		dates = append(dates, referral.BusinessDate(date.Format("2006-01-02")))
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var failures []error
	for _, date := range dates {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := service.SettleBusinessDate(ctx, date); err != nil {
			failures = append(failures, fmt.Errorf("settle %s: %w", date, err))
		}
	}
	return errors.Join(failures...)
}
