package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

type safetySource struct {
	rows  []RawRow
	calls int
}

func (s *safetySource) ListBillingLogs(_ context.Context, request PageRequest) (Page, error) {
	s.calls++
	page := Page{Rows: s.rows, HistoryKnown: true}
	if len(s.rows) > 0 {
		page.HistoryStart = &Cursor{CreatedAt: request.Start, ID: "fixture-boundary"}
	}
	return page, nil
}

type sourceFailure struct {
	code string
	row  *RawRow
}
type safetyRepository struct {
	Repository
	state             State
	holds             []RawRow
	failures          []sourceFailure
	holdErr, auditErr error
	saved             bool
}

func (r *safetyRepository) LoadState(context.Context, string, time.Duration) (State, error) {
	return r.state, nil
}
func (r *safetyRepository) SaveState(_ context.Context, s State, _ time.Time, _ bool) error {
	r.saved = true
	r.state = s
	return nil
}
func (r *safetyRepository) StoreHold(_ context.Context, row RawRow, reason HoldReason, p json.RawMessage, _ time.Time) (bool, error) {
	if reason != HoldMalformed || !json.Valid(p) {
		panic("hold lost malformed evidence")
	}
	r.holds = append(r.holds, row)
	return r.holdErr == nil, r.holdErr
}
func (r *safetyRepository) RecordSourceFailure(_ context.Context, code string, row *RawRow, _ time.Time) error {
	r.failures = append(r.failures, sourceFailure{code, row})
	return r.auditErr
}
func safetyService(t *testing.T, rows []RawRow, repo *safetyRepository, now time.Time) (*Service, *safetySource) {
	t.Helper()
	source := &safetySource{rows: rows}
	s, err := NewService(source, repo, Config{Overlap: 300 * time.Second, PageSize: 10, HoldMaxRetry: 3, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return s, source
}

func TestStableCursorContractFailureIsHeldAndDoesNotBlockNextRow(t *testing.T) {
	now := time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)
	repo := &safetyRepository{}
	s, _ := safetyService(t, []RawRow{{ID: "1", CreatedAt: now.Add(-time.Minute)}, {ID: "2", CreatedAt: now}}, repo, now)
	report, err := s.RunOnce(context.Background())
	if err != nil || report.Held != 2 || len(repo.holds) != 2 || !repo.saved || repo.state.Watermark.ID != "2" {
		t.Fatalf("report=%+v err=%v repo=%+v", report, err, repo)
	}
}

func TestUnstableSourceCursorAndDriftPreserveEvidenceWithoutAdvancing(t *testing.T) {
	now := time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)
	for _, drift := range []bool{false, true} {
		repo := &safetyRepository{}
		row := RawRow{ID: "", CreatedAt: now}
		want, code := ErrSourceContract, "source_contract"
		if drift {
			row.ID = "stored"
			repo.holdErr = ErrSourceDrift
			want, code = ErrSourceDrift, "source_drift"
		}
		s, _ := safetyService(t, []RawRow{row}, repo, now)
		_, err := s.RunOnce(context.Background())
		if !errors.Is(err, want) || repo.saved || len(repo.failures) != 1 || repo.failures[0].code != code || repo.failures[0].row.ID != row.ID {
			t.Fatalf("drift=%v err=%v repo=%+v", drift, err, repo)
		}
	}
}

func TestHistoricalCoverageGapStopsBeforeReadingOrSaving(t *testing.T) {
	now := time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)
	old := now.Add(-25 * time.Hour)
	repo := &safetyRepository{state: State{LastSuccess: &old}}
	s, source := safetyService(t, nil, repo, now)
	_, err := s.RunOnce(context.Background())
	if !errors.Is(err, ErrHistoryWindow) || source.calls != 0 || repo.saved || len(repo.failures) != 1 || repo.failures[0].code != "source_history_window" {
		t.Fatalf("err=%v source=%+v repo=%+v", err, source, repo)
	}
	// 未经人工核清不会因重试悄悄移动窗口。
	_, err = s.RunOnce(context.Background())
	if !errors.Is(err, ErrHistoryWindow) || source.calls != 0 || repo.saved {
		t.Fatal("gap auto-cleared")
	}
}

func TestSourceFailureAuditErrorIsNotHidden(t *testing.T) {
	now := time.Now().UTC()
	auditErr := errors.New("audit unavailable")
	repo := &safetyRepository{auditErr: auditErr}
	s, _ := safetyService(t, []RawRow{{CreatedAt: now}}, repo, now)
	_, err := s.RunOnce(context.Background())
	if !errors.Is(err, ErrSourceContract) || !errors.Is(err, auditErr) || repo.saved {
		t.Fatalf("err=%v", err)
	}
}

type resolvedDriftRepository struct {
	*safetyRepository
	retry []Hold
}

