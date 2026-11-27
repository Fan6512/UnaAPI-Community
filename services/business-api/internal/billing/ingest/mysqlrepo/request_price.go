package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/imageapi"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
)

type appliedPriceOperation struct {
	snapshot  billing.MirrorExecutionSnapshot
	remote    uint64
	confirmed time.Time
}

func (r *Repository) appliedPriceOperation(ctx context.Context, id string) (appliedPriceOperation, error) {
	var op appliedPriceOperation
	var raw []byte
	var mapping, status string
	var version uint64
	var remote sql.NullInt64
	var confirmed sql.NullTime
	err := r.db.QueryRowContext(ctx, `SELECT mapping_id,mapping_version,status,remote_channel_id,confirmed_at,execution_snapshot FROM channel_mirror_operations WHERE id=?`, id).Scan(&mapping, &version, &status, &remote, &confirmed, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return op, ingest.ErrPricingMissing
	}
	if err != nil {
		return op, err
	}
	if status != "applied" || !remote.Valid || remote.Int64 <= 0 || !confirmed.Valid || confirmed.Time.IsZero() || json.Unmarshal(raw, &op.snapshot) != nil || op.snapshot.Version != 1 || !op.snapshot.Accepting || op.snapshot.MappingID != mapping || op.snapshot.MappingVersion != version {
		return op, ingest.ErrPricingMissing
	}
	op.remote, op.confirmed = uint64(remote.Int64), confirmed.Time
	return op, nil
}

func (r *Repository) ResolvePricedRequest(ctx context.Context, row ingest.ParsedRow, attribution ingest.Attribution) (billing.RequestLog, error) {
	id, err := billing.NewID()
	if err != nil {
		return billing.RequestLog{}, err
	}
	return r.resolvePricedRequest(ctx, id, row, attribution)
}

