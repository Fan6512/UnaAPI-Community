package reconciliation

import (
	"context"
	"fmt"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
)

type Config struct {
	PageSize   int
	LocalLimit int
	Window     time.Duration
	StaleAfter time.Duration
	Now        func() time.Time
}

type Service struct {
	repository Repository
	source     Source
	audit      AuditSink
	config     Config
}

type Report struct {
	SourceRows int
	Findings   int
	Critical   int
	ServingDrift int
}

func NewService(repository Repository, source Source, audit AuditSink, config Config) (*Service, error) {
	if repository == nil || source == nil || audit == nil {
		return nil, fmt.Errorf("%w: reconciliation dependencies are required", billing.ErrValidation)
	}
	if config.PageSize < 1 || config.PageSize > 1000 || config.LocalLimit < 1 || config.LocalLimit > 10000 {
		return nil, billing.ErrValidation
	}
	if config.Window <= 0 {
		config.Window = 24 * time.Hour
	}
	if config.StaleAfter <= 0 {
		config.StaleAfter = 10 * time.Minute
	}
	if config.StaleAfter >= config.Window {
		return nil, fmt.Errorf("%w: reconciliation stale window must be smaller than source window", billing.ErrValidation)
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	return &Service{repository: repository, source: source, audit: audit, config: config}, nil
}

func (s *Service) RunOnce(ctx context.Context) (Report, error) {
	now := s.config.Now().UTC().Truncate(time.Second)
	staleBefore := now.Add(-s.config.StaleAfter)
	findings, err := s.repository.LocalFindings(ctx, staleBefore, s.config.LocalLimit)
	if err != nil {
		return Report{}, err
	}
	report := Report{}
	seen := make(map[string]struct{})
	var after *ingest.Cursor
	for {
		page, err := s.source.ListBillingLogs(ctx, ingest.PageRequest{Start: now.Add(-s.config.Window), End: now, After: after, Limit: s.config.PageSize})
		if err != nil {
			return report, fmt.Errorf("reconciliation source read: %w", err)
		}
		if len(page.Rows) > s.config.PageSize || (page.HasMore && len(page.Rows) == 0) {
			return report, ingest.ErrSourceContract
		}
		ids := make([]string, 0, len(page.Rows))
		var previous *ingest.Cursor
		for _, row := range page.Rows {
			cursor, err := ingest.SourceCursor(row)
			if err != nil || cursor.CreatedAt.After(now.Add(10*time.Minute)) {
				return report, ingest.ErrSourceContract
			}
			if after != nil && ingest.CompareCursor(*after, cursor) >= 0 {
				return report, ingest.ErrSourceContract
			}
			if previous != nil && ingest.CompareCursor(*previous, cursor) >= 0 {
				return report, ingest.ErrSourceContract
			}
			value := cursor
			previous = &value
			if _, exists := seen[cursor.ID]; exists {
				findings = append(findings, Finding{Code: "source_duplicate_id", Severity: SeverityCritical, ResourceID: cursor.ID, Detail: map[string]any{"newapi_log_id": cursor.ID}})
				continue
			}
			seen[cursor.ID] = struct{}{}
			// 给日志摄取保留确定的陈旧窗口，避免把正常传播延迟误报为本地缺失。
			if !cursor.CreatedAt.After(staleBefore) {
				ids = append(ids, cursor.ID)
			}
		}
		report.SourceRows += len(page.Rows)
		classified, err := s.repository.ClassifySourceIDs(ctx, ids)
		if err != nil {
			return report, err
		}
		for _, id := range ids {
			switch classified[id] {
			case "":
				findings = append(findings, Finding{Code: "source_log_missing_locally", Severity: SeverityCritical, ResourceID: id, Detail: map[string]any{"newapi_log_id": id}})
			case "conflict":
				findings = append(findings, Finding{Code: "source_log_in_request_and_hold", Severity: SeverityCritical, ResourceID: id, Detail: map[string]any{"newapi_log_id": id}})
			}
		}
		if !page.HasMore {
			break
		}
		if page.NextCursor == nil || !page.NextCursor.Valid() || previous == nil {
			return report, ingest.ErrSourceContract
		}
		next := ingest.Cursor{CreatedAt: page.NextCursor.CreatedAt.UTC().Truncate(time.Second), ID: page.NextCursor.ID}
		if ingest.CompareCursor(*previous, next) != 0 || (after != nil && ingest.CompareCursor(*after, next) >= 0) {
			return report, ingest.ErrSourceContract
		}
		after = &next
	}
	for _, finding := range findings {
		if err := s.audit.RecordFinding(ctx, finding, now); err != nil {
			return report, err
		}
		report.Findings++
		if finding.Code == FindingServingMirrorDrift {
			report.ServingDrift++
		}
		if finding.Severity == SeverityCritical {
			report.Critical++
		}
	}
	return report, nil
}
