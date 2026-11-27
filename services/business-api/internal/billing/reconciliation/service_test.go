package reconciliation

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
)

type fakeSource struct {
	pages []ingest.Page
	index int
}

func (s *fakeSource) ListBillingLogs(context.Context, ingest.PageRequest) (ingest.Page, error) {
	if s.index >= len(s.pages) {
		return ingest.Page{}, nil
	}
	page := s.pages[s.index]
	s.index++
	return page, nil
}

type fakeRepository struct {
	localFindings []Finding
	classified    map[string]string
	classifyIDs   [][]string
}

func (r *fakeRepository) LocalFindings(context.Context, time.Time, int) ([]Finding, error) {
	return append([]Finding(nil), r.localFindings...), nil
}

func (r *fakeRepository) ClassifySourceIDs(_ context.Context, ids []string) (map[string]string, error) {
	r.classifyIDs = append(r.classifyIDs, append([]string(nil), ids...))
	out := make(map[string]string, len(ids))
	for _, id := range ids {
		if value, ok := r.classified[id]; ok {
			out[id] = value
		}
	}
	return out, nil
}

type fakeAudit struct {
	records []Finding
	err     error
}

func (a *fakeAudit) RecordFinding(_ context.Context, finding Finding, _ time.Time) error {
	if a.err != nil {
		return a.err
	}
	a.records = append(a.records, finding)
	return nil
}

func sourceRow(id string, createdAt time.Time) ingest.RawRow {
	return ingest.RawRow{ID: id, CreatedAt: createdAt, TokenID: "123", UpstreamModel: "model", RequestPath: "/v1/chat/completions", Status: billing.RequestSuccess}
}

func newReconciliationService(t *testing.T, source ingest.Source, repo *fakeRepository, audit *fakeAudit, now time.Time) *Service {
	t.Helper()
	service, err := NewService(repo, source, audit, Config{PageSize: 2, LocalLimit: 10, Window: 24 * time.Hour, StaleAfter: 10 * time.Minute, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return service
}

func TestRunOnceClassifiesOnlyRowsOutsideStaleWindow(t *testing.T) {
	now := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	repo := &fakeRepository{classified: map[string]string{"old": "accepted"}}
	source := &fakeSource{pages: []ingest.Page{{Rows: []ingest.RawRow{
		sourceRow("old", now.Add(-20*time.Minute)),
		sourceRow("recent", now.Add(-2*time.Minute)),
	}}}}
	audit := &fakeAudit{}
	report, err := newReconciliationService(t, source, repo, audit, now).RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if report.SourceRows != 2 || report.Findings != 0 || report.Critical != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if len(repo.classifyIDs) != 1 || len(repo.classifyIDs[0]) != 1 || repo.classifyIDs[0][0] != "old" {
		t.Fatalf("stale-window classification: %#v", repo.classifyIDs)
	}
}

func TestRunOnceRecordsDuplicateAndMissingSourceFindings(t *testing.T) {
	now := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	repo := &fakeRepository{classified: map[string]string{}}
	source := &fakeSource{pages: []ingest.Page{{Rows: []ingest.RawRow{
		sourceRow("dup", now.Add(-20*time.Minute)),
		sourceRow("dup", now.Add(-19*time.Minute)),
	}}}}
	audit := &fakeAudit{}
	report, err := newReconciliationService(t, source, repo, audit, now).RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if report.Findings != 2 || report.Critical != 2 || len(audit.records) != 2 {
		t.Fatalf("unexpected report/audit: %+v %#v", report, audit.records)
	}
	if audit.records[0].Code != "source_duplicate_id" || audit.records[1].Code != "source_log_missing_locally" {
		t.Fatalf("finding order: %#v", audit.records)
	}
}

func TestRunOnceFailsClosedOnUnstablePageOrderOrCursor(t *testing.T) {
	now := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	repo := &fakeRepository{classified: map[string]string{"a": "accepted", "b": "accepted"}}
	source := &fakeSource{pages: []ingest.Page{{Rows: []ingest.RawRow{
		sourceRow("b", now.Add(-20*time.Minute)),
		sourceRow("a", now.Add(-20*time.Minute)),
	}}}}
	_, err := newReconciliationService(t, source, repo, &fakeAudit{}, now).RunOnce(context.Background())
	if !errors.Is(err, ingest.ErrSourceContract) {
		t.Fatalf("expected source contract error, got %v", err)
	}
}

func TestRunOnceReturnsAuditFailureWithoutClaimingSuccess(t *testing.T) {
	now := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	repo := &fakeRepository{classified: map[string]string{}}
	source := &fakeSource{pages: []ingest.Page{{Rows: []ingest.RawRow{
		sourceRow("missing", now.Add(-20*time.Minute)),
	}}}}
	auditErr := errors.New("audit unavailable")
	report, err := newReconciliationService(t, source, repo, &fakeAudit{err: auditErr}, now).RunOnce(context.Background())
	if !errors.Is(err, auditErr) {
		t.Fatalf("expected audit error, got %v", err)
	}
	if report.Findings != 0 || report.Critical != 0 {
		t.Fatalf("failed audit must not report committed findings: %+v", report)
	}
}

func TestRunOnceCountsServingMirrorDrift(t *testing.T) {
	now := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	repo := &fakeRepository{localFindings: []Finding{{Code: FindingServingMirrorDrift, Severity: SeverityCritical, ResourceID: "mapping-1"}}}
	source := &fakeSource{pages: []ingest.Page{{Rows: nil}}}
	audit := &fakeAudit{}
	report, err := newReconciliationService(t, source, repo, audit, now).RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if report.ServingDrift != 1 || report.Critical != 1 || len(audit.records) != 1 {
		t.Fatalf("unexpected serving drift report: %+v %#v", report, audit.records)
	}
}
