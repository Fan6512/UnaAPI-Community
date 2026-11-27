package mysqlrepo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
	riskmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk/mysqlrepo"
	mysql "github.com/go-sql-driver/mysql"
)

type Repository struct {
	db *sql.DB
}

func New(db *sql.DB) *Repository { return &Repository{db: db} }

func (r *Repository) RecordSourceFailure(ctx context.Context, code string, row *ingest.RawRow, now time.Time) error {
	after := map[string]any{"code": code, "severity": "critical"}
	if row != nil {
		payload, err := ingest.RedactLogRow(*row)
		if err != nil {
			return err
		}
		after["candidate"] = payload
	}
	return riskmysql.New(r.db).RecordAuditLog(ctx, risk.AuditLog{
		Action: "billing.ingest.finding", ResourceType: "billing", ResourceID: ingest.DefaultSource,
		Before: map[string]any{}, After: after, CreatedAt: now.UTC(),
	})
}

func (r *Repository) ReadState(ctx context.Context, source string) (ingest.State, error) {
	if source == "" || len(source) > 64 {
		return ingest.State{}, billing.ErrValidation
	}
	state, err := r.readState(ctx, source)
	if errors.Is(err, sql.ErrNoRows) {
		return ingest.State{}, billing.ErrNotFound
	}
	return state, err
}

