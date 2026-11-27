package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

// PrepareMirrorOperation 在短事务内持久化网络调用身份；超时不会释放渠道的持久化串行点。
func (r *Repository) PrepareMirrorOperation(ctx context.Context, mappingID string, version uint64, ring secretbox.Keyring) (channelmirror.Operation, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return channelmirror.Operation{}, err
	}
	defer tx.Rollback()
	observed, err := mappingByIDTx(ctx, tx, mappingID, false)
	if err != nil {
		return channelmirror.Operation{}, err
	}
	var model string
	if err = tx.QueryRowContext(ctx, `SELECT model FROM model_pricing WHERE model=? FOR SHARE`, observed.Model).Scan(&model); err != nil {
		return channelmirror.Operation{}, err
	}
	c, err := channelByIDTx(ctx, tx, observed.ChannelID, true)
	if err != nil {
		return channelmirror.Operation{}, err
	}
	m, err := mappingByIDTx(ctx, tx, mappingID, true)
	if err != nil {
		return channelmirror.Operation{}, err
	}
	if m.ChannelID != c.ID || m.Model != observed.Model {
		return channelmirror.Operation{}, billing.ErrVersionConflict
	}
	var classification string
	var remote sql.NullInt64
	var pending sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT classification,remote_channel_id,inflight_operation_id FROM channel_mirror_state WHERE channel_id=? FOR UPDATE`, c.ID).Scan(&classification, &remote, &pending)
	if errors.Is(err, sql.ErrNoRows) {
		return channelmirror.Operation{}, channelmirror.ErrRecoveryBlocked
	}
	if err != nil {
		return channelmirror.Operation{}, err
	}
	if classification != "ready" {
		return channelmirror.Operation{}, channelmirror.ErrRecoveryBlocked
	}
	// 现有调用者仍可显式提供 remote ID；这不是“从未创建”的证据。
	var inconsistent int
	if remote.Valid {
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM channel_mappings WHERE channel_id=? AND newapi_channel_id IS NOT NULL AND newapi_channel_id<>?`, c.ID, remote.Int64).Scan(&inconsistent)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM channel_mappings WHERE channel_id=? AND newapi_channel_id IS NOT NULL`, c.ID).Scan(&inconsistent)
	}
	if err != nil {
		return channelmirror.Operation{}, err
	}
	if inconsistent != 0 {
		return channelmirror.Operation{}, channelmirror.ErrRecoveryBlocked
	}
	// 即使当前事件已过时，也必须先恢复已发出的原操作，不能用最新配置替代。
	if pending.Valid {
		op, err := loadMirrorOperation(ctx, tx, pending.String, c.ID, ring)
		if err != nil {
			return channelmirror.Operation{}, err
		}
		if err = tx.Commit(); err != nil {
			return channelmirror.Operation{}, err
		}
		return op, nil
	}
	if m.DesiredVersion != version {
		return channelmirror.Operation{Complete: true}, tx.Commit()
	}
	var operationID string
	err = tx.QueryRowContext(ctx, `SELECT id FROM channel_mirror_operations WHERE mapping_id=? AND mapping_version=?`, mappingID, version).Scan(&operationID)
	if err == nil {
		// 自身确认必须引用同一操作与真实远端 ID；共享 ID 不参与此判定。
		var proven int
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM channel_mirror_operations o JOIN channel_mappings m ON m.confirmed_mirror_operation_id=o.id WHERE o.id=? AND o.status='applied' AND o.channel_id=? AND o.channel_version=? AND m.id=? AND m.desired_version=o.mapping_version AND m.synced_version=o.mapping_version AND m.newapi_channel_id=o.remote_channel_id AND o.remote_channel_id=?`, operationID, c.ID, c.DesiredVersion, mappingID, remote).Scan(&proven)
		if err != nil {
			return channelmirror.Operation{}, err
		}
		if proven != 1 {
			return channelmirror.Operation{}, channelmirror.ErrRecoveryBlocked
		}
		return channelmirror.Operation{Complete: true}, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return channelmirror.Operation{}, err
	}
	// 历史确认缺少原请求证据时绝不重新发送或猜测完成。
	if m.SyncedVersion != nil && *m.SyncedVersion == version {
		return channelmirror.Operation{}, channelmirror.ErrRecoveryBlocked
	}
	p, err := mirrorProjectionTx(ctx, tx, mappingID)
	if err != nil {
		return channelmirror.Operation{}, err
	}
	command, err := channelmirror.BuildCommand(p, ring)
	if err != nil {
		return channelmirror.Operation{}, err
	}
	if remote.Valid {
		v := uint64(remote.Int64)
		command.ChannelID = &v
	}
	operationID, err = billing.NewID()
	if err != nil {
		return channelmirror.Operation{}, err
	}
	executionSnapshot, err := prepareExecutionSnapshot(ctx, tx, p, &command, operationID)
	if err != nil {
		return channelmirror.Operation{}, err
	}
	fingerprint, err := newapi.ChannelFingerprint(command)
	if err != nil {
		return channelmirror.Operation{}, err
	}
	raw, err := json.Marshal(command)
	if err != nil {
		return channelmirror.Operation{}, err
	}
	defer clear(raw)
	sealed, err := ring.Seal(raw, channelmirror.OperationAAD(c.ID, operationID))
	if err != nil {
		return channelmirror.Operation{}, err
	}
	envelope, err := json.Marshal(sealed)
	if err != nil {
		return channelmirror.Operation{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO channel_mirror_operations(id,channel_id,mapping_id,mapping_version,channel_version,request_fingerprint,request_envelope,execution_snapshot) VALUES(?,?,?,?,?,?,?,?)`, operationID, c.ID, mappingID, version, c.DesiredVersion, fingerprint, envelope, executionSnapshot)
	if err != nil {
		return channelmirror.Operation{}, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE channel_mirror_state SET inflight_operation_id=?,bootstrap_operation_id=IF(remote_channel_id IS NULL,?,bootstrap_operation_id) WHERE channel_id=?`, operationID, operationID, c.ID)
	if err != nil {
		return channelmirror.Operation{}, err
	}
	if err = tx.Commit(); err != nil {
		return channelmirror.Operation{}, err
	}
	return channelmirror.Operation{ID: operationID, ChannelID: c.ID, Command: command}, nil
}

