package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"reflect"
	"time"
)

func (r *Repository) ResolveStoredRequestLog(ctx context.Context, row ingest.RawRow) (billing.RequestLog, bool, error) {
	log, err := billingmysql.New(r.db).GetAdminRequest(ctx, row.ID)
	if errors.Is(err, billing.ErrNotFound) {
		return billing.RequestLog{}, false, nil
	}
	if err != nil {
		return log, false, err
	}
	payload, err := ingest.RedactLogRow(row)
	if err != nil {
		return log, false, err
	}
	if log.NewAPILogID != row.ID || !heldFactMatches(payload, log) {
		return log, false, ingest.ErrSourceDrift
	}
	return log, true, nil
}

func (r *Repository) ResolveFixedImage(ctx context.Context, row ingest.RawRow) (billing.FixedImageSnapshot, error) {
	if row.ChannelID == nil || row.RequestID == "" {
		return billing.FixedImageSnapshot{}, ingest.ErrImageContractUnknown
	}
	var s billing.FixedImageSnapshot
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return s, err
	}
	defer tx.Rollback()
	var locked string
	if err := tx.QueryRowContext(ctx, `SELECT model FROM model_pricing WHERE model=BINARY ? FOR SHARE`, row.PublicModel).Scan(&locked); errors.Is(err, sql.ErrNoRows) {
		return s, ingest.ErrImageContractUnknown
	} else if err != nil {
		return s, err
	}
	var evidence, publication []byte
	var price, buy, ratio string
	var supplier, fingerprint string
	rows, err := tx.QueryContext(ctx, `SELECT p.id,p.model,p.revision,CAST(p.unit_price AS CHAR),CAST(p.cost_unit_price AS CHAR),m.id,m.desired_version,m.newapi_channel_id,m.upstream_model,CAST(m.cost_ratio AS CHAR),m.verification_evidence,c.provider,cc.secret_fingerprint FROM model_pricing p JOIN channel_mappings m ON m.model=p.model JOIN upstream_channels c ON c.id=m.channel_id JOIN channel_credentials cc ON cc.channel_id=c.id WHERE m.newapi_channel_id=? AND m.upstream_model=BINARY ? AND p.model=BINARY ? AND p.type='image' AND p.pricing_unit='per_image' LIMIT 2`, *row.ChannelID, row.UpstreamModel, row.PublicModel)
	if err != nil {
		return s, err
	}
	count := 0
	for rows.Next() {
		count++
		err = rows.Scan(&s.PricingID, &s.Model, &s.Revision, &price, &buy, &s.MappingID, &s.MappingVersion, &s.ChannelID, &s.UpstreamModel, &ratio, &evidence, &supplier, &fingerprint)
		if err != nil {
			rows.Close()
			return s, err
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return s, err
	}
	if count != 1 {
		return s, ingest.ErrImageContractUnknown
	}
	contract, err := billing.ParseFixedImageContract(evidence)
	if err != nil {
		return s, ingest.ErrImageContractUnknown
	}
	if contract.Scope == "isolated_mock" && !billing.AllowMockImageContract() {
		return s, ingest.ErrImageContractUnknown
	}
	var channelID, baseURL string
	if err = tx.QueryRowContext(ctx, `SELECT m.channel_id,c.base_url FROM channel_mappings m JOIN upstream_channels c ON c.id=m.channel_id WHERE m.id=?`, s.MappingID).Scan(&channelID, &baseURL); err != nil {
		return s, err
	}
	if contract.ChannelID != channelID || contract.BaseURL != baseURL || contract.Supplier != supplier || contract.UpstreamModel != s.UpstreamModel {
		return s, ingest.ErrImageContractUnknown
	}
	if s.UnitPrice, err = billing.ParsePrice(price, billing.MaxUnitPrice); err != nil {
		return s, ingest.ErrImageContractUnknown
	}
	if s.ProcurementPrice, err = billing.ParsePrice(buy, billing.MaxUnitPrice); err != nil {
		return s, ingest.ErrImageContractUnknown
	}
	if s.CostRatio, err = billing.ParseRatio(ratio); err != nil {
		return s, ingest.ErrImageContractUnknown
	}
	err = tx.QueryRowContext(ctx, `SELECT after_json FROM audit_logs WHERE resource_id=? AND action='model_catalog.enable' AND outcome='succeeded' AND JSON_EXTRACT(after_json,'$.fixed_image.published_at') IS NOT NULL ORDER BY CAST(REPLACE(REPLACE(JSON_UNQUOTE(JSON_EXTRACT(after_json,'$.fixed_image.published_at')),'T',' '),'Z','') AS DATETIME(6)) ASC,created_at ASC,id ASC LIMIT 1`, s.Model).Scan(&publication)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ingest.ErrImageContractUnknown
	}
	if err != nil {
		return s, err
	}
	var release struct {
		Fixed *billing.FixedImageSnapshot `json:"fixed_image"`
	}
	if json.Unmarshal(publication, &release) != nil || release.Fixed == nil || release.Fixed.PricingID != s.PricingID || release.Fixed.UnitPrice != s.UnitPrice || release.Fixed.ProcurementPrice != s.ProcurementPrice {
		return s, ingest.ErrImageContractUnknown
	}
	s.PublishedAt = release.Fixed.PublishedAt
	if release.Fixed.MappingID == s.MappingID {
		if release.Fixed.CostRatio != s.CostRatio || !reflect.DeepEqual(release.Fixed.Contract, contract) {
			return s, ingest.ErrImageContractUnknown
		}
		s.MappingVersion = release.Fixed.MappingVersion
	} else {
		var mappingPublication []byte
		if err := tx.QueryRowContext(ctx, `SELECT after_json FROM audit_logs WHERE resource_id=? AND action='channel_mapping.create' AND outcome='succeeded' ORDER BY id ASC LIMIT 1`, s.MappingID).Scan(&mappingPublication); err != nil {
			return s, ingest.ErrImageContractUnknown
		}
		var initial struct {
			ConfirmedAt time.Time       `json:"image_confirmed_at"`
			Version     uint64          `json:"desired_version"`
			Evidence    json.RawMessage `json:"verification_evidence"`
			CostRatio   string          `json:"cost_ratio"`
		}
		if json.Unmarshal(mappingPublication, &initial) != nil || initial.ConfirmedAt.IsZero() || initial.Version == 0 || initial.CostRatio != s.CostRatio.String() {
			return s, ingest.ErrImageContractUnknown
		}
		original, err := billing.ParseFixedImageContract(initial.Evidence)
		if err != nil || !reflect.DeepEqual(original, contract) {
			return s, ingest.ErrImageContractUnknown
		}
		if initial.ConfirmedAt.After(s.PublishedAt) {
			s.PublishedAt = initial.ConfirmedAt
		}
		s.MappingVersion = initial.Version
	}
	s.Revision = release.Fixed.Revision
	s.Contract = contract
	s.Supplier = supplier
	return s, tx.Commit()
}
