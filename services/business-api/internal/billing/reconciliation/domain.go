package reconciliation

import (
	"context"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
)

type Severity string

const (
	SeverityWarning  Severity = "warning"
	SeverityCritical Severity = "critical"
)

type Finding struct {
	Code       string
	Severity   Severity
	ResourceID string
	Detail     map[string]any
}

type Repository interface {
	LocalFindings(context.Context, time.Time, int) ([]Finding, error)
	ClassifySourceIDs(context.Context, []string) (map[string]string, error)
}

type AuditSink interface {
	RecordFinding(context.Context, Finding, time.Time) error
}

type Source interface {
	ListBillingLogs(context.Context, ingest.PageRequest) (ingest.Page, error)
}

const FindingServingMirrorDrift = "serving_mirror_drift"