func (r *Repository) resolvePricedRequest(ctx context.Context, id string, row ingest.ParsedRow, attribution ingest.Attribution) (billing.RequestLog, error) {
	identity, execution := row.Raw.RequestPriceIdentity, row.Raw.ExecutionIdentity
	if identity.Validate() != nil || execution.Validate() != nil || row.Raw.ChannelID == nil {
		return billing.RequestLog{}, ingest.ErrPricingMissing
	}
	var acceptanceID string
	err := r.db.QueryRowContext(ctx, `SELECT id FROM channel_mirror_operations WHERE status='applied' AND JSON_UNQUOTE(JSON_EXTRACT(execution_snapshot,'$.gate_operation_id'))=? AND CAST(JSON_UNQUOTE(JSON_EXTRACT(execution_snapshot,'$.gate_generation')) AS UNSIGNED)=? ORDER BY id LIMIT 1`, identity.AcceptanceOperationID, identity.GateGeneration).Scan(&acceptanceID)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.RequestLog{}, ingest.ErrPricingMissing
	}
	if err != nil {
		return billing.RequestLog{}, err
	}
	acceptance, err := r.appliedPriceOperation(ctx, acceptanceID)
	if err != nil {
		return billing.RequestLog{}, err
	}
	if acceptance.snapshot.Pricing.ID != identity.PricingID || acceptance.snapshot.Pricing.Revision != identity.PricingRevision || acceptance.snapshot.Pricing.Model != identity.PublicModel || acceptance.snapshot.GateGeneration != identity.GateGeneration {
		return billing.RequestLog{}, ingest.ErrPricingMissing
	}
	if acceptance.snapshot.Pricing.Type == billing.TypeImage {
		fixed := acceptance.snapshot.FixedImage
		unit := acceptance.snapshot.Pricing.UnitPrice
		if fixed == nil || unit == nil || fixed.PricingID != identity.PricingID || fixed.Revision != identity.PricingRevision || fixed.Model != identity.PublicModel || fixed.PublishedAt.IsZero() || fixed.PublishedAt.After(identity.AcceptedAt) {
			return billing.RequestLog{}, ingest.ErrPricingMissing
		}
		price, err := billing.ParsePrice(*unit, billing.MaxUnitPrice)
		if err != nil || fixed.UnitPrice != price {
			return billing.RequestLog{}, ingest.ErrPricingMissing
		}
	}
	success, err := r.appliedPriceOperation(ctx, execution.OperationID)
	if err != nil {
		return billing.RequestLog{}, err
	}
	if success.snapshot.MappingID != execution.MappingID || success.snapshot.MappingVersion != execution.MappingVersion || success.remote != *row.Raw.ChannelID || success.snapshot.Pricing.Model != identity.PublicModel || success.snapshot.UpstreamModel != row.Raw.UpstreamModel || success.snapshot.MappingEnabled != nil && !*success.snapshot.MappingEnabled {
		return billing.RequestLog{}, ingest.ErrPricingMissing
	}
	var revision []byte
	err = r.db.QueryRowContext(ctx, `SELECT snapshot FROM model_pricing_revisions WHERE model=BINARY ? AND revision=?`, identity.PublicModel, identity.PricingRevision).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.RequestLog{}, ingest.ErrPricingMissing
	}
	if err != nil {
		return billing.RequestLog{}, err
	}
	historical, err := billing.PricingFromRevision(revision)
	if err != nil || historical.Pricing.ID != identity.PricingID {
		return billing.RequestLog{}, ingest.ErrPricingMissing
	}
	ratio, err := billing.ParseRatio(success.snapshot.CostRatio)
	if err != nil {
		return billing.RequestLog{}, ingest.ErrPricingMissing
	}
	snapshot, effective, err := billing.NewRequestPriceSnapshot(billing.ProjectAdminPricing(historical), success.snapshot.Pricing, *identity, *execution, ratio)
	if err != nil {
		return billing.RequestLog{}, ingest.ErrPricingMissing
	}
	snapshot.RequestPath, snapshot.IsStream = row.Raw.RequestPath, row.Raw.IsStream
	if effective.Type == billing.TypeImage && effective.Unit == billing.PerImage {
		fixed := success.snapshot.FixedImage
		if fixed == nil || fixed.Contract.ValidateAcceptedAt(identity.AcceptedAt) != nil || fixed.Model != identity.PublicModel || fixed.MappingID != execution.MappingID || fixed.MappingVersion != execution.MappingVersion || fixed.ChannelID != *row.Raw.ChannelID || fixed.UpstreamModel != row.Raw.UpstreamModel || fixed.CostRatio != ratio || effective.UnitPrice == nil || effective.CostUnitPrice == nil || fixed.ProcurementPrice != *effective.CostUnitPrice {
			return billing.RequestLog{}, ingest.ErrImageContractUnknown
		}
		if fixed.Execution != nil {
			reservation, err := imageapi.New(r.db).GetByFork(ctx, row.Raw.RequestID)
			if errors.Is(err, sql.ErrNoRows) {
				return billing.RequestLog{}, ingest.ErrImageContractUnknown
			}
			if err != nil {
				return billing.RequestLog{}, err
			}
			saved := reservation.Fixed
			if saved == nil || saved.Execution == nil || len(saved.ParametersDigest) != 64 || saved.Execution.Profile != fixed.Execution.Profile ||
				saved.Execution.CapabilitiesDigest != fixed.Execution.CapabilitiesDigest || reservation.UserID != attribution.UserID ||
				reservation.KeyID != attribution.APIKeyID || reservation.TokenID != row.Raw.TokenID || reservation.FrozenPricing == nil ||
				!reflect.DeepEqual(*reservation.FrozenPricing, snapshot.Pricing) {
				return billing.RequestLog{}, ingest.ErrImageContractUnknown
			}
			mirrorBinding := *saved
			mirrorBinding.Execution = fixed.Execution
			mirrorBinding.ParametersDigest = ""
			if !reflect.DeepEqual(mirrorBinding, *fixed) {
				return billing.RequestLog{}, ingest.ErrImageContractUnknown
			}
			fixed = saved
		}
		decision := fixed.Decide(row.Raw.ImageFacts, row.Raw.Status, row.Raw.RequestPath)
		outputCount := decision.Quantity
		if decision.State == billing.ImageHold {
			if row.Raw.Status != billing.RequestFailed || row.Raw.RequestPath != "/v1/images/generations" || row.Raw.IsStream {
				return billing.RequestLog{}, ingest.ErrImageContractUnknown
			}
			reservation, err := imageapi.New(r.db).GetByFork(ctx, row.Raw.RequestID)
			if errors.Is(err, sql.ErrNoRows) {
				return billing.RequestLog{}, ingest.ErrImageContractUnknown
			}
			if err != nil {
				return billing.RequestLog{}, err
			}
			if reservation.UserID != attribution.UserID || reservation.Model != identity.PublicModel || reservation.KeyID != attribution.APIKeyID ||
				reservation.TokenID != row.Raw.TokenID || reservation.FrozenPricing == nil ||
				!reflect.DeepEqual(*reservation.FrozenPricing, snapshot.Pricing) {
				return billing.RequestLog{}, ingest.ErrImageContractUnknown
			}
			if fixed.Contract.Scope == "real" {
				if reservation.Fixed == nil || !reflect.DeepEqual(*reservation.Fixed, *fixed) {
					return billing.RequestLog{}, ingest.ErrImageContractUnknown
				}
			} else if reservation.Fixed != nil || *effective.UnitPrice != 500000 || *effective.CostUnitPrice != 100000 || ratio != 10000 {
				return billing.RequestLog{}, ingest.ErrImageContractUnknown
			}
			if reservation.State == "hold" {
				return billing.RequestLog{}, ingest.ErrPricingMissing
			}
			if reservation.State != "charged" || len(reservation.Result) != 0 {
				return billing.RequestLog{}, ingest.ErrImageContractUnknown
			}
			debit, err := walletmysql.New(r.db).TransactionByNo(ctx, "image-resolve:"+reservation.RequestID)
			if errors.Is(err, sql.ErrNoRows) {
				return billing.RequestLog{}, ingest.ErrImageContractUnknown
			}
			if err != nil {
				return billing.RequestLog{}, err
			}
			if !reservation.MatchesFailureDebit(debit) {
				return billing.RequestLog{}, ingest.ErrImageContractUnknown
			}
			decision = billing.ImageDecision{State: billing.ImageFailedCharged, Quantity: 1}
		}
		sale, err := billing.ComputeUnitCost(decision.Quantity, *effective.UnitPrice)
		_, upstream, _, amountErr := fixed.Amounts(decision.Quantity)
		margin := sale - upstream
		if amountErr != nil {
			return billing.RequestLog{}, amountErr
		}
		if err != nil {
			return billing.RequestLog{}, err
		}
		log := billing.RequestLog{ID: id, NewAPILogID: row.Raw.ID, UserID: attribution.UserID, APIKeyID: attribution.APIKeyID, NewAPITokenID: row.Raw.TokenID, Model: identity.PublicModel, UpstreamModel: row.Raw.UpstreamModel, ChannelID: row.Raw.ChannelID, RequestType: billing.RequestImage, PromptTokens: row.Raw.PromptTokens, CachedPromptTokens: row.Raw.CachedPromptTokens, CompletionTokens: row.Raw.CompletionTokens, ImageCount: &outputCount, UnitPriceSnapshot: effective.UnitPrice, Cost: sale, UpstreamCost: &upstream, GrossMargin: &margin, NewAPIQuota: row.Quota, LatencyMS: row.Raw.LatencyMS, Status: row.Raw.Status, ErrorCode: row.Raw.ErrorCode, CreatedAt: row.Raw.CreatedAt, RequestPriceSnapshot: snapshot, ImageBillingSnapshot: &billing.ImageBillingSnapshot{Version: 3, Mode: "historical_revision", Fixed: fixed, RequestID: row.Raw.RequestID, Facts: row.Raw.ImageFacts, RequestPath: row.Raw.RequestPath, IsStream: row.Raw.IsStream, LegacyImageCount: row.Raw.ImageCount, Decision: decision}}
		return log, log.Validate()
	}
	if effective.Type != billing.TypeText || effective.Unit != billing.PerToken {
		return billing.RequestLog{}, ingest.ErrImageContractUnknown
	}
	log, err := ingest.BuildRequestLog(id, row, attribution, ingest.CatalogSnapshot{Model: identity.PublicModel, Provider: effective.Provider, ChannelID: row.Raw.ChannelID, CostRatio: ratio, Pricing: effective})
	if err != nil {
		return billing.RequestLog{}, err
	}
	log.RequestPriceSnapshot = snapshot
	return log, log.Validate()
}