func (r *Repository) LoadState(ctx context.Context, source string, overlap time.Duration) (ingest.State, error) {
	if overlap < time.Second || overlap > 24*time.Hour {
		return ingest.State{}, billing.ErrValidation
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO billing_ingest_state(source,overlap_seconds) VALUES(?,?) ON DUPLICATE KEY UPDATE overlap_seconds=VALUES(overlap_seconds)`, source, int64(overlap/time.Second))
	if err != nil {
		return ingest.State{}, fmt.Errorf("initialize ingest state: %w", err)
	}
	return r.readState(ctx, source)
}

func (r *Repository) readState(ctx context.Context, source string) (ingest.State, error) {
	var watermarkAt, lastSuccess, lastSweep sql.NullTime
	var watermarkID sql.NullString
	var overlapSeconds int64
	state := ingest.State{Source: source}
	err := r.db.QueryRowContext(ctx, `SELECT watermark_created_at,watermark_id,overlap_seconds,last_success_at,last_sweep_at FROM billing_ingest_state WHERE source=?`, source).Scan(&watermarkAt, &watermarkID, &overlapSeconds, &lastSuccess, &lastSweep)
	if err != nil {
		return ingest.State{}, fmt.Errorf("read ingest state: %w", err)
	}
	state.Overlap = time.Duration(overlapSeconds) * time.Second
	if watermarkAt.Valid != watermarkID.Valid {
		return ingest.State{}, fmt.Errorf("%w: ingest watermark columns are inconsistent", billing.ErrValidation)
	}
	if watermarkAt.Valid {
		state.Watermark = &ingest.Cursor{CreatedAt: watermarkAt.Time.UTC(), ID: watermarkID.String}
	}
	if lastSuccess.Valid {
		value := lastSuccess.Time.UTC()
		state.LastSuccess = &value
	}
	if lastSweep.Valid {
		value := lastSweep.Time.UTC()
		state.LastSweep = &value
	}
	return state, nil
}

func (r *Repository) SaveState(ctx context.Context, state ingest.State, now time.Time, swept bool) error {
	var watermarkAt, watermarkID any
	if state.Watermark != nil {
		if !state.Watermark.Valid() {
			return billing.ErrValidation
		}
		watermarkAt, watermarkID = state.Watermark.CreatedAt.UTC(), state.Watermark.ID
	}
	result, err := r.db.ExecContext(ctx, `UPDATE billing_ingest_state SET watermark_created_at=?,watermark_id=?,last_success_at=?,last_sweep_at=CASE WHEN ? THEN ? ELSE last_sweep_at END WHERE source=? AND (last_success_at IS NULL OR last_success_at<=?) AND (watermark_created_at IS NULL OR watermark_created_at<? OR (watermark_created_at=? AND BINARY watermark_id<=BINARY ?))`, watermarkAt, watermarkID, now.UTC(), swept, now.UTC(), state.Source, now.UTC(), watermarkAt, watermarkAt, watermarkID)
	if err != nil {
		return fmt.Errorf("save ingest state: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read ingest state update count: %w", err)
	}
	if affected != 1 {
		// MySQL reports zero changed rows when a same-second replay saves identical state.
		if affected == 0 {
			if persisted, err := r.readState(ctx, state.Source); err == nil {
				if (persisted.Watermark == nil) != (state.Watermark == nil) || persisted.LastSuccess == nil || !persisted.LastSuccess.Equal(now) {
					return ingest.ErrSourceDrift
				}
				if state.Watermark != nil && (persisted.Watermark.ID != state.Watermark.ID || !persisted.Watermark.CreatedAt.Equal(state.Watermark.CreatedAt)) {
					return ingest.ErrSourceDrift
				}
				if swept && (persisted.LastSweep == nil || !persisted.LastSweep.Equal(now)) {
					return ingest.ErrSourceDrift
				}
				return nil
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		return billing.ErrNotFound
	}
	return nil
}

func (r *Repository) ResolveAttribution(ctx context.Context, tokenID string) (ingest.Attribution, error) {
	var value ingest.Attribution
	err := r.db.QueryRowContext(ctx, `SELECT user_id,id FROM api_keys WHERE newapi_token_id=? LIMIT 1`, tokenID).Scan(&value.UserID, &value.APIKeyID)
	if errors.Is(err, sql.ErrNoRows) {
		return ingest.Attribution{}, ingest.ErrUnattributed
	}
	if err != nil {
		return ingest.Attribution{}, fmt.Errorf("resolve billing token attribution: %w", err)
	}
	return value, nil
}

func (r *Repository) ResolveCatalog(ctx context.Context, upstream string, channelID *uint64) (ingest.CatalogSnapshot, error) {
	mapping, err := r.resolveMapping(ctx, upstream, channelID)
	if err != nil {
		return ingest.CatalogSnapshot{}, err
	}
	pricing, err := r.resolvePricing(ctx, mapping.Model)
	if err != nil {
		return ingest.CatalogSnapshot{}, err
	}
	if pricing.Type == billing.TypeText && pricing.Unit == billing.PerToken || pricing.Type == billing.TypeImage && pricing.Unit == billing.PerImage {
		if err := r.verifyLegacyMappingCost(ctx, mapping, upstream); err != nil {
			return ingest.CatalogSnapshot{}, err
		}
		if err := r.verifyLegacyPricingUnique(ctx, pricing); err != nil {
			return ingest.CatalogSnapshot{}, err
		}
	}
	var capabilityModel string
	if err := r.db.QueryRowContext(ctx, `SELECT model FROM model_capabilities WHERE model=? AND max_context>0 LIMIT 1`, mapping.Model).Scan(&capabilityModel); errors.Is(err, sql.ErrNoRows) {
		return ingest.CatalogSnapshot{}, ingest.ErrCapabilitiesMissing
	} else if err != nil {
		return ingest.CatalogSnapshot{}, fmt.Errorf("resolve billing capabilities: %w", err)
	}
	return ingest.CatalogSnapshot{Model: mapping.Model, Provider: pricing.Provider, ChannelName: mapping.ChannelName, ChannelID: mapping.ChannelID, CostRatio: mapping.CostRatio, Pricing: pricing}, nil
}

type mappingSnapshot struct {
	ID             string
	Version        uint64
	OwnerChannelID string
	Model          string
	ChannelName    string
	ChannelID      *uint64
	CostRatio      billing.Ratio
}

func (r *Repository) resolveMapping(ctx context.Context, upstream string, channelID *uint64) (mappingSnapshot, error) {
	query := `SELECT model,channel_name,newapi_channel_id,CAST(cost_ratio AS CHAR),id,desired_version,channel_id FROM channel_mappings WHERE status='active' AND upstream_model=?`
	args := []any{upstream}
	if channelID != nil {
		query += ` AND newapi_channel_id=?`
		args = append(args, *channelID)
	}
	query += ` ORDER BY priority ASC,id ASC LIMIT 2`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return mappingSnapshot{}, fmt.Errorf("resolve billing channel mapping: %w", err)
	}
	defer rows.Close()
	var values []mappingSnapshot
	for rows.Next() {
		var value mappingSnapshot
		var externalID sql.NullInt64
		var ownerChannelID sql.NullString
		var ratio string
		if err := rows.Scan(&value.Model, &value.ChannelName, &externalID, &ratio, &value.ID, &value.Version, &ownerChannelID); err != nil {
			return mappingSnapshot{}, fmt.Errorf("scan billing channel mapping: %w", err)
		}
		value.OwnerChannelID = ownerChannelID.String
		parsedRatio, err := billing.ParseRatio(ratio)
		if err != nil {
			return mappingSnapshot{}, err
		}
		value.CostRatio = parsedRatio
		if externalID.Valid {
			id := uint64(externalID.Int64)
			value.ChannelID = &id
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return mappingSnapshot{}, fmt.Errorf("iterate billing channel mappings: %w", err)
	}
	if len(values) == 1 {
		return values[0], nil
	}
	if len(values) > 1 {
		return mappingSnapshot{}, ingest.ErrChannelMissing
	}
	if channelID != nil {
		var exists int
		err := r.db.QueryRowContext(ctx, `SELECT 1 FROM channel_mappings WHERE status='active' AND upstream_model=? LIMIT 1`, upstream).Scan(&exists)
		if err == nil {
			return mappingSnapshot{}, ingest.ErrChannelMissing
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return mappingSnapshot{}, err
		}
	}
	return mappingSnapshot{}, ingest.ErrAliasMissing
}

func (r *Repository) resolvePricing(ctx context.Context, model string) (billing.ModelPricing, error) {
	// Settlement is a historical fact. It must not depend on the model's current
	// admission or publication state after a request has already been accepted.
	const query = `SELECT id,model,display_name,provider,type,pricing_unit,CAST(input_price AS CHAR),CAST(output_price AS CHAR),CAST(unit_price AS CHAR),CAST(cache_hit_ratio AS CHAR),CAST(cost_input_price AS CHAR),CAST(cost_output_price AS CHAR),CAST(cost_unit_price AS CHAR),CAST(cost_cache_hit_ratio AS CHAR),v1_status,status,sales_policy FROM model_pricing WHERE model=? LIMIT 1`
	var value billing.ModelPricing
	var input, output, unit, costInput, costOutput, costUnit, costCache sql.NullString
	var cache string
	var policy []byte
	err := r.db.QueryRowContext(ctx, query, model).Scan(&value.ID, &value.Model, &value.DisplayName, &value.Provider, &value.Type, &value.Unit, &input, &output, &unit, &cache, &costInput, &costOutput, &costUnit, &costCache, &value.V1Status, &value.Status, &policy)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.ModelPricing{}, ingest.ErrPricingMissing
	}
	if err != nil {
		return billing.ModelPricing{}, fmt.Errorf("resolve billing pricing: %w", err)
	}
	if len(policy) > 0 && json.Unmarshal(policy, &value.SalesPolicy) != nil || value.SalesPolicy.Validate() != nil {
		return billing.ModelPricing{}, ingest.ErrPricingMissing
	}
	if value.CacheHitRatio, err = billing.ParseRatio(cache); err != nil {
		return billing.ModelPricing{}, ingest.ErrPricingMissing
	}
	for _, item := range []struct {
		src sql.NullString
		dst **billing.Price
	}{{input, &value.InputPrice}, {output, &value.OutputPrice}, {unit, &value.UnitPrice}, {costInput, &value.CostInputPrice}, {costOutput, &value.CostOutputPrice}, {costUnit, &value.CostUnitPrice}} {
		if item.src.Valid {
			parsed, err := billing.ParsePrice(item.src.String, billing.MaxUnitPrice)
			if err != nil {
				return billing.ModelPricing{}, ingest.ErrPricingMissing
			}
			*item.dst = &parsed
		}
	}
	if costCache.Valid {
		parsed, err := billing.ParseRatio(costCache.String)
		if err != nil {
			return billing.ModelPricing{}, ingest.ErrPricingMissing
		}
		value.CostCacheHitRatio = &parsed
	}
	if err := value.Validate(); err != nil {
		return billing.ModelPricing{}, ingest.ErrPricingMissing
	}
	return value, nil
}

func (r *Repository) StoreResolved(ctx context.Context, log billing.RequestLog, now time.Time) (bool, error) {
	return r.storeResolved(ctx, log, now, "")
}

func (r *Repository) storeResolved(ctx context.Context, log billing.RequestLog, now time.Time, recoveryHash string) (bool, error) {
	if err := log.Validate(); err != nil {
		return false, err
	}
	if now.IsZero() {
		return false, billing.ErrValidation
	}
	stored, storedErr := billingmysql.New(r.db).GetAdminRequest(ctx, log.NewAPILogID)
	if storedErr == nil {
		// 旧 V1/V2 与合法零元原样保留；同源重放不能用现价重新解释。
		if !reflect.DeepEqual(stored, log) {
			return false, ingest.ErrSourceDrift
		}
		return false, nil
	}
	if !errors.Is(storedErr, billing.ErrNotFound) {
		return false, storedErr
	}
	if log.RequestPriceSnapshot != nil {
		if err := r.verifyRequestPriceSnapshot(ctx, log); err != nil {
			return false, err
		}
	}
	if log.ImageBillingSnapshot != nil && log.ImageBillingSnapshot.Version == 1 {
		binding, err := r.ResolveImageBinding(ctx, log.ImageBillingSnapshot.Binding.RequestID)
		if err != nil {
			return false, err
		}
		if !reflect.DeepEqual(binding, log.ImageBillingSnapshot.Binding) {
			return false, ingest.ErrSourceDrift
		}
	}
	if snapshot := log.ImageBillingSnapshot; snapshot != nil && snapshot.Version == 2 {
		fixed, err := r.ResolveFixedImage(ctx, ingest.RawRow{PublicModel: log.Model, UpstreamModel: log.UpstreamModel, ChannelID: log.ChannelID, RequestID: snapshot.RequestID})
		if err != nil {
			return false, err
		}
		if !reflect.DeepEqual(&fixed, snapshot.Fixed) {
			return false, ingest.ErrSourceDrift
		}
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, fmt.Errorf("begin resolved ingest: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var holdID string
	var heldPayload []byte
	var resolvedAt sql.NullTime
	holdErr := tx.QueryRowContext(ctx, `SELECT id,redacted_payload,resolved_at FROM billing_ingest_hold WHERE newapi_log_id=? LIMIT 1 FOR UPDATE`, log.NewAPILogID).Scan(&holdID, &heldPayload, &resolvedAt)
	if holdErr != nil && !errors.Is(holdErr, sql.ErrNoRows) {
		return false, fmt.Errorf("lock ingest hold: %w", holdErr)
	}
	if recoveryHash != "" && (holdErr != nil || fmt.Sprintf("%x", sha256.Sum256(heldPayload)) != recoveryHash) {
		return false, ingest.ErrSourceDrift
	}
	if holdErr == nil && !heldFactMatches(heldPayload, log) {
		// 归属/目录后来补齐可重放；源用量改变必须保留原 hold，禁止自动替换。
		return false, ingest.ErrSourceDrift
	}
	inserted, err := insertRequestLog(ctx, tx, log)
	if err != nil {
		return false, err
	}
	if holdErr == nil && !resolvedAt.Valid {
		result, err := tx.ExecContext(ctx, `UPDATE billing_ingest_hold SET resolved_at=?,next_retry_at=NULL WHERE id=? AND resolved_at IS NULL AND (dead_lettered_at IS NULL OR ?=TRUE)`, now.UTC().Truncate(time.Second), holdID, recoveryHash != "")
		if err != nil {
			return false, fmt.Errorf("resolve ingest hold: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return false, fmt.Errorf("read resolved hold update count: %w", err)
		}
		if affected != 1 {
			return false, ingest.ErrSourceDrift
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit resolved ingest: %w", err)
	}
	return inserted, nil
}

func heldFactMatches(payload []byte, log billing.RequestLog) bool {
	raw, err := ingest.DecodeRedactedLogRow(payload)
	if err != nil {
		return false
	}
	parsed, err := ingest.ParseLogRow(raw)
	if err != nil {
		return false
	}
	raw = parsed.Raw
	if s := log.RequestPriceSnapshot; s != nil {
		if !raw.IdentityRequired || !reflect.DeepEqual(raw.RequestPriceIdentity, &s.Identity) || !reflect.DeepEqual(raw.ExecutionIdentity, &s.Execution) || raw.RequestID != s.Identity.RequestID || raw.PublicModel != s.Identity.PublicModel || raw.RequestPath != s.RequestPath || raw.IsStream != s.IsStream {
			return false
		}
	} else if raw.IdentityRequired || raw.RequestPriceIdentity != nil || raw.ExecutionIdentity != nil {
		return false
	}
	if ingest.IsImageRow(raw) {
		s := log.ImageBillingSnapshot
		if s == nil {
			return false
		}
		requestID, model := s.Binding.RequestID, s.Binding.PublicModel
		if (s.Version == 2 || s.Version == 3) && s.Fixed != nil {
			requestID, model = s.RequestID, s.Fixed.Model
		}
		if raw.RequestID != requestID || raw.PublicModel != model || raw.RequestPath != s.RequestPath || raw.IsStream != s.IsStream || !reflect.DeepEqual(raw.ImageFacts, s.Facts) || !reflect.DeepEqual(raw.ImageCount, s.LegacyImageCount) {
			return false
		}
	} else if log.ImageBillingSnapshot != nil {
		return false
	}
	imageCount := log.ImageCount
	if log.ImageBillingSnapshot != nil {
		imageCount = log.ImageBillingSnapshot.LegacyImageCount
	}
	return raw.ID == log.NewAPILogID && raw.TokenID == log.NewAPITokenID &&
		raw.UpstreamModel == log.UpstreamModel && raw.CreatedAt.Equal(log.CreatedAt.UTC().Truncate(time.Second)) &&
		parsed.RequestType == log.RequestType && (raw.ChannelID == nil || reflect.DeepEqual(raw.ChannelID, log.ChannelID)) &&
		reflect.DeepEqual(raw.PromptTokens, log.PromptTokens) && reflect.DeepEqual(raw.CachedPromptTokens, log.CachedPromptTokens) &&
		reflect.DeepEqual(raw.CompletionTokens, log.CompletionTokens) && reflect.DeepEqual(raw.ImageCount, imageCount) &&
		reflect.DeepEqual(parsed.Quota, log.NewAPIQuota) && raw.LatencyMS == log.LatencyMS && raw.Status == log.Status && raw.ErrorCode == log.ErrorCode
}

func (r *Repository) StoreHold(ctx context.Context, row ingest.RawRow, reason ingest.HoldReason, payload json.RawMessage, now time.Time) (bool, error) {
	if ingest.IsImageRow(row) && !ingest.CanRetryTypedImage(row, reason) {
		reason = ingest.HoldImageContractPending
	}
	if row.ID == "" || len(row.ID) > 64 || !json.Valid(payload) || now.IsZero() || !validHoldReason(reason) {
		return false, billing.ErrValidation
	}
	now = now.UTC().Truncate(time.Second)
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, fmt.Errorf("begin held ingest: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var requestID string
	requestErr := tx.QueryRowContext(ctx, `SELECT id FROM request_logs WHERE newapi_log_id=? LIMIT 1 FOR UPDATE`, row.ID).Scan(&requestID)
	if requestErr == nil {
		// 已入账事实不能被新的 malformed/未归属候选悄悄视为重复。
		return false, ingest.ErrSourceDrift
	}
	if requestErr != nil && !errors.Is(requestErr, sql.ErrNoRows) {
		return false, requestErr
	}
	var existingID string
	var existingPayload []byte
	var resolvedAt, deadLetteredAt sql.NullTime
	holdErr := tx.QueryRowContext(ctx, `SELECT id,redacted_payload,resolved_at,dead_lettered_at FROM billing_ingest_hold WHERE newapi_log_id=? LIMIT 1 FOR UPDATE`, row.ID).Scan(&existingID, &existingPayload, &resolvedAt, &deadLetteredAt)
	if holdErr == nil {
		equal, err := equalJSON(existingPayload, payload)
		if err != nil {
			return false, err
		}
		if !equal || resolvedAt.Valid {
			return false, ingest.ErrSourceDrift
		}
		if !deadLetteredAt.Valid {
			if _, err := tx.ExecContext(ctx, `UPDATE billing_ingest_hold SET reason_code=?,next_retry_at=CASE WHEN ?='image_contract_pending' THEN NULL ELSE next_retry_at END WHERE id=? AND resolved_at IS NULL AND dead_lettered_at IS NULL`, string(reason), string(reason), existingID); err != nil {
				return false, err
			}
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return false, nil
	}
	if holdErr != nil && !errors.Is(holdErr, sql.ErrNoRows) {
		return false, holdErr
	}
	id, err := billing.NewID()
	if err != nil {
		return false, err
	}
	var nextRetry any = now
	if reason == ingest.HoldImageContractPending {
		nextRetry = nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO billing_ingest_hold(id,newapi_log_id,reason_code,redacted_payload,newapi_token_id,upstream_model,next_retry_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`, id, row.ID, string(reason), payload, nullableString(row.TokenID), nullableString(row.UpstreamModel), nextRetry, now, now)
	if err != nil {
		if isDuplicateKey(err) {
			return false, ingest.ErrSourceDrift
		}
		return false, fmt.Errorf("insert ingest hold: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit held ingest: %w", err)
	}
	return true, nil
}