func (r *resolvedDriftRepository) ResolveAttribution(context.Context, string) (Attribution, error) {
	return Attribution{UserID: "user", APIKeyID: "key"}, nil
}
func (r *resolvedDriftRepository) ResolveCatalog(context.Context, string, *uint64) (CatalogSnapshot, error) {
	price := billing.Price(1)
	return CatalogSnapshot{Model: "model", Pricing: billing.ModelPricing{Status: billing.PricingActive, V1Status: billing.V1Enabled, Unit: billing.PerToken, InputPrice: &price, OutputPrice: &price, CacheHitRatio: billing.FullPrice}}, nil
}
func (r *resolvedDriftRepository) StoreResolved(context.Context, billing.RequestLog, time.Time) (bool, error) {
	return false, ErrSourceDrift
}
func (r *resolvedDriftRepository) ListRetryableHolds(context.Context, time.Time, int) ([]Hold, error) {
	return r.retry, nil
}

func TestResolvedDriftIsAuditedForIngestAndHeldRetry(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	row := RawRow{ID: "42", TokenID: "123", UpstreamModel: "upstream", RequestPath: "/v1/unknown", Status: billing.RequestFailed, CreatedAt: now}
	payload, _ := RedactLogRow(row)
	for _, retry := range []bool{false, true} {
		repo := &resolvedDriftRepository{safetyRepository: &safetyRepository{}, retry: []Hold{{ID: "hold", RedactedPayload: payload}}}
		s, err := NewService(&safetySource{rows: []RawRow{row}}, repo, Config{Overlap: 300 * time.Second, PageSize: 10, HoldMaxRetry: 3, Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		if retry {
			_, _, err = s.RetryHeld(context.Background(), 10)
		} else {
			_, err = s.RunOnce(context.Background())
		}
		if !errors.Is(err, ErrSourceDrift) || repo.saved || len(repo.failures) != 1 || repo.failures[0].row.ID != "42" || repo.failures[0].code != "source_drift" {
			t.Fatalf("retry=%v err=%v repo=%+v", retry, err, repo)
		}
	}
}

func TestMalformedHoldUsesCanonicalCursorIdentity(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	repo := &safetyRepository{}
	s, _ := safetyService(t, []RawRow{{ID: " 42 ", CreatedAt: now.Add(100 * time.Millisecond)}}, repo, now)
	if _, err := s.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.holds) != 1 || repo.holds[0].ID != "42" || !repo.holds[0].CreatedAt.Equal(now) || repo.state.Watermark.ID != "42" {
		t.Fatalf("noncanonical hold: %+v", repo)
	}
}

type historySource struct {
	page Page
	err  error
}

func (s historySource) ListBillingLogs(context.Context, PageRequest) (Page, error) {
	return s.page, s.err
}

func TestFirstIngestRequiresProvenSourceHistoryBeforeAnyWrite(t *testing.T) {
	now := time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)
	recent := Cursor{CreatedAt: now.Add(-time.Hour), ID: "1"}
	old := Cursor{CreatedAt: now.Add(-25 * time.Hour), ID: "old"}
	row := RawRow{ID: "1", CreatedAt: recent.CreatedAt}
	for _, tc := range []struct {
		name string
		page Page
		err  error
		want error
	}{
		{name: "known empty", page: Page{HistoryKnown: true}},
		{name: "known recent", page: Page{HistoryKnown: true, HistoryStart: &recent, Rows: []RawRow{row}}},
		{name: "old source with recent row", page: Page{HistoryKnown: true, HistoryStart: &old, Rows: []RawRow{row}}, want: ErrHistoryWindow},
		{name: "unknown empty", want: ErrHistoryWindow},
		{name: "unknown with recent row", page: Page{Rows: []RawRow{row}}, want: ErrHistoryWindow},
		{name: "false empty", page: Page{HistoryKnown: true, Rows: []RawRow{row}}, want: ErrSourceContract},
		{name: "inconsistent oldest", page: Page{HistoryKnown: true, HistoryStart: &Cursor{CreatedAt: now, ID: "2"}, Rows: []RawRow{row}}, want: ErrSourceContract},
		{name: "source failed", err: errors.New("source unavailable"), want: errors.New("source unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &safetyRepository{}
			s, err := NewService(historySource{page: tc.page, err: tc.err}, repo, Config{Overlap: time.Minute, PageSize: 10, HoldMaxRetry: 3, Now: func() time.Time { return now }})
			if err != nil {
				t.Fatal(err)
			}
			for attempt := 0; attempt < 2; attempt++ {
				_, err = s.RunOnce(context.Background())
				if tc.want == nil {
					if err != nil || !repo.saved {
						t.Fatalf("initialization failed: %v", err)
					}
					break
				}
				if err == nil || tc.err == nil && !errors.Is(err, tc.want) || repo.saved || len(repo.holds) != 0 || repo.state.Watermark != nil {
					t.Fatalf("unsafe initialization: err=%v repo=%+v", err, repo)
				}
				if tc.err == nil && len(repo.failures) != attempt+1 {
					t.Fatalf("failure not observable: %+v", repo.failures)
				}
			}
		})
	}
}

func TestInitializedIngestDoesNotRequireNewHistoryMetadata(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, state := range []State{
		{LastSuccess: &now},
		{Watermark: &Cursor{CreatedAt: now.Add(-time.Hour), ID: "old"}},
	} {
		repo := &safetyRepository{state: state}
		s, err := NewService(historySource{}, repo, Config{Overlap: time.Minute, PageSize: 10, HoldMaxRetry: 3, Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.RunOnce(context.Background()); err != nil || !repo.saved {
			t.Fatalf("existing cursor interrupted: %v", err)
		}
	}
}
