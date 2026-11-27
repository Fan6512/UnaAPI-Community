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
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/compatibilityworker"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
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
	startupTimeout := durationEnv("WORKER_STARTUP_TIMEOUT", 5*time.Second, time.Second, time.Minute)
	canaryTimeout := durationEnv("NEWAPI_INTERNAL_CANARY_TIMEOUT", 35*time.Second, time.Second, time.Minute)
	candidateSize := intEnv("COMPATIBILITY_CANDIDATE_BATCH_SIZE", 100, 1, 100)
	reviewSize := intEnv("COMPATIBILITY_REVIEW_SAMPLE_SIZE", 20, 1, 100)
	candidateInterval := durationEnv("COMPATIBILITY_CANDIDATE_INTERVAL", time.Hour, time.Minute, 24*time.Hour)
	reviewInterval := durationEnv("COMPATIBILITY_REVIEW_INTERVAL", 24*time.Hour, time.Hour, 7*24*time.Hour)
	if startupTimeout <= 0 || canaryTimeout <= 0 || candidateSize == 0 || reviewSize == 0 || candidateInterval <= 0 || reviewInterval <= 0 {
		return errors.New("compatibility worker configuration is invalid")
	}
	adapter, err := newapi.NewCanaryHTTPAdapter(newapi.CanaryHTTPAdapterConfig{BaseURL: baseURL, MachineCredential: credential, Timeout: canaryTimeout})
	if err != nil {
		return fmt.Errorf("configure NewAPI canary verifier: %w", err)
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
	runner := compatibilityworker.Runner{Repository: billingmysql.New(db), Verifier: adapter}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runner.Run(ctx, compatibilityworker.ScheduleConfig{
		CandidateBatchSize: candidateSize, CandidateInterval: candidateInterval,
		ReviewSampleSize: reviewSize, ReviewInterval: reviewInterval,
	}, nil, logCycle)
}

func logCycle(report compatibilityworker.CycleReport, err error) {
	if err != nil {
		log.Printf("compatibility_worker status=error candidates_seen=%d candidates_enabled=%d candidates_failed=%d enabled_reviewed=%d enabled_failed=%d error=unavailable", report.CandidatesSeen, report.CandidatesEnabled, report.CandidatesFailed, report.EnabledReviewed, report.EnabledFailed)
		return
	}
	log.Printf("compatibility_worker status=ok candidates_seen=%d candidates_enabled=%d candidates_failed=%d enabled_reviewed=%d enabled_failed=%d", report.CandidatesSeen, report.CandidatesEnabled, report.CandidatesFailed, report.EnabledReviewed, report.EnabledFailed)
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

func durationEnv(key string, fallback, minimum, maximum time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed < minimum || parsed > maximum {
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
