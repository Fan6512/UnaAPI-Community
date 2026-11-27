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
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/reconciliation"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/imageapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	riskmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk/mysqlrepo"
)

func main() {
	if err := run(); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func run() error {
	dsn := strings.TrimSpace(os.Getenv("MYSQL_DSN"))
	baseURL := strings.TrimSpace(os.Getenv("NEWAPI_INTERNAL_BASE_URL"))
	credential, err := readCredential()
	if err != nil {
		return err
	}
	if dsn == "" || baseURL == "" || credential == "" {
		return errors.New("MYSQL_DSN, NEWAPI_INTERNAL_BASE_URL and NewAPI machine credential are required")
	}
	logTimeout := durationEnv("NEWAPI_INTERNAL_LOG_TIMEOUT", 10*time.Second)
	startupTimeout := durationEnv("WORKER_STARTUP_TIMEOUT", 5*time.Second)
	pageSize := intEnv("RECONCILE_PAGE_SIZE", 200, 1, 1000)
	localLimit := intEnv("RECONCILE_LOCAL_LIMIT", 2000, 1, 10000)
	window := durationEnv("RECONCILE_SOURCE_WINDOW", 24*time.Hour)
	staleAfter := durationEnv("RECONCILE_INGEST_STALE_AFTER", 10*time.Minute)
	interval := durationEnv("RECONCILE_INTERVAL", 30*time.Second)
	if logTimeout <= 0 || startupTimeout <= 0 || pageSize == 0 || localLimit == 0 || window <= 0 || staleAfter <= 0 || interval <= 0 {
		return errors.New("billing reconciliation worker configuration is invalid")
	}
	adapter, err := newapi.NewLogHTTPAdapter(newapi.LogHTTPAdapterConfig{BaseURL: baseURL, MachineCredential: credential, Timeout: logTimeout})
	if err != nil {
		return fmt.Errorf("configure reconciliation source: %w", err)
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
	repository := billingmysql.New(db)
	service, err := reconciliation.NewService(repository, adapter, auditAdapter{recorder: riskmysql.New(db)}, reconciliation.Config{
		PageSize: pageSize, LocalLimit: localLimit,
		Window: window, StaleAfter: staleAfter,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	reservations := imageapi.New(db)
	for {
		// Reuse the existing stale window and a bounded batch; no new worker.
		released, releaseErr := reservations.ReleaseStaleReserved(ctx, time.Now().UTC().Add(-staleAfter), min(pageSize, 100))
		if releaseErr != nil {
			log.Printf("image_reservation_cleanup status=error released=%d error=unavailable", released)
		} else if released > 0 {
			log.Printf("image_reservation_cleanup status=ok released=%d", released)
		}
		report, err := service.RunOnce(ctx)
		if err != nil {
			log.Printf("billing_reconciliation status=error source_rows=%d findings=%d critical=%d serving_drift=%d error=unavailable", report.SourceRows, report.Findings, report.Critical, report.ServingDrift)
		} else {
			log.Printf("billing_reconciliation status=ok source_rows=%d findings=%d critical=%d serving_drift=%d", report.SourceRows, report.Findings, report.Critical, report.ServingDrift)
			if report.ServingDrift > 0 {
				log.Printf("billing_reconciliation alert=serving_mirror_drift threshold_seconds=60 count=%d", report.ServingDrift)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func readCredential() (string, error) {
	if path := strings.TrimSpace(os.Getenv("NEWAPI_INTERNAL_MACHINE_CREDENTIAL_FILE")); path != "" {
		content, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read NewAPI machine credential file: %w", err)
		}
		value := strings.TrimSpace(string(content))
		if value == "" {
			return "", errors.New("NEWAPI_INTERNAL_MACHINE_CREDENTIAL_FILE is empty")
		}
		return value, nil
	}
	return strings.TrimSpace(os.Getenv("NEWAPI_INTERNAL_MACHINE_CREDENTIAL")), nil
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
