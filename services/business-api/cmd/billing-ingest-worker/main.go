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
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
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
	overlap := durationEnv("INGEST_OVERLAP_SECONDS", 300*time.Second)
	if overlap != 300*time.Second {
		return errors.New("INGEST_OVERLAP_SECONDS is fixed at 300 for the calibrated closed interval contract")
	}
	pageSize := intEnv("INGEST_PAGE_SIZE", 200, 1, 1000)
	holdMaxRetry := intEnv("INGEST_HOLD_MAX_RETRY", 12, 1, 1000)
	holdBatchSize := intEnv("INGEST_HOLD_BATCH_SIZE", 100, 1, 1000)
	logTimeout := durationEnv("NEWAPI_INTERNAL_LOG_TIMEOUT", 10*time.Second)
	startupTimeout := durationEnv("WORKER_STARTUP_TIMEOUT", 5*time.Second)
	sweepInterval := durationEnv("INGEST_SWEEP_INTERVAL", 6*time.Hour)
	poll := durationEnv("INGEST_POLL_INTERVAL", 60*time.Second)
	holdPoll := durationEnv("INGEST_HOLD_RETRY_INTERVAL", 5*time.Minute)
	if pageSize == 0 || holdMaxRetry == 0 || holdBatchSize == 0 || logTimeout <= 0 || startupTimeout <= 0 || sweepInterval <= 0 || poll <= 0 || holdPoll <= 0 {
		return errors.New("billing ingest worker configuration is invalid")
	}
	adapter, err := newapi.NewLogHTTPAdapter(newapi.LogHTTPAdapterConfig{BaseURL: baseURL, MachineCredential: credential, Timeout: logTimeout})
	if err != nil {
		return fmt.Errorf("configure NewAPI billing log adapter: %w", err)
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
	service, err := ingest.NewService(adapter, ingestmysql.New(db), ingest.Config{
		SourceName: ingest.DefaultSource, Overlap: overlap, PageSize: pageSize, HoldMaxRetry: holdMaxRetry,
		SweepInterval: sweepInterval,
	})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pollTicker := time.NewTicker(poll)
	holdTicker := time.NewTicker(holdPoll)
	defer pollTicker.Stop()
	defer holdTicker.Stop()
	runIngest(ctx, service)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-pollTicker.C:
			runIngest(ctx, service)
		case <-holdTicker.C:
			resolved, deferred, err := service.RetryHeld(ctx, holdBatchSize)
			if err != nil {
				log.Printf("billing_ingest_hold_retry status=error error=%v", neutralError(err))
			} else {
				log.Printf("billing_ingest_hold_retry status=ok resolved=%d deferred=%d", resolved, deferred)
			}
		}
	}
}

func runIngest(ctx context.Context, service *ingest.Service) {
	report, err := service.RunOnce(ctx)
	if err != nil {
		log.Printf("billing_ingest status=error fetched=%d pages=%d error=%v", report.Fetched, report.Pages, neutralError(err))
		return
	}
	watermark := "none"
	if report.Watermark != nil {
		watermark = report.Watermark.CreatedAt.UTC().Format(time.RFC3339) + "/" + report.Watermark.ID
	}
	log.Printf("billing_ingest status=ok fetched=%d inserted=%d duplicate=%d held=%d pages=%d sweep=%t watermark=%s", report.Fetched, report.Inserted, report.Duplicate, report.Held, report.Pages, report.Sweep, watermark)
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
	if key == "INGEST_OVERLAP_SECONDS" {
		seconds, err := strconv.Atoi(value)
		if err != nil || seconds <= 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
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

func neutralError(err error) string {
	switch {
	case errors.Is(err, ingest.ErrHistoryWindow):
		return "source_history_window"
	case errors.Is(err, ingest.ErrSourceContract):
		return "source_contract"
	case errors.Is(err, ingest.ErrSourceDrift):
		return "source_drift"
	default:
		return "unavailable"
	}
}
