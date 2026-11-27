package mysqlrepo

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"runtime"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
)

// 恢复调用必须指定原始脱敏事实的完整哈希；死信时间保留为审计证据。
func (r *Repository) RecoverFixtureImageHold(ctx context.Context, log billing.RequestLog, payloadSHA256 string, now time.Time) (bool, error) {
	hash, err := hex.DecodeString(payloadSHA256)
	if os.Getenv("UNA_AB_ISOLATED") != "1" || runtime.GOOS != "linux" || err != nil || len(hash) != 32 || log.ImageBillingSnapshot == nil {
		return false, billing.ErrValidation
	}
	return r.storeResolved(ctx, log, now, payloadSHA256)
}

// 仅隔离 fixture 可用；没有生产 HTTP、环境配置或供应商调用入口。
func (r *Repository) StoreFixtureImageBinding(ctx context.Context, b billing.ImageRequestBinding) (billing.ImageRequestBinding, error) {
	if os.Getenv("UNA_AB_ISOLATED") != "1" || runtime.GOOS != "linux" || b.Contract.Validate() != nil {
		return billing.ImageRequestBinding{}, billing.ErrValidation
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return billing.ImageRequestBinding{}, err
	}
	defer tx.Rollback()
	if existing, err := r.resolveImageBinding(ctx, tx, b.RequestID, true); err == nil {
		b.AcceptedAt = existing.AcceptedAt
		if !reflect.DeepEqual(existing, b) {
			return billing.ImageRequestBinding{}, ingest.ErrSourceDrift
		}
		return existing, tx.Commit()
	} else if !errors.Is(err, ingest.ErrImageContractUnknown) {
		return billing.ImageRequestBinding{}, err
	}
	if !b.AcceptedAt.IsZero() {
		return billing.ImageRequestBinding{}, billing.ErrValidation
	}
	// 指定版本已可见后，才由同一事务取得接受时点；不接收调用方回填的时间。
	if err := verifyImagePricingRevision(ctx, tx, b); err != nil {
		return billing.ImageRequestBinding{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(6)`).Scan(&b.AcceptedAt); err != nil {
		return billing.ImageRequestBinding{}, err
	}
	if err := b.Validate(); err != nil {
		return billing.ImageRequestBinding{}, err
	}
	payload, err := json.Marshal(b)
	if err != nil {
		return billing.ImageRequestBinding{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO image_request_bindings(request_id,newapi_token_id,public_model,upstream_model,channel_id,accepted_at,binding) VALUES(?,?,?,?,?,?,?)`, b.RequestID, b.NewAPITokenID, b.PublicModel, b.UpstreamModel, b.ChannelID, b.AcceptedAt, payload)
	if isDuplicateKey(err) {
		_ = tx.Rollback()
		existing, readErr := r.ResolveImageBinding(ctx, b.RequestID)
		if readErr != nil {
			return billing.ImageRequestBinding{}, readErr
		}
		b.AcceptedAt = existing.AcceptedAt
		if !reflect.DeepEqual(existing, b) {
			return billing.ImageRequestBinding{}, ingest.ErrSourceDrift
		}
		return existing, nil
	}
	if err != nil {
		return billing.ImageRequestBinding{}, err
	}
	if err := tx.Commit(); err != nil {
		return billing.ImageRequestBinding{}, err
	}
	return b, nil
}

func (r *Repository) ResolveImageBinding(ctx context.Context, requestID string) (billing.ImageRequestBinding, error) {
	return r.resolveImageBinding(ctx, r.db, requestID, false)
}

type imageBindingQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (r *Repository) resolveImageBinding(ctx context.Context, q imageBindingQuerier, requestID string, lock bool) (billing.ImageRequestBinding, error) {
	var raw []byte
	var token, publicModel, upstream string
	var channel uint64
	var accepted time.Time
	query := `SELECT binding,newapi_token_id,public_model,upstream_model,channel_id,accepted_at FROM image_request_bindings WHERE request_id=?`
	if lock {
		query += ` FOR UPDATE`
	}
	err := q.QueryRowContext(ctx, query, requestID).Scan(&raw, &token, &publicModel, &upstream, &channel, &accepted)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.ImageRequestBinding{}, ingest.ErrImageContractUnknown
	}
	if err != nil {
		return billing.ImageRequestBinding{}, err
	}
	var b billing.ImageRequestBinding
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&b) != nil {
		return b, ingest.ErrImageContractUnknown
	}
	var extra any
	if d.Decode(&extra) != io.EOF || b.Validate() != nil || b.RequestID != requestID || b.NewAPITokenID != token || b.PublicModel != publicModel || b.UpstreamModel != upstream || b.ChannelID != channel || !b.AcceptedAt.Equal(accepted) {
		return b, ingest.ErrImageContractUnknown
	}
	return b, verifyImagePricingRevision(ctx, q, b)
}

func verifyImagePricingRevision(ctx context.Context, q imageBindingQuerier, b billing.ImageRequestBinding) error {
	var raw []byte
	err := q.QueryRowContext(ctx, `SELECT snapshot FROM model_pricing_revisions WHERE model=BINARY ? AND revision=? FOR SHARE`, b.PublicModel, b.Contract.Revision).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ingest.ErrImageContractUnknown
	}
	if err != nil {
		return err
	}
	var p billing.AdminPricingView
	if json.Unmarshal(raw, &p) != nil || p.ID != b.Contract.PricingID || p.Model != b.PublicModel || p.Revision != b.Contract.Revision || p.Type != billing.TypeImage || p.Unit != billing.PerImage || p.UnitPrice == nil || p.CostUnitPrice == nil || *p.UnitPrice != b.Contract.SellingPrice.String() || *p.CostUnitPrice != b.Contract.ProcurementPrice.String() {
		return ingest.ErrImageContractUnknown
	}
	return nil
}