func (r *Repository) verifyRequestPriceSnapshot(ctx context.Context, log billing.RequestLog) error {
	s := log.RequestPriceSnapshot
	row := ingest.RawRow{ID: log.NewAPILogID, CreatedAt: log.CreatedAt, TokenID: log.NewAPITokenID, UpstreamModel: log.UpstreamModel, PublicModel: log.Model, RequestID: s.Identity.RequestID, RequestPath: s.RequestPath, IsStream: s.IsStream, ChannelID: log.ChannelID, PromptTokens: log.PromptTokens, CachedPromptTokens: log.CachedPromptTokens, CompletionTokens: log.CompletionTokens, Status: log.Status, ErrorCode: log.ErrorCode, LatencyMS: log.LatencyMS, IdentityRequired: true, RequestPriceIdentity: &s.Identity, ExecutionIdentity: &s.Execution}
	if image := log.ImageBillingSnapshot; image != nil {
		row.ImageFacts = image.Facts
		row.ImageCount = image.LegacyImageCount
	}
	parsed, err := ingest.ParseLogRow(row)
	if err != nil {
		return err
	}
	rebuilt, err := r.resolvePricedRequest(ctx, log.ID, parsed, ingest.Attribution{UserID: log.UserID, APIKeyID: log.APIKeyID})
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(rebuilt.RequestPriceSnapshot, log.RequestPriceSnapshot) || rebuilt.Cost != log.Cost || !reflect.DeepEqual(rebuilt.UpstreamCost, log.UpstreamCost) {
		return ingest.ErrSourceDrift
	}
	if image := log.ImageBillingSnapshot; image != nil && image.Fixed != nil && image.Fixed.Execution != nil &&
		!reflect.DeepEqual(rebuilt.ImageBillingSnapshot, image) {
		return ingest.ErrSourceDrift
	}
	return nil
}
