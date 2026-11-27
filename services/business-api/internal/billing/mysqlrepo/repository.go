package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

// Repository implements billing.PricingRepository, CapabilitiesRepository,
// ChannelMappingRepository and RequestLogRepository against MySQL 8.
type Repository struct {
	db                  *sql.DB
	legacyChannelSchema string
}

func New(db *sql.DB) *Repository { return &Repository{db: db} }

type rowScanner interface{ Scan(...any) error }

func isDuplicateKey(err error) bool {
	var mysqlErr *mysqlDriver.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062
}

const pricingColumns = "id,model,display_name,provider,type,pricing_unit,CAST(input_price AS CHAR),CAST(output_price AS CHAR),CAST(unit_price AS CHAR),CAST(cache_hit_ratio AS CHAR),CAST(cost_input_price AS CHAR),CAST(cost_output_price AS CHAR),CAST(cost_unit_price AS CHAR),CAST(cost_cache_hit_ratio AS CHAR),v1_status,status,serving,created_at,updated_at,sales_policy"

func nullablePriceString(p *billing.Price) any {
	if p == nil {
		return nil
	}
	return p.String()
}

func nullableRatioString(r *billing.Ratio) any {
	if r == nil {
		return nil
	}
	return r.String()
}

func scanNullablePrice(value sql.NullString, max billing.Price) (*billing.Price, error) {
	if !value.Valid {
		return nil, nil
	}
	price, err := billing.ParsePrice(value.String, max)
	if err != nil {
		return nil, err
	}
	return &price, nil
}

func scanPricing(row rowScanner) (billing.ModelPricing, error) {
	var value billing.ModelPricing
	var policy []byte
	var input, output, unit, cacheRatio, costInput, costOutput, costUnit, costCacheRatio sql.NullString
	err := row.Scan(&value.ID, &value.Model, &value.DisplayName, &value.Provider, &value.Type, &value.Unit, &input, &output, &unit, &cacheRatio, &costInput, &costOutput, &costUnit, &costCacheRatio, &value.V1Status, &value.Status, &value.Serving, &value.CreatedAt, &value.UpdatedAt, &policy)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.ModelPricing{}, billing.ErrNotFound
	}
	if err != nil {
		return billing.ModelPricing{}, fmt.Errorf("scan model pricing: %w", err)
	}
	if len(policy) != 0 && json.Unmarshal(policy, &value.SalesPolicy) != nil || value.SalesPolicy.Validate() != nil {
		return billing.ModelPricing{}, billing.ErrValidation
	}
	if value.InputPrice, err = scanNullablePrice(input, billing.MaxUnitPrice); err != nil {
		return billing.ModelPricing{}, err
	}
	if value.OutputPrice, err = scanNullablePrice(output, billing.MaxUnitPrice); err != nil {
		return billing.ModelPricing{}, err
	}
	if value.UnitPrice, err = scanNullablePrice(unit, billing.MaxUnitPrice); err != nil {
		return billing.ModelPricing{}, err
	}
	if !cacheRatio.Valid {
		return billing.ModelPricing{}, fmt.Errorf("%w: cache_hit_ratio is NULL", billing.ErrValidation)
	}
	if value.CacheHitRatio, err = billing.ParseRatio(cacheRatio.String); err != nil {
		return billing.ModelPricing{}, err
	}
	if value.CostInputPrice, err = scanNullablePrice(costInput, billing.MaxUnitPrice); err != nil {
		return billing.ModelPricing{}, err
	}
	if value.CostOutputPrice, err = scanNullablePrice(costOutput, billing.MaxUnitPrice); err != nil {
		return billing.ModelPricing{}, err
	}
	if value.CostUnitPrice, err = scanNullablePrice(costUnit, billing.MaxUnitPrice); err != nil {
		return billing.ModelPricing{}, err
	}
	if costCacheRatio.Valid {
		ratio, err := billing.ParseRatio(costCacheRatio.String)
		if err != nil {
			return billing.ModelPricing{}, err
		}
		value.CostCacheHitRatio = &ratio
	}
	return value, nil
}