func (r *Repository) ListRetryableHolds(ctx context.Context, now time.Time, limit int) ([]ingest.Hold, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id,newapi_log_id,reason_code,redacted_payload,attempt_count,next_retry_at FROM billing_ingest_hold WHERE resolved_at IS NULL AND dead_lettered_at IS NULL AND (`+ordinaryHoldSQL+` OR (`+typedImageHoldSQL+`)) AND (next_retry_at IS NULL OR next_retry_at<=?) ORDER BY created_at ASC,id ASC LIMIT ?`, now.UTC(), limit)
	if err != nil {
		return nil, fmt.Errorf("list retryable ingest holds: %w", err)
	}
	defer rows.Close()
	out := make([]ingest.Hold, 0)
	for rows.Next() {
		var item ingest.Hold
		var next sql.NullTime
		if err := rows.Scan(&item.ID, &item.NewAPILogID, &item.Reason, &item.RedactedPayload, &item.AttemptCount, &next); err != nil {
			return nil, fmt.Errorf("scan retryable ingest hold: %w", err)
		}
		if next.Valid {
			value := next.Time.UTC()
			item.NextRetryAt = &value
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate retryable ingest holds: %w", err)
	}
	return out, nil
}

// Legacy reasons are insufficient: inspect their preserved image evidence too.
const ordinaryHoldSQL = `reason_code<>'image_contract_pending' AND COALESCE(JSON_TYPE(JSON_EXTRACT(redacted_payload,'$.image_facts')),'NULL')='NULL' AND BINARY REGEXP_REPLACE(COALESCE(JSON_UNQUOTE(JSON_EXTRACT(redacted_payload,'$.request_path')),''),'^[[:space:]]+|[[:space:]]+$','') NOT IN ('/v1/images/generations','/v1/images/edits')`

const typedImageHoldSQL = `reason_code='pricing_missing' AND JSON_EXTRACT(redacted_payload,'$.identity_required')=TRUE AND JSON_TYPE(JSON_EXTRACT(redacted_payload,'$.request_price_identity'))='OBJECT' AND JSON_TYPE(JSON_EXTRACT(redacted_payload,'$.execution_identity'))='OBJECT' AND JSON_TYPE(JSON_EXTRACT(redacted_payload,'$.image_facts'))='OBJECT'`

func (r *Repository) MarkHoldRetry(ctx context.Context, id string, reason ingest.HoldReason, now time.Time, maxRetry uint32, delay time.Duration) error {
	if id == "" || maxRetry == 0 || delay <= 0 || now.IsZero() || !validHoldReason(reason) {
		return billing.ErrValidation
	}
	now = now.UTC().Truncate(time.Second)
	if reason == ingest.HoldImageContractPending {
		return nil
	}
	if reason == ingest.HoldPricingMissing {
		result, err := r.db.ExecContext(ctx, `UPDATE billing_ingest_hold SET reason_code=?,attempt_count=attempt_count+1,next_retry_at=? WHERE id=? AND resolved_at IS NULL AND dead_lettered_at IS NULL AND JSON_EXTRACT(redacted_payload,'$.identity_required')=TRUE AND JSON_TYPE(JSON_EXTRACT(redacted_payload,'$.request_price_identity'))='OBJECT'`, string(reason), now.Add(delay), id)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 1 {
			return nil
		}
	}
	result, err := r.db.ExecContext(ctx, `UPDATE billing_ingest_hold SET reason_code=?,attempt_count=attempt_count+1,next_retry_at=CASE WHEN attempt_count+1>=? THEN NULL ELSE ? END,dead_lettered_at=CASE WHEN attempt_count+1>=? THEN ? ELSE dead_lettered_at END WHERE id=? AND resolved_at IS NULL AND dead_lettered_at IS NULL AND `+ordinaryHoldSQL, string(reason), maxRetry, now.Add(delay), maxRetry, now, id)
	if err != nil {
		return fmt.Errorf("mark ingest hold retry: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		var payload []byte
		var currentReason ingest.HoldReason
		if err := r.db.QueryRowContext(ctx, `SELECT reason_code,redacted_payload FROM billing_ingest_hold WHERE id=?`, id).Scan(&currentReason, &payload); err == nil {
			row, decodeErr := ingest.DecodeRedactedLogRow(payload)
			if currentReason == ingest.HoldImageContractPending || decodeErr == nil && ingest.IsImageRow(row) {
				return nil
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return billing.ErrNotFound
	}
	return nil
}

const requestInsertSQL = `INSERT INTO request_logs(id,newapi_log_id,user_id,api_key_id,newapi_token_id,model,upstream_model,channel_id,channel_name,provider,request_type,prompt_tokens,cached_prompt_tokens,uncached_prompt_tokens,completion_tokens,image_count,input_price_snapshot,cached_input_price_snapshot,output_price_snapshot,unit_price_snapshot,cost,upstream_cost,gross_margin,newapi_quota,is_billed,billed_at,latency_ms,status,error_code,error_message,prompt_hash,created_at,image_billing_snapshot,request_price_snapshot) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,FALSE,NULL,?,?,?,?,?,?,?,?)`

func insertRequestLog(ctx context.Context, tx *sql.Tx, log billing.RequestLog) (bool, error) {
	snapshot, err := billing.EncodeImageSnapshot(log.ImageBillingSnapshot)
	if err != nil {
		return false, err
	}
	requestSnapshot, err := billing.EncodeRequestPriceSnapshot(log.RequestPriceSnapshot)
	if err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, requestInsertSQL,
		log.ID, log.NewAPILogID, log.UserID, log.APIKeyID, nullableString(log.NewAPITokenID), log.Model, nullableString(log.UpstreamModel), nullableUint(log.ChannelID), nullableString(log.ChannelName), nullableString(log.Provider), string(log.RequestType), nullableInt(log.PromptTokens), nullableInt(log.CachedPromptTokens), nullableInt(log.UncachedPromptTokens), nullableInt(log.CompletionTokens), nullableInt(log.ImageCount), nullablePrice(log.InputPriceSnapshot), nullablePrice(log.CachedInputPriceSnapshot), nullablePrice(log.OutputPriceSnapshot), nullablePrice(log.UnitPriceSnapshot), log.Cost.String(), nullablePrice(log.UpstreamCost), nullablePrice(log.GrossMargin), nullableQuota(log.NewAPIQuota), log.LatencyMS, string(log.Status), nullableString(log.ErrorCode), nullableString(log.ErrorMessage), nullableString(log.PromptHash), log.CreatedAt.UTC().Truncate(time.Second), snapshot, requestSnapshot)
	if err == nil {
		return true, nil
	}
	if !isDuplicateKey(err) {
		return false, fmt.Errorf("insert resolved request log: %w", err)
	}
	equal, compareErr := sameRequestFact(ctx, tx, log)
	if compareErr != nil {
		return false, compareErr
	}
	if !equal {
		return false, ingest.ErrSourceDrift
	}
	return false, nil
}

func sameRequestFact(ctx context.Context, tx *sql.Tx, log billing.RequestLog) (bool, error) {
	var requestSnapshot []byte
	if err := tx.QueryRowContext(ctx, `SELECT request_price_snapshot FROM request_logs WHERE newapi_log_id=BINARY ? FOR UPDATE`, log.NewAPILogID).Scan(&requestSnapshot); err != nil {
		return false, err
	}
	storedPrice, err := billing.DecodeRequestPriceSnapshot(requestSnapshot)
	if err != nil || !reflect.DeepEqual(storedPrice, log.RequestPriceSnapshot) {
		return false, ingest.ErrSourceDrift
	}
	var tokenID, upstream, status, errorCode, requestType string
	var channelID, prompt, cached, completion, image sql.NullInt64
	var quota sql.NullString
	var latency int64
	var createdAt time.Time
	var snapshot []byte
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(newapi_token_id,''),COALESCE(upstream_model,''),channel_id,prompt_tokens,cached_prompt_tokens,completion_tokens,image_count,CAST(newapi_quota AS CHAR),latency_ms,status,COALESCE(error_code,''),created_at,request_type,image_billing_snapshot FROM request_logs WHERE newapi_log_id=BINARY ? LIMIT 1 FOR UPDATE`, log.NewAPILogID).Scan(&tokenID, &upstream, &channelID, &prompt, &cached, &completion, &image, &quota, &latency, &status, &errorCode, &createdAt, &requestType, &snapshot)
	if err != nil {
		return false, fmt.Errorf("compare duplicate request log: %w", err)
	}
	stored, err := billing.DecodeImageSnapshot(snapshot)
	if err != nil {
		return false, err
	}
	if log.ImageBillingSnapshot != nil {
		var userID, keyID, model, unit, cost, upstreamCost, margin string
		if err := tx.QueryRowContext(ctx, `SELECT user_id,api_key_id,model,CAST(unit_price_snapshot AS CHAR),CAST(cost AS CHAR),CAST(upstream_cost AS CHAR),CAST(gross_margin AS CHAR) FROM request_logs WHERE newapi_log_id=BINARY ? FOR UPDATE`, log.NewAPILogID).Scan(&userID, &keyID, &model, &unit, &cost, &upstreamCost, &margin); err != nil {
			return false, err
		}
		if userID != log.UserID || keyID != log.APIKeyID || model != log.Model || unit != log.UnitPriceSnapshot.String() || cost != log.Cost.String() || upstreamCost != log.UpstreamCost.String() || margin != log.GrossMargin.String() {
			return false, nil
		}
	}
	return tokenID == log.NewAPITokenID &&
		billing.SameImageSnapshot(stored, log.ImageBillingSnapshot) &&
		requestType == string(log.RequestType) &&
		upstream == log.UpstreamModel &&
		nullableIntEqual(channelID, log.ChannelID) &&
		nullableCountEqual(prompt, log.PromptTokens) &&
		nullableCountEqual(cached, log.CachedPromptTokens) &&
		nullableCountEqual(completion, log.CompletionTokens) &&
		nullableCountEqual(image, log.ImageCount) &&
		nullableQuotaEqual(quota, log.NewAPIQuota) &&
		latency == log.LatencyMS &&
		status == string(log.Status) &&
		errorCode == log.ErrorCode &&
		createdAt.UTC().Truncate(time.Second).Equal(log.CreatedAt.UTC().Truncate(time.Second)), nil
}

