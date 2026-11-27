package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

type Config struct {
	// 仅隔离 fixture 设置；生产 worker 不暴露此开关。
	AllowFixtureImageContracts bool
	SourceName                 string
	Overlap                    time.Duration
	PageSize                   int
	HoldMaxRetry               int
	SweepInterval              time.Duration
	Now                        func() time.Time
}

type Service struct {
	source     Source
	repository Repository
	config     Config
}

type RunReport struct {
	Fetched   int
	Inserted  int
	Duplicate int
	Held      int
	Pages     int
	Sweep     bool
	Watermark *Cursor
}

func NewService(source Source, repository Repository, config Config) (*Service, error) {
	if source == nil || repository == nil {
		return nil, fmt.Errorf("%w: ingest source and repository are required", billing.ErrValidation)
	}
	if config.SourceName == "" {
		config.SourceName = DefaultSource
	}
	if config.SweepInterval <= 0 {
		config.SweepInterval = 6 * time.Hour
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	if err := ValidateConfig(config.SourceName, config.Overlap, config.PageSize, config.HoldMaxRetry); err != nil {
		return nil, err
	}
	return &Service{source: source, repository: repository, config: config}, nil
}

func (s *Service) RunOnce(ctx context.Context) (report RunReport, runErr error) {
	now := s.config.Now().UTC().Truncate(time.Second)
	var failedRow *RawRow
	defer func() {
		code := ""
		switch {
		case errors.Is(runErr, ErrHistoryWindow):
			code = "source_history_window"
		case errors.Is(runErr, ErrSourceDrift):
			code = "source_drift"
		case errors.Is(runErr, ErrSourceContract):
			code = "source_contract"
		}
		if code != "" {
			// 冲突候选单独留审计，原 request/hold 不覆盖；审计失败也不得报成功。
			runErr = errors.Join(runErr, s.repository.RecordSourceFailure(ctx, code, failedRow, now))
		}
	}()
	state, err := s.repository.LoadState(ctx, s.config.SourceName, s.config.Overlap)
	if err != nil {
		return RunReport{}, err
	}
	// 只凭 24h 查询无法证明停机期间完整性，必须人工核查，不能静默补扣历史。
	floor := now.Add(-24 * time.Hour)
	if (state.LastSuccess != nil && state.LastSuccess.Before(floor)) || (state.LastSuccess == nil && state.Watermark != nil && state.Watermark.CreatedAt.Before(floor)) {
		return RunReport{}, ErrHistoryWindow
	}
	sweep := state.LastSweep == nil || now.Sub(state.LastSweep.UTC()) >= s.config.SweepInterval
	start := now.Add(-24 * time.Hour)
	if !sweep && state.Watermark != nil {
		start = boundedStart(now, state.Watermark.CreatedAt, state.Overlap)
	}
	report = RunReport{Sweep: sweep, Watermark: state.Watermark}
	var after *Cursor
	for {
		page, err := s.source.ListBillingLogs(ctx, PageRequest{Start: start, End: now, After: after, Limit: s.config.PageSize})
		if err != nil {
			return report, fmt.Errorf("fetch billing log page: %w", err)
		}
		report.Pages++
		if report.Pages == 1 && state.LastSuccess == nil && state.Watermark == nil {
			if !page.HistoryKnown || page.HistoryStart != nil && page.HistoryStart.CreatedAt.Before(floor) {
				return report, ErrHistoryWindow
			}
			if page.HistoryStart == nil && (len(page.Rows) != 0 || page.HasMore) || page.HistoryStart != nil && (!page.HistoryStart.Valid() || page.HistoryStart.CreatedAt.After(now)) {
				return report, fmt.Errorf("%w: invalid initial source history boundary", ErrSourceContract)
			}
			for _, raw := range page.Rows {
				if raw.CreatedAt.Before(page.HistoryStart.CreatedAt) {
					return report, fmt.Errorf("%w: source row predates initial history boundary", ErrSourceContract)
				}
			}
		}
		if len(page.Rows) > s.config.PageSize || (page.HasMore && len(page.Rows) == 0) {
			return report, fmt.Errorf("%w: invalid page size or empty continuation", ErrSourceContract)
		}
		var previous *Cursor
		for _, raw := range page.Rows {
			candidate := raw
			failedRow = &candidate
			cursor, err := SourceCursor(raw)
			if err != nil {
				return report, err
			}
			if cursor.CreatedAt.After(now.Add(10 * time.Minute)) {
				return report, fmt.Errorf("%w: created_at is unexpectedly in the future", ErrSourceContract)
			}
			if after != nil && CompareCursor(*after, cursor) >= 0 {
				return report, fmt.Errorf("%w: page row did not advance after cursor", ErrSourceContract)
			}
			if previous != nil && CompareCursor(*previous, cursor) >= 0 {
				return report, fmt.Errorf("%w: page order is not strictly stable", ErrSourceContract)
			}
			value := cursor
			previous = &value

			parsed, parseErr := ParseLogRow(raw)
			if parseErr != nil {
				// 分页身份已确认：token 等行内合同错误可持久化 hold，避免阻塞其他用户。
				if err := s.storeMalformed(ctx, raw, now); err != nil {
					return report, err
				}
				report.Held++
				report.Fetched++
				advanceWatermark(&report, cursor)
				continue
			}
			inserted, held, err := s.processParsed(ctx, parsed, now)
			if err != nil {
				return report, err
			}
			report.Fetched++
			if held {
				report.Held++
			} else if inserted {
				report.Inserted++
			} else {
				report.Duplicate++
			}
			advanceWatermark(&report, cursor)
		}
		failedRow = nil
		if !page.HasMore {
			break
		}
		if page.NextCursor == nil || !page.NextCursor.Valid() || previous == nil {
			return report, fmt.Errorf("%w: continuation cursor missing", ErrSourceContract)
		}
		next := Cursor{CreatedAt: page.NextCursor.CreatedAt.UTC().Truncate(time.Second), ID: page.NextCursor.ID}
		if CompareCursor(*previous, next) != 0 {
			return report, fmt.Errorf("%w: continuation cursor must equal the final page row", ErrSourceContract)
		}
		if after != nil && CompareCursor(*after, next) >= 0 {
			return report, fmt.Errorf("%w: continuation cursor did not advance", ErrSourceContract)
		}
		after = &next
	}
	state.Watermark = report.Watermark
	if err := s.repository.SaveState(ctx, state, now, sweep); err != nil {
		return report, err
	}
	return report, nil
}

// boundedStart 保证普通轮询也遵守 NewAPI 的最多 24 小时查询窗口。
func boundedStart(now, watermark time.Time, overlap time.Duration) time.Time {
	start := watermark.Add(-overlap)
	floor := now.Add(-24 * time.Hour)
	if start.Before(floor) {
		return floor
	}
	return start
}

func (s *Service) RetryHeld(ctx context.Context, limit int) (resolved int, deferred int, err error) {
	if limit < 1 || limit > 1000 {
		return 0, 0, billing.ErrValidation
	}
	now := s.config.Now().UTC().Truncate(time.Second)
	holds, err := s.repository.ListRetryableHolds(ctx, now, limit)
	if err != nil {
		return 0, 0, err
	}
	for _, hold := range holds {
		if hold.Reason == HoldImageContractPending {
			deferred++
			continue
		}
		raw, decodeErr := DecodeRedactedLogRow(hold.RedactedPayload)
		if decodeErr != nil {
			if err := s.deferHold(ctx, hold, HoldMalformed, now); err != nil {
				return resolved, deferred, err
			}
			deferred++
			continue
		}
		if IsImageRow(raw) && !CanRetryTypedImage(raw, hold.Reason) {
			deferred++
			continue
		}
		parsed, parseErr := ParseLogRow(raw)
		if parseErr != nil || parsed.Raw.CreatedAt.After(now.Add(10*time.Minute)) {
			if err := s.deferHold(ctx, hold, HoldMalformed, now); err != nil {
				return resolved, deferred, err
			}
			deferred++
			continue
		}
		log, resolveErr := s.buildResolved(ctx, parsed)
		if resolveErr != nil {
			reason, ok := HoldReasonFor(resolveErr)
			if !ok {
				if !errors.Is(resolveErr, billing.ErrValidation) {
					return resolved, deferred, resolveErr
				}
				reason = HoldMalformed
			}
			if err := s.deferHold(ctx, hold, reason, now); err != nil {
				return resolved, deferred, err
			}
			deferred++
			continue
		}
		if _, err := s.repository.StoreResolved(ctx, log, now); err != nil {
			if errors.Is(err, ErrSourceDrift) {
				err = errors.Join(err, s.repository.RecordSourceFailure(ctx, "source_drift", &raw, now))
			}
			return resolved, deferred, err
		}
		resolved++
	}
	return resolved, deferred, nil
}

func CanRetryTypedImage(row RawRow, reason HoldReason) bool {
	return reason == HoldPricingMissing && row.IdentityRequired && row.RequestPriceIdentity.Validate() == nil && row.ExecutionIdentity.Validate() == nil && row.ImageFacts != nil
}

func (s *Service) processParsed(ctx context.Context, row ParsedRow, now time.Time) (inserted bool, held bool, err error) {
	log, err := s.buildResolved(ctx, row)
	if err != nil {
		if reason, ok := HoldReasonFor(err); ok {
			return s.hold(ctx, row.Raw, reason, now)
		}
		if errors.Is(err, billing.ErrValidation) {
			return s.hold(ctx, row.Raw, HoldMalformed, now)
		}
		return false, false, err
	}
	inserted, err = s.repository.StoreResolved(ctx, log, now)
	return inserted, false, err
}

func (s *Service) buildResolved(ctx context.Context, row ParsedRow) (billing.RequestLog, error) {
	// 已存文本及图片均先比对原始事实并重用旧快照，不依赖当前目录或价格。
	if stored, ok := s.repository.(StoredLogResolver); ok {
		log, found, err := stored.ResolveStoredRequestLog(ctx, row.Raw)
		if err != nil {
			return billing.RequestLog{}, err
		}
		if found {
			return log, nil
		}
	}
	if row.Raw.IdentityRequired || row.Raw.RequestPriceIdentity != nil {
		resolver, ok := s.repository.(PricedRequestResolver)
		if !ok {
			return billing.RequestLog{}, ErrPricingMissing
		}
		attribution, err := s.repository.ResolveAttribution(ctx, row.Raw.TokenID)
		if err != nil {
			return billing.RequestLog{}, err
		}
		return resolver.ResolvePricedRequest(ctx, row, attribution)
	}
	if imageContractUnknown(row.Raw) {
		if resolver, ok := s.repository.(FixedImageResolver); ok {
			fixed, err := resolver.ResolveFixedImage(ctx, row.Raw)
			if err == nil {
				// 真实 Direct API 必须携带服务端接受的价格身份，禁止降级到当前价格。
				if fixed.Contract.Scope == "real" {
					return billing.RequestLog{}, ErrPricingMissing
				}
				a, e := s.repository.ResolveAttribution(ctx, row.Raw.TokenID)
				if e != nil {
					return billing.RequestLog{}, e
				}
				id, e := billing.NewID()
				if e != nil {
					return billing.RequestLog{}, e
				}
				return BuildFixedImageRequestLog(id, row, a, fixed)
			}
			if !errors.Is(err, ErrImageContractUnknown) {
				return billing.RequestLog{}, err
			}
		}
		resolver, ok := s.repository.(ImageBindingResolver)
		if !s.config.AllowFixtureImageContracts || !ok {
			return billing.RequestLog{}, ErrImageContractUnknown
		}
		binding, err := resolver.ResolveImageBinding(ctx, row.Raw.RequestID)
		if err != nil {
			return billing.RequestLog{}, err
		}
		attribution, err := s.repository.ResolveAttribution(ctx, row.Raw.TokenID)
		if err != nil {
			return billing.RequestLog{}, err
		}
		id, err := billing.NewID()
		if err != nil {
			return billing.RequestLog{}, err
		}
		return BuildImageRequestLog(id, row, attribution, binding)
	}
	attribution, err := s.repository.ResolveAttribution(ctx, row.Raw.TokenID)
	if err != nil {
		return billing.RequestLog{}, err
	}
	catalog, err := s.repository.ResolveCatalog(ctx, row.Raw.UpstreamModel, row.Raw.ChannelID)
	if err != nil {
		return billing.RequestLog{}, err
	}
	id, err := billing.NewID()
	if err != nil {
		return billing.RequestLog{}, err
	}
	return BuildRequestLog(id, row, attribution, catalog)
}

func (s *Service) hold(ctx context.Context, row RawRow, reason HoldReason, now time.Time) (bool, bool, error) {
	payload, err := RedactLogRow(row)
	if err != nil {
		return false, false, err
	}
	_, err = s.repository.StoreHold(ctx, row, reason, payload, now)
	return false, true, err
}

func (s *Service) storeMalformed(ctx context.Context, row RawRow, now time.Time) error {
	cursor, err := SourceCursor(row)
	if err != nil {
		return err
	}
	row.ID = cursor.ID
	row.CreatedAt = cursor.CreatedAt
	payload, err := RedactLogRow(row)
	if err != nil {
		return err
	}
	_, err = s.repository.StoreHold(ctx, row, HoldMalformed, payload, now)
	return err
}

func (s *Service) deferHold(ctx context.Context, hold Hold, reason HoldReason, now time.Time) error {
	return s.repository.MarkHoldRetry(ctx, hold.ID, reason, now, uint32(s.config.HoldMaxRetry), retryDelay(hold.AttemptCount))
}

func advanceWatermark(report *RunReport, cursor Cursor) {
	if report.Watermark == nil || CompareCursor(*report.Watermark, cursor) < 0 {
		value := cursor
		report.Watermark = &value
	}
}

func retryDelay(attempt uint32) time.Duration {
	if attempt > 10 {
		attempt = 10
	}
	return time.Minute * time.Duration(1<<attempt)
}