func loadMirrorOperation(ctx context.Context, tx *sql.Tx, id, channelID string, ring secretbox.Keyring) (channelmirror.Operation, error) {
	var raw []byte
	var fingerprint, mappingID, status string
	var mv, cv uint64
	err := tx.QueryRowContext(ctx, `SELECT request_envelope,request_fingerprint,mapping_id,mapping_version,channel_version,status FROM channel_mirror_operations WHERE id=? AND channel_id=?`, id, channelID).Scan(&raw, &fingerprint, &mappingID, &mv, &cv, &status)
	if err != nil {
		return channelmirror.Operation{}, err
	}
	var sealed secretbox.Sealed
	if json.Unmarshal(raw, &sealed) != nil || status != "pending" {
		return channelmirror.Operation{}, channelmirror.ErrRecoveryBlocked
	}
	plaintext, err := ring.Open(sealed, channelmirror.OperationAAD(channelID, id))
	if err != nil {
		return channelmirror.Operation{}, channelmirror.ErrRecoveryBlocked
	}
	defer clear(plaintext)
	var command newapi.ApplyChannelCommand
	if json.Unmarshal(plaintext, &command) != nil {
		return channelmirror.Operation{}, channelmirror.ErrRecoveryBlocked
	}
	actual, err := newapi.ChannelFingerprint(command)
	if err != nil || actual != fingerprint || command.MappingID != mappingID || command.DesiredVersion != mv || command.ChannelDesiredVersion != cv {
		return channelmirror.Operation{}, channelmirror.ErrRecoveryBlocked
	}
	return channelmirror.Operation{ID: id, ChannelID: channelID, Command: command}, nil
}