func (r *Repository) UpsertPricing(ctx context.Context, pricing billing.ModelPricing) (billing.ModelPricing, error) {
	if err := pricing.Validate(); err != nil {
		return billing.ModelPricing{}, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return billing.ModelPricing{}, fmt.Errorf("begin pricing upsert: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumns+" FROM model_pricing WHERE model=? LIMIT 1 FOR UPDATE", pricing.Model))
	switch {
	case err == nil:
		if err := guardDirectSalesWriteTx(ctx, tx, existing, pricing); err != nil {
			return billing.ModelPricing{}, err
		}
		if err := guardImagePriceTx(ctx, tx, existing, pricing); err != nil {
			return billing.ModelPricing{}, err
		}
		if !billing.CanTransitionV1(existing.V1Status, pricing.V1Status) {
			return billing.ModelPricing{}, billing.ErrStateTransition
		}
		if err := billing.ValidateExecutionPricingTransition(existing, pricing); err != nil {
			return billing.ModelPricing{}, err
		}
		pricing.ID = existing.ID
		pricing.CreatedAt = existing.CreatedAt
		_, err = tx.ExecContext(ctx, "UPDATE model_pricing SET display_name=?,provider=?,type=?,pricing_unit=?,input_price=?,output_price=?,unit_price=?,cache_hit_ratio=?,cost_input_price=?,cost_output_price=?,cost_unit_price=?,cost_cache_hit_ratio=?,v1_status=?,status=?,sales_policy=? WHERE id=?",
			pricing.DisplayName, pricing.Provider, string(pricing.Type), string(pricing.Unit), nullablePriceString(pricing.InputPrice), nullablePriceString(pricing.OutputPrice), nullablePriceString(pricing.UnitPrice), pricing.CacheHitRatio.String(), nullablePriceString(pricing.CostInputPrice), nullablePriceString(pricing.CostOutputPrice), nullablePriceString(pricing.CostUnitPrice), nullableRatioString(pricing.CostCacheHitRatio), string(pricing.V1Status), string(pricing.Status), salesPolicyJSON(pricing.SalesPolicy), pricing.ID)
		if err != nil {
			return billing.ModelPricing{}, fmt.Errorf("update model pricing: %w", err)
		}
	case errors.Is(err, billing.ErrNotFound):
		// 首次导入必须先落 candidate，禁止绕过准入状态机直接写 enabled。
		if pricing.V1Status == billing.V1Enabled {
			return billing.ModelPricing{}, billing.ErrStateTransition
		}
		if pricing.ID == "" {
			pricing.ID, err = billing.NewID()
			if err != nil {
				return billing.ModelPricing{}, err
			}
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,unit_price,cache_hit_ratio,cost_input_price,cost_output_price,cost_unit_price,cost_cache_hit_ratio,v1_status,status,serving,sales_policy) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			pricing.ID, pricing.Model, pricing.DisplayName, pricing.Provider, string(pricing.Type), string(pricing.Unit), nullablePriceString(pricing.InputPrice), nullablePriceString(pricing.OutputPrice), nullablePriceString(pricing.UnitPrice), pricing.CacheHitRatio.String(), nullablePriceString(pricing.CostInputPrice), nullablePriceString(pricing.CostOutputPrice), nullablePriceString(pricing.CostUnitPrice), nullableRatioString(pricing.CostCacheHitRatio), string(pricing.V1Status), string(pricing.Status), pricing.Type != billing.TypeImage, salesPolicyJSON(pricing.SalesPolicy))
		if err != nil {
			return billing.ModelPricing{}, fmt.Errorf("insert model pricing: %w", err)
		}
	default:
		return billing.ModelPricing{}, err
	}
	if err := tx.Commit(); err != nil {
		return billing.ModelPricing{}, fmt.Errorf("commit pricing upsert: %w", err)
	}
	return r.GetPricingByModel(ctx, pricing.Model)
}

func (r *Repository) GetPricingByModel(ctx context.Context, model string) (billing.ModelPricing, error) {
	return scanPricing(r.db.QueryRowContext(ctx, "SELECT "+pricingColumns+" FROM model_pricing WHERE model=? LIMIT 1", model))
}

func (r *Repository) GetEnabledPricing(ctx context.Context, model string) (billing.ModelPricing, error) {
	return scanPricing(r.db.QueryRowContext(ctx, "SELECT "+pricingColumns+" FROM model_pricing p WHERE p.model=? AND p.status='active' AND p.v1_status='enabled' AND p.serving=TRUE AND EXISTS (SELECT 1 FROM channel_mappings m WHERE m.model=p.model AND m.status='active') LIMIT 1", model))
}

func (r *Repository) ListEnabledPricing(ctx context.Context) ([]billing.ModelPricing, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT "+pricingColumns+" FROM model_pricing p WHERE p.status='active' AND p.v1_status='enabled' AND p.serving=TRUE AND EXISTS (SELECT 1 FROM channel_mappings m WHERE m.model=p.model AND m.status='active') ORDER BY p.model ASC")
	if err != nil {
		return nil, fmt.Errorf("list enabled pricing: %w", err)
	}
	defer rows.Close()
	out := make([]billing.ModelPricing, 0)
	for rows.Next() {
		item, err := scanPricing(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate enabled pricing: %w", err)
	}
	return out, nil
}

const capabilityColumns = "id,model,supports_vision,supports_function_calling,supports_json_mode,supports_thinking,supports_streaming,max_context,api_format,updated_at"

func scanCapabilities(row rowScanner) (billing.ModelCapabilities, error) {
	var value billing.ModelCapabilities
	err := row.Scan(&value.ID, &value.Model, &value.SupportsVision, &value.SupportsFunctionCalling, &value.SupportsJSONMode, &value.SupportsThinking, &value.SupportsStreaming, &value.MaxContext, &value.APIFormat, &value.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.ModelCapabilities{}, billing.ErrNotFound
	}
	if err != nil {
		return billing.ModelCapabilities{}, fmt.Errorf("scan model capabilities: %w", err)
	}
	return value, nil
}

func (r *Repository) UpsertCapabilities(ctx context.Context, capabilities billing.ModelCapabilities) (billing.ModelCapabilities, error) {
	if err := capabilities.Validate(); err != nil {
		return billing.ModelCapabilities{}, err
	}
	if capabilities.ID == "" {
		id, err := billing.NewID()
		if err != nil {
			return billing.ModelCapabilities{}, err
		}
		capabilities.ID = id
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO model_capabilities(id,model,supports_vision,supports_function_calling,supports_json_mode,supports_thinking,supports_streaming,max_context,api_format) VALUES(?,?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE supports_vision=VALUES(supports_vision),supports_function_calling=VALUES(supports_function_calling),supports_json_mode=VALUES(supports_json_mode),supports_thinking=VALUES(supports_thinking),supports_streaming=VALUES(supports_streaming),max_context=VALUES(max_context),api_format=VALUES(api_format)`,
		capabilities.ID, capabilities.Model, capabilities.SupportsVision, capabilities.SupportsFunctionCalling, capabilities.SupportsJSONMode, capabilities.SupportsThinking, capabilities.SupportsStreaming, capabilities.MaxContext, capabilities.APIFormat)
	if err != nil {
		return billing.ModelCapabilities{}, fmt.Errorf("upsert model capabilities: %w", err)
	}
	return r.GetCapabilitiesByModel(ctx, capabilities.Model)
}

func (r *Repository) GetCapabilitiesByModel(ctx context.Context, model string) (billing.ModelCapabilities, error) {
	return scanCapabilities(r.db.QueryRowContext(ctx, "SELECT "+capabilityColumns+" FROM model_capabilities WHERE model=? LIMIT 1", model))
}

const mappingColumns = "id,channel_id,model,channel_name,newapi_channel_id,upstream_model,priority,weight,CAST(cost_ratio AS CHAR),status,desired_version,synced_version,verification_evidence,created_at,updated_at"

func scanMapping(row rowScanner) (billing.ChannelMapping, error) {
	var value billing.ChannelMapping
	var channelID sql.NullInt64
	var costRatio sql.NullString
	var syncedVersion sql.NullInt64
	var evidence sql.NullString
	err := row.Scan(&value.ID, &value.ChannelID, &value.Model, &value.ChannelName, &channelID, &value.UpstreamModel, &value.Priority, &value.Weight, &costRatio, &value.Status, &value.DesiredVersion, &syncedVersion, &evidence, &value.CreatedAt, &value.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.ChannelMapping{}, billing.ErrNotFound
	}
	if err != nil {
		return billing.ChannelMapping{}, fmt.Errorf("scan channel mapping: %w", err)
	}
	if channelID.Valid {
		id := uint64(channelID.Int64)
		value.NewAPIChannelID = &id
	}
	if !costRatio.Valid {
		return billing.ChannelMapping{}, fmt.Errorf("%w: cost_ratio is NULL", billing.ErrValidation)
	}
	if value.CostRatio, err = billing.ParseRatio(costRatio.String); err != nil {
		return billing.ChannelMapping{}, err
	}
	if syncedVersion.Valid {
		version := uint64(syncedVersion.Int64)
		value.SyncedVersion = &version
	}
	if evidence.Valid && evidence.String != "" {
		value.VerificationEvidence = json.RawMessage(evidence.String)
	}
	return value, nil
}

func nullableChannelID(id *uint64) any {
	if id == nil {
		return nil
	}
	return *id
}

func nullableEvidence(evidence json.RawMessage) any {
	if len(evidence) == 0 {
		return nil
	}
	return string(evidence)
}

func (r *Repository) CreateMapping(ctx context.Context, mapping billing.ChannelMapping) (billing.ChannelMapping, error) {
	if err := mapping.Validate(); err != nil {
		return billing.ChannelMapping{}, err
	}
	if mapping.ID == "" {
		id, err := billing.NewID()
		if err != nil {
			return billing.ChannelMapping{}, err
		}
		mapping.ID = id
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return billing.ChannelMapping{}, fmt.Errorf("begin channel mapping create: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = lockMappingParentsTx(ctx, tx, mapping.Model, mapping.ChannelID, mapping.ChannelID); err != nil {
		return billing.ChannelMapping{}, err
	}
	pricing, err := scanPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumns+" FROM model_pricing WHERE model=?", mapping.Model))
	if err != nil {
		return billing.ChannelMapping{}, err
	}
	if pricing.Type == billing.TypeImage {
		return billing.ChannelMapping{}, billing.ErrValidation
	} // 图片必须经带审计与版本的正式 Mapping 事务创建。
	if err := validateImageMappingTx(ctx, tx, pricing, mapping); err != nil {
		return billing.ChannelMapping{}, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO channel_mappings(id,channel_id,model,channel_name,newapi_channel_id,upstream_model,priority,weight,cost_ratio,status,desired_version,verification_evidence) VALUES(?,?,?,?,?,?,?,?,?,?,1,?)",
		mapping.ID, nullAdminString(mapping.ChannelID), mapping.Model, mapping.ChannelName, nullableChannelID(mapping.NewAPIChannelID), mapping.UpstreamModel, mapping.Priority, mapping.Weight, mapping.CostRatio.String(), string(mapping.Status), nullableEvidence(mapping.VerificationEvidence))
	if err != nil {
		if isDuplicateKey(err) {
			return billing.ChannelMapping{}, fmt.Errorf("%w: mapping for model/channel already exists", billing.ErrValidation)
		}
		return billing.ChannelMapping{}, fmt.Errorf("insert channel mapping: %w", err)
	}
	if err := insertChannelMirrorEvent(ctx, tx, mapping.ID, 1, time.Now().UTC()); err != nil {
		return billing.ChannelMapping{}, err
	}
	if err := tx.Commit(); err != nil {
		return billing.ChannelMapping{}, fmt.Errorf("commit channel mapping create: %w", err)
	}
	return r.mappingByID(ctx, mapping.ID)
}

// UpdateMappingDesired rewrites the desired configuration and bumps
// desired_version by one, guarded by the version the caller observed so a
// concurrent editor cannot be silently overwritten.
func (r *Repository) UpdateMappingDesired(ctx context.Context, mapping billing.ChannelMapping) (billing.ChannelMapping, error) {
	if err := mapping.Validate(); err != nil {
		return billing.ChannelMapping{}, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return billing.ChannelMapping{}, fmt.Errorf("begin channel mapping update: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	observed, err := mappingByIDTx(ctx, tx, mapping.ID, false)
	if err != nil {
		return billing.ChannelMapping{}, err
	}
	if err = lockMappingParentsTx(ctx, tx, observed.Model, observed.ChannelID, mapping.ChannelID); err != nil {
		return billing.ChannelMapping{}, err
	}
	current, err := mappingByIDTx(ctx, tx, mapping.ID, true)
	if err != nil {
		return billing.ChannelMapping{}, err
	}
	if current.Model != observed.Model || current.ChannelID != observed.ChannelID || current.DesiredVersion != mapping.DesiredVersion {
		return billing.ChannelMapping{}, billing.ErrVersionConflict
	}
	if err = guardMirrorMappingMove(ctx, tx, mapping.ID, current.ChannelID, mapping.ChannelID); err != nil {
		return billing.ChannelMapping{}, err
	}
	if err := guardImageMappingTx(ctx, tx, current, mapping); err != nil {
		return billing.ChannelMapping{}, err
	}
	result, err := tx.ExecContext(ctx, "UPDATE channel_mappings SET channel_id=?,newapi_channel_id=?,upstream_model=?,priority=?,weight=?,cost_ratio=?,status=?,verification_evidence=?,desired_version=desired_version+1 WHERE id=? AND desired_version=?",
		nullAdminString(mapping.ChannelID), nullableChannelID(mapping.NewAPIChannelID), mapping.UpstreamModel, mapping.Priority, mapping.Weight, mapping.CostRatio.String(), string(mapping.Status), nullableEvidence(mapping.VerificationEvidence), mapping.ID, mapping.DesiredVersion)
	if err != nil {
		return billing.ChannelMapping{}, fmt.Errorf("update channel mapping: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return billing.ChannelMapping{}, fmt.Errorf("read mapping update count: %w", err)
	}
	if affected != 1 {
		if _, findErr := r.mappingByID(ctx, mapping.ID); errors.Is(findErr, billing.ErrNotFound) {
			return billing.ChannelMapping{}, billing.ErrNotFound
		}
		return billing.ChannelMapping{}, billing.ErrVersionConflict
	}
	nextVersion := mapping.DesiredVersion + 1
	if err := insertChannelMirrorEvent(ctx, tx, mapping.ID, nextVersion, time.Now().UTC()); err != nil {
		return billing.ChannelMapping{}, err
	}
	if err := tx.Commit(); err != nil {
		return billing.ChannelMapping{}, fmt.Errorf("commit channel mapping update: %w", err)
	}
	return r.mappingByID(ctx, mapping.ID)
}

// Legacy writers participate in Serving's model barrier and lock both parents on a move.
func lockMappingParentsTx(ctx context.Context, tx *sql.Tx, model, oldChannel, newChannel string) error {
	var lockedModel string
	if err := tx.QueryRowContext(ctx, `SELECT model FROM model_pricing WHERE model=? FOR SHARE`, model).Scan(&lockedModel); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return billing.ErrNotFound
		}
		return err
	}
	if err := requireNoActivePriceSwitchTx(ctx, tx, model); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM upstream_channels WHERE id IN (?,?) ORDER BY id FOR UPDATE`, oldChannel, newChannel)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE upstream_channels SET synced_version=NULL WHERE id IN (?,?)`, oldChannel, newChannel)
	return err
}

func insertChannelMirrorEvent(ctx context.Context, tx *sql.Tx, mappingID string, version uint64, now time.Time) error {
	eventID, err := billing.NewID()
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"mapping_id": mappingID, "desired_version": version})
	if err != nil {
		return fmt.Errorf("encode channel mirror event: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,created_at) VALUES(?,'channel_mapping',?,'billing.channel_mirror.requested',?,'pending',0,?,?)`, eventID, mappingID, payload, now, now)
	if err != nil {
		return fmt.Errorf("insert channel mirror outbox event: %w", err)
	}
	return nil
}

// MarkMappingSynced confirms the mirror for exactly the current
// desired_version; a stale confirmation must not mask newer intent.
func (r *Repository) MarkMappingSynced(ctx context.Context, id string, version uint64) error {
	result, err := r.db.ExecContext(ctx, "UPDATE channel_mappings SET synced_version=? WHERE id=? AND desired_version=?", version, id, version)
	if err != nil {
		return fmt.Errorf("mark channel mapping synced: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read mapping sync count: %w", err)
	}
	if affected != 1 {
		if _, findErr := r.mappingByID(ctx, id); errors.Is(findErr, billing.ErrNotFound) {
			return billing.ErrNotFound
		}
		return billing.ErrVersionConflict
	}
	return nil
}

func (r *Repository) GetMappingByID(ctx context.Context, id string) (billing.ChannelMapping, error) {
	return r.mappingByID(ctx, id)
}

func (r *Repository) ConfirmMappingSync(ctx context.Context, id string, version uint64, channelID uint64) error {
	if channelID == 0 {
		return billing.ErrValidation
	}
	result, err := r.db.ExecContext(ctx, "UPDATE channel_mappings SET newapi_channel_id=?,synced_version=? WHERE id=? AND desired_version=? AND (newapi_channel_id IS NULL OR newapi_channel_id=?)", channelID, version, id, version, channelID)
	if err != nil {
		return fmt.Errorf("confirm channel mapping sync: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read channel mapping confirmation count: %w", err)
	}
	if affected != 1 {
		mapping, findErr := r.mappingByID(ctx, id)
		if errors.Is(findErr, billing.ErrNotFound) {
			return billing.ErrNotFound
		}
		if findErr != nil {
			return findErr
		}
		// Worker 在远端成功、DB 已确认后崩溃时会重放事件；相同版本与渠道应视为幂等成功。
		if mapping.DesiredVersion == version && mapping.SyncedVersion != nil && *mapping.SyncedVersion == version &&
			mapping.NewAPIChannelID != nil && *mapping.NewAPIChannelID == channelID {
			return nil
		}
		return billing.ErrVersionConflict
	}
	return nil
}

func (r *Repository) mappingByID(ctx context.Context, id string) (billing.ChannelMapping, error) {
	return scanMapping(r.db.QueryRowContext(ctx, "SELECT "+mappingColumns+" FROM channel_mappings WHERE id=? LIMIT 1", id))
}

func (r *Repository) ListMappingsByModel(ctx context.Context, model string) ([]billing.ChannelMapping, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT "+mappingColumns+" FROM channel_mappings WHERE model=? ORDER BY priority ASC,channel_name ASC", model)
	if err != nil {
		return nil, fmt.Errorf("list channel mappings: %w", err)
	}
	defer rows.Close()
	out := make([]billing.ChannelMapping, 0)
	for rows.Next() {
		item, err := scanMapping(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate channel mappings: %w", err)
	}
	return out, nil
}

// 金额快照在 CTE 中必须保留列名，供外层结算队列按稳定字段名读取。
const logColumns = "id,newapi_log_id,user_id,api_key_id,newapi_token_id,model,upstream_model,channel_id,channel_name,provider,request_type,prompt_tokens,cached_prompt_tokens,uncached_prompt_tokens,completion_tokens,image_count,CAST(input_price_snapshot AS CHAR) AS input_price_snapshot,CAST(cached_input_price_snapshot AS CHAR) AS cached_input_price_snapshot,CAST(output_price_snapshot AS CHAR) AS output_price_snapshot,CAST(unit_price_snapshot AS CHAR) AS unit_price_snapshot,CAST(cost AS CHAR) AS cost,CAST(upstream_cost AS CHAR) AS upstream_cost,CAST(gross_margin AS CHAR) AS gross_margin,CAST(newapi_quota AS CHAR) AS newapi_quota,is_billed,billed_at,latency_ms,status,error_code,error_message,prompt_hash,created_at,image_billing_snapshot,request_price_snapshot"

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func nullableInt(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

func nullableQuotaString(value *billing.Quota) any {
	if value == nil {
		return nil
	}
	return value.String()
}

func scanRequestLog(row rowScanner) (billing.RequestLog, error) {
	var value billing.RequestLog
	var tokenID, upstreamModel, channelName, provider, errorCode, errorMessage, promptHash sql.NullString
	var channelID, promptTokens, cachedTokens, uncachedTokens, completionTokens, imageCount sql.NullInt64
	var inputSnap, cachedSnap, outputSnap, unitSnap, cost, upstreamCost, grossMargin, quota sql.NullString
	var billedAt sql.NullTime
	var imageSnapshot, requestSnapshot []byte
	err := row.Scan(&value.ID, &value.NewAPILogID, &value.UserID, &value.APIKeyID, &tokenID, &value.Model, &upstreamModel, &channelID, &channelName, &provider, &value.RequestType, &promptTokens, &cachedTokens, &uncachedTokens, &completionTokens, &imageCount, &inputSnap, &cachedSnap, &outputSnap, &unitSnap, &cost, &upstreamCost, &grossMargin, &quota, &value.IsBilled, &billedAt, &value.LatencyMS, &value.Status, &errorCode, &errorMessage, &promptHash, &value.CreatedAt, &imageSnapshot, &requestSnapshot)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.RequestLog{}, billing.ErrNotFound
	}
	if err != nil {
		return billing.RequestLog{}, fmt.Errorf("scan request log: %w", err)
	}
	value.ImageBillingSnapshot, err = billing.DecodeImageSnapshot(imageSnapshot)
	if err != nil {
		return value, err
	}
	value.RequestPriceSnapshot, err = billing.DecodeRequestPriceSnapshot(requestSnapshot)
	if err != nil {
		return value, err
	}
	value.NewAPITokenID = tokenID.String
	value.UpstreamModel = upstreamModel.String
	value.ChannelName = channelName.String
	value.Provider = provider.String
	value.ErrorCode = errorCode.String
	value.ErrorMessage = errorMessage.String
	value.PromptHash = promptHash.String
	if channelID.Valid {
		id := uint64(channelID.Int64)
		value.ChannelID = &id
	}
	for _, pair := range []struct {
		src sql.NullInt64
		dst **int64
	}{{promptTokens, &value.PromptTokens}, {cachedTokens, &value.CachedPromptTokens}, {uncachedTokens, &value.UncachedPromptTokens}, {completionTokens, &value.CompletionTokens}, {imageCount, &value.ImageCount}} {
		if pair.src.Valid {
			count := pair.src.Int64
			*pair.dst = &count
		}
	}
	if value.InputPriceSnapshot, err = scanNullablePrice(inputSnap, billing.MaxUnitPrice); err != nil {
		return value, err
	}
	if value.CachedInputPriceSnapshot, err = scanNullablePrice(cachedSnap, billing.MaxUnitPrice); err != nil {
		return value, err
	}
	if value.OutputPriceSnapshot, err = scanNullablePrice(outputSnap, billing.MaxUnitPrice); err != nil {
		return value, err
	}
	if value.UnitPriceSnapshot, err = scanNullablePrice(unitSnap, billing.MaxUnitPrice); err != nil {
		return value, err
	}
	if !cost.Valid {
		return value, fmt.Errorf("%w: cost is NULL", billing.ErrValidation)
	}
	if value.Cost, err = billing.ParsePrice(cost.String, billing.MaxCost); err != nil {
		return value, err
	}
	if value.UpstreamCost, err = scanNullablePrice(upstreamCost, billing.MaxCost); err != nil {
		return value, err
	}
	if value.GrossMargin, err = scanNullablePrice(grossMargin, billing.MaxCost); err != nil {
		return value, err
	}
	if quota.Valid {
		parsed, err := billing.ParseQuota(quota.String)
		if err != nil {
			return value, err
		}
		value.NewAPIQuota = &parsed
	}
	if billedAt.Valid {
		at := billedAt.Time
		value.BilledAt = &at
	}
	return value, nil
}

// InsertIdempotent inserts the usage fact or, when newapi_log_id already
// exists, returns the stored row untouched with inserted=false. It never
// updates an existing row: overlapping /api/log pulls must not mutate facts.
func (r *Repository) InsertIdempotent(ctx context.Context, log billing.RequestLog) (billing.RequestLog, bool, error) {
	if err := log.Validate(); err != nil {
		return billing.RequestLog{}, false, err
	}
	if log.ID == "" {
		id, err := billing.NewID()
		if err != nil {
			return billing.RequestLog{}, false, err
		}
		log.ID = id
	}
	if log.CreatedAt.IsZero() {
		log.CreatedAt = time.Now().UTC()
	}
	snapshot, err := billing.EncodeImageSnapshot(log.ImageBillingSnapshot)
	if err != nil {
		return billing.RequestLog{}, false, err
	}
	requestSnapshot, err := billing.EncodeRequestPriceSnapshot(log.RequestPriceSnapshot)
	if err != nil {
		return billing.RequestLog{}, false, err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO request_logs(id,newapi_log_id,user_id,api_key_id,newapi_token_id,model,upstream_model,channel_id,channel_name,provider,request_type,prompt_tokens,cached_prompt_tokens,uncached_prompt_tokens,completion_tokens,image_count,input_price_snapshot,cached_input_price_snapshot,output_price_snapshot,unit_price_snapshot,cost,upstream_cost,gross_margin,newapi_quota,is_billed,billed_at,latency_ms,status,error_code,error_message,prompt_hash,created_at,image_billing_snapshot,request_price_snapshot) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,FALSE,NULL,?,?,?,?,?,?,?,?)`,
		log.ID, log.NewAPILogID, log.UserID, log.APIKeyID, nullableString(log.NewAPITokenID), log.Model, nullableString(log.UpstreamModel), nullableChannelID(log.ChannelID), nullableString(log.ChannelName), nullableString(log.Provider), string(log.RequestType), nullableInt(log.PromptTokens), nullableInt(log.CachedPromptTokens), nullableInt(log.UncachedPromptTokens), nullableInt(log.CompletionTokens), nullableInt(log.ImageCount), nullablePriceString(log.InputPriceSnapshot), nullablePriceString(log.CachedInputPriceSnapshot), nullablePriceString(log.OutputPriceSnapshot), nullablePriceString(log.UnitPriceSnapshot), log.Cost.String(), nullablePriceString(log.UpstreamCost), nullablePriceString(log.GrossMargin), nullableQuotaString(log.NewAPIQuota), log.LatencyMS, string(log.Status), nullableString(log.ErrorCode), nullableString(log.ErrorMessage), nullableString(log.PromptHash), log.CreatedAt, snapshot, requestSnapshot)
	if err == nil {
		stored, err := r.logByID(ctx, log.ID)
		if err != nil {
			return billing.RequestLog{}, false, err
		}
		return stored, true, nil
	}
	if !isDuplicateKey(err) {
		return billing.RequestLog{}, false, fmt.Errorf("insert request log: %w", err)
	}
	existing, findErr := scanRequestLog(r.db.QueryRowContext(ctx, "SELECT "+logColumns+" FROM request_logs WHERE newapi_log_id=? LIMIT 1", log.NewAPILogID))
	if findErr != nil {
		return billing.RequestLog{}, false, findErr
	}
	if existing.ImageBillingSnapshot != nil || log.ImageBillingSnapshot != nil || existing.RequestType == billing.RequestImage || log.RequestType == billing.RequestImage {
		if !billing.SameImageRequestFact(existing, log) {
			return billing.RequestLog{}, false, billing.ErrValidation
		}
	}
	return existing, false, nil
}

// MarkBilled flips is_billed false->true exactly once. The WHERE guard is the
// CAS: a second settlement attempt affects zero rows and maps to
// ErrAlreadyBilled so no double charge can be recorded.
func (r *Repository) MarkBilled(ctx context.Context, id string, billedAt time.Time) error {
	result, err := r.db.ExecContext(ctx, "UPDATE request_logs SET is_billed=TRUE,billed_at=? WHERE id=? AND is_billed=FALSE", billedAt.UTC(), id)
	if err != nil {
		return fmt.Errorf("mark request log billed: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read billed update count: %w", err)
	}
	if affected == 1 {
		return nil
	}
	if _, findErr := r.logByID(ctx, id); errors.Is(findErr, billing.ErrNotFound) {
		return billing.ErrNotFound
	}
	return billing.ErrAlreadyBilled
}

func (r *Repository) logByID(ctx context.Context, id string) (billing.RequestLog, error) {
	return scanRequestLog(r.db.QueryRowContext(ctx, "SELECT "+logColumns+" FROM request_logs WHERE id=? LIMIT 1", id))
}

// ListUnbilled 按属主分页，每用户只返回最早未结算事实。
func (r *Repository) ListUnbilled(ctx context.Context, limit int, afterUser ...string) ([]billing.RequestLog, error) {
	if limit <= 0 {
		return nil, billing.ErrValidation
	}
	query := "WITH ranked AS (SELECT " + logColumns + ",ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY created_at ASC,id ASC) AS user_rank FROM request_logs WHERE is_billed=FALSE) SELECT " + logColumns + " FROM ranked WHERE user_rank=1"
	args := []any{}
	// 游标只作用于各用户最早一笔的结果，不能在分组前过滤而跳过同用户前序。
	if len(afterUser) > 0 {
		query += " AND user_id>?"
		args = append(args, afterUser[0])
	}
	query += " ORDER BY user_id ASC LIMIT ?"
	args = append(args, limit)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list unbilled request logs: %w", err)
	}
	defer rows.Close()
	out := make([]billing.RequestLog, 0)
	for rows.Next() {
		item, err := scanRequestLog(rows)
		if err != nil {
			if !errors.Is(err, billing.ErrValidation) && !errors.Is(err, billing.ErrAmountOverflow) {
				return nil, err
			}
			// 已完成整行 Scan 后的金额解码错误保留属主与排序键；DB/Scan 故障仍停止。
			item.SettlementError = err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate unbilled request logs: %w", err)
	}
	return out, nil
}

func (r *Repository) ListByUser(ctx context.Context, userID string, limit int, cursor *billing.LogCursor) ([]billing.RequestLog, error) {
	if limit <= 0 {
		return nil, billing.ErrValidation
	}
	query := "SELECT " + logColumns + " FROM request_logs WHERE user_id=?"
	args := []any{userID}
	if cursor != nil {
		query += " AND (created_at<? OR (created_at=? AND id<?))"
		args = append(args, cursor.CreatedAt, cursor.CreatedAt, cursor.ID)
	}
	query += " ORDER BY created_at DESC,id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list request logs: %w", err)
	}
	defer rows.Close()
	out := make([]billing.RequestLog, 0)
	for rows.Next() {
		item, err := scanRequestLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate request logs: %w", err)
	}
	return out, nil
}
