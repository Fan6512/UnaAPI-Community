package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
)

// GetMirrorProjection 从 Business DB 读取当前映射、渠道配置与加密凭据；outbox payload 本身不携带秘密。
func (r *Repository) GetMirrorProjection(ctx context.Context, mappingID string) (channeladmin.MirrorProjection, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return channeladmin.MirrorProjection{}, err
	}
	defer func() { _ = tx.Rollback() }()
	projection, err := mirrorProjectionTx(ctx, tx, mappingID)
	if err != nil {
		return channeladmin.MirrorProjection{}, err
	}
	if err = tx.Commit(); err != nil {
		return channeladmin.MirrorProjection{}, err
	}
	return projection, nil
}

func mirrorProjectionTx(ctx context.Context, tx *sql.Tx, mappingID string) (channeladmin.MirrorProjection, error) {
	mapping, err := mappingByIDTx(ctx, tx, mappingID, false)
	if err != nil {
		return channeladmin.MirrorProjection{}, err
	}
	if mapping.ChannelID == "" {
		return channeladmin.MirrorProjection{}, channeladmin.ErrValidation
	}
	pricing, err := scanVersionedPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumnsWithRevision+" FROM model_pricing WHERE model=? LIMIT 1", mapping.Model))
	if err != nil {
		return channeladmin.MirrorProjection{}, err
	}
	channel, err := channelByIDTx(ctx, tx, mapping.ChannelID, false)
	if err != nil {
		return channeladmin.MirrorProjection{}, err
	}
	var raw []byte
	if err = tx.QueryRowContext(ctx, `SELECT secret_envelope FROM channel_credentials WHERE channel_id=?`, mapping.ChannelID).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return channeladmin.MirrorProjection{}, channeladmin.ErrCredentialMissing
		}
		return channeladmin.MirrorProjection{}, fmt.Errorf("read mirror credential: %w", err)
	}
	var envelope channeladmin.SecretEnvelope
	if json.Unmarshal(raw, &envelope) != nil || envelope.KEKVersion == "" || len(envelope.Nonce) == 0 || len(envelope.Ciphertext) == 0 {
		return channeladmin.MirrorProjection{}, channeladmin.ErrCredentialMissing
	}
	var sharedID *uint64
	if mapping.NewAPIChannelID == nil {
		var existing uint64
		err = tx.QueryRowContext(ctx, `SELECT newapi_channel_id FROM channel_mappings WHERE channel_id=? AND newapi_channel_id IS NOT NULL ORDER BY updated_at DESC,id ASC LIMIT 1`, mapping.ChannelID).Scan(&existing)
		if err == nil {
			sharedID = &existing
		} else if !errors.Is(err, sql.ErrNoRows) {
			return channeladmin.MirrorProjection{}, fmt.Errorf("resolve mirrored channel id: %w", err)
		}
	}
	return channeladmin.MirrorProjection{Mapping: mapping, Channel: channel, Envelope: envelope, Serving: pricing.Pricing.Serving, Pricing: &pricing, SharedChannelID: sharedID}, nil
}

// ConfirmMirrorSync 仅确认事件对应的当前 desired version；全部映射同步后才推进渠道 synced_version。
func (r *Repository) ConfirmMirrorSync(ctx context.Context, mappingID string, mappingVersion, channelVersion, mirrorChannelID uint64) error {
	if mappingVersion == 0 || channelVersion == 0 || mirrorChannelID == 0 {
		return billing.ErrValidation
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin channel mirror confirmation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = confirmMirrorSyncTx(ctx, tx, mappingID, mappingVersion, channelVersion, mirrorChannelID); err != nil {
		return err
	}
	return tx.Commit()
}

func confirmMirrorSyncTx(ctx context.Context, tx *sql.Tx, mappingID string, mappingVersion, channelVersion, mirrorChannelID uint64) error {
	var err error
	var channelID string
	var currentMappingVersion uint64
	var currentSynced sql.NullInt64
	var currentMirror sql.NullInt64
	// Match writers' Channel -> Mapping order; release all locks before any HTTP.
	if err = tx.QueryRowContext(ctx, `SELECT channel_id FROM channel_mappings WHERE id=?`, mappingID).Scan(&channelID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return billing.ErrNotFound
		}
		return err
	}
	lockedChannelID := channelID
	var currentChannelVersion uint64
	if err = tx.QueryRowContext(ctx, `SELECT desired_version FROM upstream_channels WHERE id=? FOR UPDATE`, channelID).Scan(&currentChannelVersion); err != nil {
		return err
	}
	if currentChannelVersion != channelVersion {
		return billing.ErrVersionConflict
	}
	err = tx.QueryRowContext(ctx, `SELECT channel_id,desired_version,synced_version,newapi_channel_id FROM channel_mappings WHERE id=? FOR UPDATE`, mappingID).Scan(&channelID, &currentMappingVersion, &currentSynced, &currentMirror)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock mirrored mapping: %w", err)
	}
	if channelID == "" || channelID != lockedChannelID || currentMappingVersion != mappingVersion {
		return billing.ErrVersionConflict
	}
	if currentMirror.Valid && uint64(currentMirror.Int64) != mirrorChannelID {
		return billing.ErrVersionConflict
	}
	if !(currentSynced.Valid && uint64(currentSynced.Int64) == mappingVersion && currentMirror.Valid) {
		res, updateErr := tx.ExecContext(ctx, `UPDATE channel_mappings SET newapi_channel_id=?,synced_version=? WHERE id=? AND desired_version=? AND (newapi_channel_id IS NULL OR newapi_channel_id=?)`, mirrorChannelID, mappingVersion, mappingID, mappingVersion, mirrorChannelID)
		if updateErr != nil {
			return fmt.Errorf("confirm mirrored mapping: %w", updateErr)
		}
		if affected, _ := res.RowsAffected(); affected != 1 {
			return billing.ErrVersionConflict
		}
	}
	var pending int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM channel_mappings m WHERE channel_id=? AND (synced_version IS NULL OR synced_version<>desired_version) AND NOT `+imageConfigurationOnlySQL, channelID).Scan(&pending); err != nil {
		return fmt.Errorf("count channel mirror drift: %w", err)
	}
	if pending == 0 {
		res, updateErr := tx.ExecContext(ctx, `UPDATE upstream_channels SET synced_version=? WHERE id=? AND desired_version=?`, channelVersion, channelID, channelVersion)
		if updateErr != nil {
			return fmt.Errorf("confirm upstream channel sync: %w", updateErr)
		}
		if affected, _ := res.RowsAffected(); affected != 1 {
			var synced sql.NullInt64
			if err = tx.QueryRowContext(ctx, `SELECT synced_version FROM upstream_channels WHERE id=? AND desired_version=?`, channelID, channelVersion).Scan(&synced); err != nil || !synced.Valid || uint64(synced.Int64) != channelVersion {
				return billing.ErrVersionConflict
			}
		}
	}
	return nil
}