// ConfirmMirrorOperation 将旧操作远端事实与当前意图确认分开，原子释放串行点。
func (r *Repository) ConfirmMirrorOperation(ctx context.Context, op channelmirror.Operation, remoteID uint64) error {
	if op.ID == "" || op.ChannelID == "" || remoteID == 0 {
		return billing.ErrValidation
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c, err := channelByIDTx(ctx, tx, op.ChannelID, true)
	if err != nil {
		return err
	}
	var pending sql.NullString
	var currentRemote sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT inflight_operation_id,remote_channel_id FROM channel_mirror_state WHERE channel_id=? FOR UPDATE`, op.ChannelID).Scan(&pending, &currentRemote)
	if err != nil {
		return err
	}
	var mappingID, status string
	var mv, cv uint64
	var result sql.NullInt64
	var executionSnapshot []byte
	err = tx.QueryRowContext(ctx, `SELECT mapping_id,mapping_version,channel_version,status,remote_channel_id,execution_snapshot FROM channel_mirror_operations WHERE id=? AND channel_id=? FOR UPDATE`, op.ID, op.ChannelID).Scan(&mappingID, &mv, &cv, &status, &result, &executionSnapshot)
	if err != nil {
		return err
	}
	if status == "applied" {
		if !result.Valid || uint64(result.Int64) != remoteID {
			return billing.ErrVersionConflict
		}
		return tx.Commit()
	}
	if !pending.Valid || pending.String != op.ID || currentRemote.Valid && uint64(currentRemote.Int64) != remoteID || op.Command.ChannelID != nil && *op.Command.ChannelID != remoteID {
		return billing.ErrVersionConflict
	}
	m, err := mappingByIDTx(ctx, tx, mappingID, true)
	if err != nil {
		return err
	}
	if m.ChannelID != op.ChannelID {
		return channelmirror.ErrRecoveryBlocked
	}
	if len(executionSnapshot) > 0 {
		var snapshot billing.MirrorExecutionSnapshot
		if json.Unmarshal(executionSnapshot, &snapshot) != nil || snapshot.Version != 1 || snapshot.MappingID != mappingID || snapshot.MappingVersion != mv {
			return billing.ErrVersionConflict
		}
		if fixed := snapshot.FixedImage; fixed != nil {
			if fixed.ChannelID != 0 && fixed.ChannelID != remoteID {
				return billing.ErrVersionConflict
			}
			if fixed.ChannelID == 0 {
				// 创建渠道前未知物理 ID；仅在首次 exact ACK 入账前补全。
				fixed.ChannelID = remoteID
				executionSnapshot, err = json.Marshal(snapshot)
				if err != nil {
					return err
				}
			}
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE channel_mirror_operations SET status='applied',remote_channel_id=?,confirmed_at=CURRENT_TIMESTAMP(6),execution_snapshot=? WHERE id=?`, remoteID, executionSnapshot, op.ID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE channel_mirror_state SET remote_channel_id=?,inflight_operation_id=NULL WHERE channel_id=?`, remoteID, op.ChannelID)
	if err != nil {
		return err
	}
	if m.DesiredVersion == mv && c.DesiredVersion == cv {
		if err = confirmMirrorSyncTx(ctx, tx, mappingID, mv, cv, remoteID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE channel_mappings SET confirmed_mirror_operation_id=? WHERE id=?`, op.ID, mappingID)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// 一旦远端请求产生，移动 Mapping 必须另有身份迁移合同；禁止悄然失去 owner。
func guardMirrorMappingMove(ctx context.Context, tx *sql.Tx, mappingID, oldChannel, newChannel string) error {
	if oldChannel == newChannel {
		return nil
	}
	// 没有新操作行不等于历史上未发送；不能借移动和清空 ID 绕过隔离。
	var classification string
	err := tx.QueryRowContext(ctx, `SELECT classification FROM channel_mirror_state WHERE channel_id=? FOR UPDATE`, oldChannel).Scan(&classification)
	if errors.Is(err, sql.ErrNoRows) {
		return channelmirror.ErrRecoveryBlocked
	}
	if err != nil {
		return err
	}
	if classification != "ready" {
		return channelmirror.ErrRecoveryBlocked
	}
	var known int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM channel_mappings WHERE id=? AND (newapi_channel_id IS NOT NULL OR synced_version IS NOT NULL OR confirmed_mirror_operation_id IS NOT NULL)`, mappingID).Scan(&known); err != nil {
		return err
	}
	if known != 0 {
		return channelmirror.ErrRecoveryBlocked
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM channel_mirror_operations WHERE mapping_id=?`, mappingID).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return channelmirror.ErrRecoveryBlocked
	}
	return nil
}
