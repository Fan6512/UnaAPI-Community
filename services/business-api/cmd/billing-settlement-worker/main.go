package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	authmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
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
	startupTimeout := durationEnv("WORKER_STARTUP_TIMEOUT", 5*time.Second)
	interval := durationEnv("SETTLEMENT_POLL_INTERVAL", 2*time.Second)
	batchSize := intEnv("SETTLEMENT_BATCH_SIZE", 100, 1, 1000)
	if startupTimeout <= 0 || interval <= 0 || batchSize == 0 {
		return errors.New("billing settlement worker configuration is invalid")
	}
	db, err := authmysql.Open(dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	startupCtx, cancel := context.WithTimeout(context.Background(), startupTimeout)
	defer cancel()
	if err := db.PingContext(startupCtx); err != nil {
		return fmt.Errorf("ping mysql: %w", err)
	}
	walletService, err := wallet.NewService(walletmysql.New(db))
	if err != nil {
		return err
	}
	settlement, err := billing.NewSettlement(billingmysql.New(db), walletService)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		settled, skipped, err := settlement.SettleUnbilled(ctx, batchSize)
		if err != nil {
			log.Printf("billing_settlement status=error settled=%d skipped_insufficient=%d error=unavailable", settled, skipped)
		} else if settled > 0 || skipped > 0 {
			log.Printf("billing_settlement status=ok settled=%d skipped_insufficient=%d", settled, skipped)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func durationEnv(key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0
	}
	return parsed
}

func intEnv(key string, fallback, minimum, maximum int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < minimum || parsed > maximum {
		return 0
	}
	return parsed
}