func equalJSON(left, right []byte) (bool, error) {
	var a, b any
	if err := json.Unmarshal(left, &a); err != nil {
		return false, err
	}
	if err := json.Unmarshal(right, &b); err != nil {
		return false, err
	}
	return reflect.DeepEqual(a, b), nil
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}
func nullableUint(value *uint64) any {
	if value == nil {
		return nil
	}
	return *value
}
func nullableInt(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}
func nullablePrice(value *billing.Price) any {
	if value == nil {
		return nil
	}
	return value.String()
}
func nullableQuota(value *billing.Quota) any {
	if value == nil {
		return nil
	}
	return value.String()
}
func nullableCountEqual(existing sql.NullInt64, candidate *int64) bool {
	return existing.Valid == (candidate != nil) && (!existing.Valid || existing.Int64 == *candidate)
}
func nullableQuotaEqual(existing sql.NullString, candidate *billing.Quota) bool {
	return existing.Valid == (candidate != nil) && (!existing.Valid || existing.String == candidate.String())
}
func nullableIntEqual(existing sql.NullInt64, candidate *uint64) bool {
	return existing.Valid == (candidate != nil) && (!existing.Valid || uint64(existing.Int64) == *candidate)
}
func isDuplicateKey(err error) bool {
	var value *mysql.MySQLError
	return errors.As(err, &value) && value.Number == 1062
}

func validHoldReason(reason ingest.HoldReason) bool {
	switch reason {
	case ingest.HoldUnattributed, ingest.HoldAliasMissing, ingest.HoldChannelMissing, ingest.HoldPricingMissing, ingest.HoldCapabilitiesMissing, ingest.HoldMalformed, ingest.HoldImageContractPending:
		return true
	default:
		return false
	}
}
