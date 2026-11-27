package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
)

const channelColumns = `c.id,c.name,c.provider,c.adapter_type,c.base_url,COALESCE(c.region,''),c.settings,c.default_priority,c.default_weight,c.status,c.desired_version,c.synced_version,c.created_by,c.created_at,c.updated_at,
cc.channel_id,cc.secret_kek_version,cc.secret_fingerprint,cc.version,cc.updated_by,cc.created_at,cc.updated_at,
(SELECT COUNT(*) FROM channel_mappings mc WHERE mc.channel_id=c.id),
(SELECT o.status FROM outbox_events o JOIN channel_mappings mo ON mo.id=o.aggregate_id WHERE mo.channel_id=c.id AND o.event_type='billing.channel_mirror.requested' ORDER BY o.created_at DESC,o.id DESC LIMIT 1),
(SELECT o.attempts FROM outbox_events o JOIN channel_mappings mo ON mo.id=o.aggregate_id WHERE mo.channel_id=c.id AND o.event_type='billing.channel_mirror.requested' ORDER BY o.created_at DESC,o.id DESC LIMIT 1),
(SELECT o.created_at FROM outbox_events o JOIN channel_mappings mo ON mo.id=o.aggregate_id WHERE mo.channel_id=c.id AND o.event_type='billing.channel_mirror.requested' ORDER BY o.created_at DESC,o.id DESC LIMIT 1)`

func scanAdminChannel(row rowScanner) (channeladmin.Channel, error) {
	var value channeladmin.Channel
	var settings []byte
	var synced sql.NullInt64
	var createdBy sql.NullString
	var credentialChannel, kek, fingerprint, credentialActor sql.NullString
	var credentialVersion sql.NullInt64
	var credentialCreated, credentialUpdated sql.NullTime
	var outboxStatus sql.NullString
	var outboxAttempts sql.NullInt64
	var outboxAt sql.NullTime
	err := row.Scan(&value.ID, &value.Name, &value.Provider, &value.AdapterType, &value.BaseURL, &value.Region, &settings, &value.DefaultPriority, &value.DefaultWeight, &value.Status, &value.DesiredVersion, &synced, &createdBy, &value.CreatedAt, &value.UpdatedAt,
		&credentialChannel, &kek, &fingerprint, &credentialVersion, &credentialActor, &credentialCreated, &credentialUpdated,
		&value.MappingCount, &outboxStatus, &outboxAttempts, &outboxAt)
	if errors.Is(err, sql.ErrNoRows) {
		return channeladmin.Channel{}, channeladmin.ErrNotFound
	}
	if err != nil {
		return channeladmin.Channel{}, fmt.Errorf("scan admin channel: %w", err)
	}
	value.Settings = append(json.RawMessage(nil), settings...)
	if synced.Valid {
		version := uint64(synced.Int64)
		value.SyncedVersion = &version
	}
	if createdBy.Valid {
		actor := createdBy.String
		value.CreatedBy = &actor
	}
	if credentialChannel.Valid {
		metadata := channeladmin.CredentialMetadata{ChannelID: credentialChannel.String, SecretKEKVersion: kek.String, SecretFingerprint: fingerprint.String, Version: uint64(credentialVersion.Int64), CreatedAt: credentialCreated.Time, UpdatedAt: credentialUpdated.Time}
		if credentialActor.Valid {
			actor := credentialActor.String
			metadata.UpdatedBy = &actor
		}
		value.Credential = &metadata
	}
	if outboxStatus.Valid {
		value.Outbox.Status = outboxStatus.String
		value.Outbox.DeadLettered = outboxStatus.String == "dead_letter"
	}
	if outboxAttempts.Valid {
		value.Outbox.Attempts = int(outboxAttempts.Int64)
	}
	if outboxAt.Valid {
		at := outboxAt.Time
		value.Outbox.LastEventAt = &at
	}
	return value, nil
}

func (r *Repository) ListChannels(ctx context.Context, query channeladmin.ChannelQuery) (channeladmin.ChannelPage, error) {
	where, args := channelWhere(query)
	var total int64
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM upstream_channels c"+where, args...).Scan(&total); err != nil {
		return channeladmin.ChannelPage{}, fmt.Errorf("count admin channels: %w", err)
	}
	listArgs := append(append([]any{}, args...), query.PageSize, (query.Page-1)*query.PageSize)
	rows, err := r.db.QueryContext(ctx, "SELECT "+channelColumns+" FROM upstream_channels c LEFT JOIN channel_credentials cc ON cc.channel_id=c.id"+where+" ORDER BY c.updated_at DESC,c.id ASC LIMIT ? OFFSET ?", listArgs...)
	if err != nil {
		return channeladmin.ChannelPage{}, fmt.Errorf("list admin channels: %w", err)
	}
	defer rows.Close()
	items := make([]channeladmin.Channel, 0)
	for rows.Next() {
		item, scanErr := scanAdminChannel(rows)
		if scanErr != nil {
			return channeladmin.ChannelPage{}, scanErr
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return channeladmin.ChannelPage{}, fmt.Errorf("iterate admin channels: %w", err)
	}
	return channeladmin.ChannelPage{Items: items, Page: query.Page, PageSize: query.PageSize, Total: total}, nil
}

func channelWhere(query channeladmin.ChannelQuery) (string, []any) {
	filters := make([]string, 0, 3)
	args := make([]any, 0, 5)
	if query.Search != "" {
		pattern := "%" + query.Search + "%"
		filters = append(filters, "(c.name LIKE ? OR c.provider LIKE ? OR c.region LIKE ?)")
		args = append(args, pattern, pattern, pattern)
	}
	if query.Status != "" {
		filters = append(filters, "c.status=?")
		args = append(args, query.Status)
	}
	if query.Provider != "" {
		filters = append(filters, "c.provider=?")
		args = append(args, query.Provider)
	}
	if len(filters) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(filters, " AND "), args
}

func (r *Repository) GetChannel(ctx context.Context, id string) (channeladmin.Channel, error) {
	return scanAdminChannel(r.db.QueryRowContext(ctx, "SELECT "+channelColumns+" FROM upstream_channels c LEFT JOIN channel_credentials cc ON cc.channel_id=c.id WHERE c.id=? LIMIT 1", id))
}

func (r *Repository) GetCredentialEnvelope(ctx context.Context, id string) (channeladmin.SecretEnvelope, channeladmin.CredentialMetadata, error) {
	var raw []byte
	var metadata channeladmin.CredentialMetadata
	var actor sql.NullString
	err := r.db.QueryRowContext(ctx, `SELECT secret_envelope,channel_id,secret_kek_version,secret_fingerprint,version,updated_by,created_at,updated_at FROM channel_credentials WHERE channel_id=? LIMIT 1`, id).Scan(&raw, &metadata.ChannelID, &metadata.SecretKEKVersion, &metadata.SecretFingerprint, &metadata.Version, &actor, &metadata.CreatedAt, &metadata.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return channeladmin.SecretEnvelope{}, channeladmin.CredentialMetadata{}, channeladmin.ErrCredentialMissing
	}
	if err != nil {
		return channeladmin.SecretEnvelope{}, channeladmin.CredentialMetadata{}, fmt.Errorf("read channel credential metadata: %w", err)
	}
	if actor.Valid {
		value := actor.String
		metadata.UpdatedBy = &value
	}
	var envelope channeladmin.SecretEnvelope
	if json.Unmarshal(raw, &envelope) != nil || envelope.KEKVersion == "" || len(envelope.Nonce) == 0 || len(envelope.Ciphertext) == 0 {
		return channeladmin.SecretEnvelope{}, channeladmin.CredentialMetadata{}, channeladmin.ErrCredentialMissing
	}
	return envelope, metadata, nil
}

func (r *Repository) ApplyChannelMutation(ctx context.Context, mutation channeladmin.ChannelMutation) (channeladmin.Channel, error) {
	var lockedModels []string
	if mutation.Kind == "update" || mutation.Kind == "credential" {
		rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT model FROM channel_mappings WHERE channel_id=? ORDER BY model`, mutation.Channel.ID)
		if err != nil {
			return channeladmin.Channel{}, err
		}
		for rows.Next() {
			var model string
			if err = rows.Scan(&model); err != nil {
				rows.Close()
				return channeladmin.Channel{}, err
			}
			lockedModels = append(lockedModels, model)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return channeladmin.Channel{}, err
		}
	}
	scope := "channel." + mutation.Kind
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return channeladmin.Channel{}, fmt.Errorf("begin channel mutation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, model := range lockedModels {
		var found string
		if err = tx.QueryRowContext(ctx, `SELECT model FROM model_pricing WHERE model=? FOR UPDATE`, model).Scan(&found); err != nil {
			return channeladmin.Channel{}, err
		}
		if err := requireNoActivePriceSwitchTx(ctx, tx, model); err != nil {
			return channeladmin.Channel{}, err
		}
	}
	receiptID, err := billing.NewID()
	if err != nil {
		return channeladmin.Channel{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO admin_command_receipts(id,actor_user_id,command_scope,idempotency_key,request_hash,resource_type,resource_id,outcome,expires_at,created_at,updated_at) VALUES(?,?,?,?,?,'upstream_channel',?,'processing',?,?,?)`, receiptID, mutation.Actor.UserID, scope, mutation.IdempotencyKey, mutation.RequestHash, mutation.Channel.ID, mutation.At.Add(24*time.Hour), mutation.At, mutation.At)
	if err != nil {
		if isDuplicateKey(err) {
			_ = tx.Rollback()
			return r.replayChannelMutation(ctx, mutation.Actor.UserID, scope, mutation.IdempotencyKey, mutation.RequestHash)
		}
		return channeladmin.Channel{}, fmt.Errorf("insert channel receipt: %w", err)
	}
	var before *channeladmin.Channel
	var adoptionProof legacyRemoteProof
	switch mutation.Kind {
	case "adopt":
		current, adoptErr := r.adoptLegacyChannelTx(ctx, tx, mutation, &adoptionProof)
		if adoptErr != nil {
			return channeladmin.Channel{}, adoptErr
		}
		before = &current
	case "create":
		if mutation.Envelope == nil || mutation.Credential == nil {
			return channeladmin.Channel{}, channeladmin.ErrValidation
		}
		settings := mutation.Channel.Settings
		if len(settings) == 0 {
			settings = json.RawMessage(`{}`)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO upstream_channels(id,name,provider,adapter_type,base_url,region,settings,default_priority,default_weight,status,desired_version,synced_version,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,1,NULL,?,?,?)`, mutation.Channel.ID, mutation.Channel.Name, mutation.Channel.Provider, mutation.Channel.AdapterType, mutation.Channel.BaseURL, nullAdminString(mutation.Channel.Region), settings, mutation.Channel.DefaultPriority, mutation.Channel.DefaultWeight, mutation.Channel.Status, mutation.Actor.UserID, mutation.At, mutation.At)
		if err != nil {
			if isDuplicateKey(err) {
				return channeladmin.Channel{}, channeladmin.ErrValidation
			}
			return channeladmin.Channel{}, fmt.Errorf("insert upstream channel: %w", err)
		}
		// 新建事务提供“从未发送”的唯一可信入口；旧渠道迁移保持隔离。
		if _, err = tx.ExecContext(ctx, `INSERT INTO channel_mirror_state(channel_id,classification) VALUES(?,'ready')`, mutation.Channel.ID); err != nil {
			return channeladmin.Channel{}, err
		}
		raw, _ := json.Marshal(mutation.Envelope)
		_, err = tx.ExecContext(ctx, `INSERT INTO channel_credentials(channel_id,secret_envelope,secret_kek_version,secret_fingerprint,version,updated_by,created_at,updated_at) VALUES(?,?,?,?,1,?,?,?)`, mutation.Channel.ID, raw, mutation.Credential.SecretKEKVersion, mutation.Credential.SecretFingerprint, mutation.Actor.UserID, mutation.At, mutation.At)
		if err != nil {
			return channeladmin.Channel{}, fmt.Errorf("insert channel credential: %w", err)
		}
	case "update":
		current, loadErr := channelByIDTx(ctx, tx, mutation.Channel.ID, true)
		if loadErr != nil {
			return channeladmin.Channel{}, loadErr
		}
		before = &current
		if err = verifyChannelModelsTx(ctx, tx, mutation.Channel.ID, lockedModels); err != nil {
			return channeladmin.Channel{}, err
		}
		if current.DesiredVersion != mutation.ExpectedVersion {
			return channeladmin.Channel{}, channeladmin.ErrVersionConflict
		}
		mappings, loadErr := lockChannelMappingVersions(ctx, tx, mutation.Channel.ID)
		if loadErr != nil {
			return channeladmin.Channel{}, loadErr
		}
		if err = requireWritableChannelTx(ctx, tx, mutation.Channel.ID); err != nil {
			return channeladmin.Channel{}, err
		}
		if current.Provider != mutation.Channel.Provider || current.BaseURL != mutation.Channel.BaseURL || current.AdapterType != mutation.Channel.AdapterType || string(current.Settings) != string(mutation.Channel.Settings) {
			if err = guardImageChannelIdentityTx(ctx, tx, mutation.Channel.ID, lockedModels); err != nil {
				return channeladmin.Channel{}, err
			}
		}
		res, updateErr := tx.ExecContext(ctx, `UPDATE upstream_channels SET name=?,provider=?,adapter_type=?,base_url=?,region=?,settings=?,default_priority=?,default_weight=?,status=?,desired_version=desired_version+1,updated_at=? WHERE id=? AND desired_version=?`, mutation.Channel.Name, mutation.Channel.Provider, mutation.Channel.AdapterType, mutation.Channel.BaseURL, nullAdminString(mutation.Channel.Region), mutation.Channel.Settings, mutation.Channel.DefaultPriority, mutation.Channel.DefaultWeight, mutation.Channel.Status, mutation.At, mutation.Channel.ID, mutation.ExpectedVersion)
		if updateErr != nil {
			return channeladmin.Channel{}, fmt.Errorf("update upstream channel: %w", updateErr)
		}
		if affected, _ := res.RowsAffected(); affected != 1 {
			return channeladmin.Channel{}, channeladmin.ErrVersionConflict
		}
		if err = enqueueBumpedMappings(ctx, tx, mutation.Channel.ID, mutation.Channel.Name, mappings, mutation.At); err != nil {
			return channeladmin.Channel{}, err
		}
	case "credential":
		current, loadErr := channelByIDTx(ctx, tx, mutation.Channel.ID, true)
		if loadErr != nil {
			return channeladmin.Channel{}, loadErr
		}
		before = &current
		if err = verifyChannelModelsTx(ctx, tx, mutation.Channel.ID, lockedModels); err != nil {
			return channeladmin.Channel{}, err
		}
		if mutation.Envelope == nil || mutation.Credential == nil {
			return channeladmin.Channel{}, channeladmin.ErrValidation
		}
		var currentCredential uint64
		if err = tx.QueryRowContext(ctx, `SELECT version FROM channel_credentials WHERE channel_id=? FOR UPDATE`, mutation.Channel.ID).Scan(&currentCredential); errors.Is(err, sql.ErrNoRows) {
			return channeladmin.Channel{}, channeladmin.ErrCredentialMissing
		} else if err != nil {
			return channeladmin.Channel{}, fmt.Errorf("lock channel credential: %w", err)
		}
		if currentCredential != mutation.ExpectedCredentialVersion {
			return channeladmin.Channel{}, channeladmin.ErrVersionConflict
		}
		mappings, loadErr := lockChannelMappingVersions(ctx, tx, mutation.Channel.ID)
		if loadErr != nil {
			return channeladmin.Channel{}, loadErr
		}
		if err = requireWritableChannelTx(ctx, tx, mutation.Channel.ID); err != nil {
			return channeladmin.Channel{}, err
		}
		// 凭据轮换保持同一账号 owner；旧合同和请求事实保留原指纹，不据新密钥重定成本。
		raw, _ := json.Marshal(mutation.Envelope)
		res, updateErr := tx.ExecContext(ctx, `UPDATE channel_credentials SET secret_envelope=?,secret_kek_version=?,secret_fingerprint=?,version=version+1,updated_by=?,updated_at=? WHERE channel_id=? AND version=?`, raw, mutation.Credential.SecretKEKVersion, mutation.Credential.SecretFingerprint, mutation.Actor.UserID, mutation.At, mutation.Channel.ID, mutation.ExpectedCredentialVersion)
		if updateErr != nil {
			return channeladmin.Channel{}, fmt.Errorf("rotate channel credential: %w", updateErr)
		}
		if affected, _ := res.RowsAffected(); affected != 1 {
			return channeladmin.Channel{}, channeladmin.ErrVersionConflict
		}
		if _, err = tx.ExecContext(ctx, `UPDATE upstream_channels SET desired_version=desired_version+1,updated_at=? WHERE id=?`, mutation.At, mutation.Channel.ID); err != nil {
			return channeladmin.Channel{}, fmt.Errorf("bump channel credential version: %w", err)
		}
		if err = enqueueBumpedMappings(ctx, tx, mutation.Channel.ID, current.Name, mappings, mutation.At); err != nil {
			return channeladmin.Channel{}, err
		}
	default:
		return channeladmin.Channel{}, channeladmin.ErrValidation
	}
	result, err := channelByIDTx(ctx, tx, mutation.Channel.ID, false)
	if err != nil {
		return channeladmin.Channel{}, err
	}
	beforeJSON := []byte(`{}`)
	if before != nil {
		beforeJSON, _ = json.Marshal(before)
	}
	afterJSON, _ := json.Marshal(result)
	if mutation.Kind == "adopt" {
		afterJSON, _ = json.Marshal(map[string]any{"channel": result, "legacy_adoption": mutation.Adoption, "previous_channel_version": mutation.ExpectedVersion, "source_schema": r.legacyChannelSchema, "identity_verification": "locked_full_projection_v2", "remote_proof": adoptionProof})
	}
	action := "upstream_channel." + mutation.Kind
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,idempotency_key,outcome,resource_version,before_json,after_json,request_id,ip,created_at) VALUES(?,?,?,?,?,?,?,'succeeded',?,?,?,?,?,?)`, mutation.Actor.UserID, mutation.Actor.Role, action, "upstream_channel", result.ID, mutation.Reason, mutation.IdempotencyKey, result.DesiredVersion, beforeJSON, afterJSON, nullAdminString(mutation.Actor.RequestID), nullAdminString(mutation.Actor.IP), mutation.At)
	if err != nil {
		return channeladmin.Channel{}, fmt.Errorf("insert channel audit: %w", err)
	}
	response, _ := json.Marshal(result)
	if res, completeErr := tx.ExecContext(ctx, `UPDATE admin_command_receipts SET outcome='succeeded',response_json=?,updated_at=? WHERE id=? AND outcome='processing'`, response, mutation.At, receiptID); completeErr != nil {
		return channeladmin.Channel{}, fmt.Errorf("complete channel receipt: %w", completeErr)
	} else if affected, _ := res.RowsAffected(); affected != 1 {
		return channeladmin.Channel{}, errors.New("complete channel receipt failed")
	}
	if err = tx.Commit(); err != nil {
		return channeladmin.Channel{}, fmt.Errorf("commit channel mutation: %w", err)
	}
	return result, nil
}

// 已持有渠道及本操作原有的相关行锁；State 最后锁定，与接管事务保持串行。
func requireWritableChannelTx(ctx context.Context, tx *sql.Tx, channelID string) error {
	var classification string
	if err := tx.QueryRowContext(ctx, `SELECT classification FROM channel_mirror_state WHERE channel_id=? FOR UPDATE`, channelID).Scan(&classification); err != nil {
		return fmt.Errorf("lock channel mirror state: %w", err)
	}
	if classification == "legacy_blocked" {
		return channeladmin.ErrLegacyReadOnly
	}
	if classification != "ready" {
		return fmt.Errorf("unexpected channel mirror classification: %q", classification)
	}
	return nil
}

type mappingVersion struct {
	id      string
	version uint64
	mirror  bool
}

func lockChannelMappingVersions(ctx context.Context, tx *sql.Tx, channelID string) ([]mappingVersion, error) {
	rows, err := tx.QueryContext(ctx, `SELECT m.id,m.desired_version,NOT `+imageConfigurationOnlySQL+` FROM channel_mappings m WHERE m.channel_id=? ORDER BY m.id FOR UPDATE`, channelID)
	if err != nil {
		return nil, fmt.Errorf("lock channel mappings: %w", err)
	}
	defer rows.Close()
	values := []mappingVersion{}
	for rows.Next() {
		var value mappingVersion
		if err = rows.Scan(&value.id, &value.version, &value.mirror); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
func enqueueBumpedMappings(ctx context.Context, tx *sql.Tx, channelID, channelName string, values []mappingVersion, at time.Time) error {
	// Refresh the shared channel label on drafts while preserving their mirror version.
	if _, err := tx.ExecContext(ctx, `UPDATE channel_mappings m SET channel_name=?,desired_version=desired_version+IF(`+imageConfigurationOnlySQL+`,0,1),updated_at=? WHERE m.channel_id=?`, channelName, at, channelID); err != nil {
		return fmt.Errorf("bump channel mappings: %w", err)
	}
	for _, value := range values {
		if !value.mirror {
			continue
		}
		if err := insertChannelMirrorEvent(ctx, tx, value.id, value.version+1, at); err != nil {
			return err
		}
	}
	return nil
}
func channelByIDTx(ctx context.Context, tx *sql.Tx, id string, lock bool) (channeladmin.Channel, error) {
	suffix := ""
	if lock {
		suffix = " FOR UPDATE"
	}
	var value channeladmin.Channel
	var settings []byte
	var synced sql.NullInt64
	var createdBy sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT id,name,provider,adapter_type,base_url,COALESCE(region,''),settings,default_priority,default_weight,status,desired_version,synced_version,created_by,created_at,updated_at FROM upstream_channels WHERE id=?`+suffix, id).Scan(&value.ID, &value.Name, &value.Provider, &value.AdapterType, &value.BaseURL, &value.Region, &settings, &value.DefaultPriority, &value.DefaultWeight, &value.Status, &value.DesiredVersion, &synced, &createdBy, &value.CreatedAt, &value.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return channeladmin.Channel{}, channeladmin.ErrNotFound
	}
	if err != nil {
		return channeladmin.Channel{}, fmt.Errorf("read upstream channel: %w", err)
	}
	value.Settings = append(json.RawMessage(nil), settings...)
	if synced.Valid {
		version := uint64(synced.Int64)
		value.SyncedVersion = &version
	}
	if createdBy.Valid {
		actor := createdBy.String
		value.CreatedBy = &actor
	}
	var meta channeladmin.CredentialMetadata
	var actor sql.NullString
	credErr := tx.QueryRowContext(ctx, `SELECT channel_id,secret_kek_version,secret_fingerprint,version,updated_by,created_at,updated_at FROM channel_credentials WHERE channel_id=?`, id).Scan(&meta.ChannelID, &meta.SecretKEKVersion, &meta.SecretFingerprint, &meta.Version, &actor, &meta.CreatedAt, &meta.UpdatedAt)
	if credErr == nil {
		if actor.Valid {
			v := actor.String
			meta.UpdatedBy = &v
		}
		value.Credential = &meta
	} else if !errors.Is(credErr, sql.ErrNoRows) {
		return channeladmin.Channel{}, credErr
	}
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM channel_mappings WHERE channel_id=?`, id).Scan(&value.MappingCount); err != nil {
		return channeladmin.Channel{}, err
	}
	return value, nil
}

func (r *Repository) replayChannelMutation(ctx context.Context, actor, scope, key, hash string) (channeladmin.Channel, error) {
	var storedHash, outcome string
	var response []byte
	err := r.db.QueryRowContext(ctx, `SELECT request_hash,outcome,response_json FROM admin_command_receipts WHERE actor_user_id=? AND command_scope=? AND idempotency_key=? LIMIT 1`, actor, scope, key).Scan(&storedHash, &outcome, &response)
	if err != nil || storedHash != hash || outcome != "succeeded" || len(response) == 0 {
		return channeladmin.Channel{}, channeladmin.ErrIdempotencyConflict
	}
	var result channeladmin.Channel
	if json.Unmarshal(response, &result) != nil {
		return channeladmin.Channel{}, channeladmin.ErrIdempotencyConflict
	}
	return result, nil
}

func (r *Repository) ListChannelMappings(ctx context.Context, channelID string) ([]channeladmin.MappingView, error) {
	if _, err := r.GetChannel(ctx, channelID); err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, "SELECT "+mappingColumns+" FROM channel_mappings WHERE channel_id=? ORDER BY priority ASC,model ASC", channelID)
	if err != nil {
		return nil, fmt.Errorf("list channel mappings: %w", err)
	}
	defer rows.Close()
	values := []channeladmin.MappingView{}
	for rows.Next() {
		mapping, scanErr := scanMapping(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		view, projectErr := r.projectMapping(ctx, mapping)
		if projectErr != nil {
			return nil, projectErr
		}
		values = append(values, view)
	}
	return values, rows.Err()
}

func (r *Repository) ApplyMappingMutation(ctx context.Context, mutation channeladmin.MappingMutation) (channeladmin.MappingView, error) {
	scope := "channel.mapping.update"
	if mutation.Create {
		scope = "channel.mapping.create"
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	defer func() { _ = tx.Rollback() }()
	receiptID, _ := billing.NewID()
	_, err = tx.ExecContext(ctx, `INSERT INTO admin_command_receipts(id,actor_user_id,command_scope,idempotency_key,request_hash,resource_type,resource_id,outcome,expires_at,created_at,updated_at) VALUES(?,?,?,?,?,'channel_mapping',?,'processing',?,?,?)`, receiptID, mutation.Actor.UserID, scope, mutation.IdempotencyKey, mutation.RequestHash, mutation.Mapping.ID, mutation.At.Add(24*time.Hour), mutation.At, mutation.At)
	if err != nil {
		if isDuplicateKey(err) {
			_ = tx.Rollback()
			return r.replayMappingMutation(ctx, mutation.Actor.UserID, scope, mutation.IdempotencyKey, mutation.RequestHash)
		}
		return channeladmin.MappingView{}, err
	}
	if mutation.Mapping.DeclaresImageCapabilities() && mutation.Mapping.Validate() != nil {
		return channeladmin.MappingView{}, channeladmin.ErrValidation
	}
	// Model -> Channel -> Mapping matches Serving; lock both models on a rename.
	oldModel := mutation.Mapping.Model
	if !mutation.Create {
		if err = tx.QueryRowContext(ctx, `SELECT model FROM channel_mappings WHERE id=?`, mutation.Mapping.ID).Scan(&oldModel); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return channeladmin.MappingView{}, channeladmin.ErrNotFound
			}
			return channeladmin.MappingView{}, err
		}
	}
	models, err := tx.QueryContext(ctx, `SELECT model,revision FROM model_pricing WHERE model IN (?,?) ORDER BY model FOR SHARE`, oldModel, mutation.Mapping.Model)
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	modelFound := false
	var lockedMappingModels []string
	var pricingRevision uint64
	for models.Next() {
		var model string
		var revision uint64
		if err = models.Scan(&model, &revision); err != nil {
			models.Close()
			return channeladmin.MappingView{}, err
		}
		if model == mutation.Mapping.Model {
			modelFound = true
			pricingRevision = revision
		}
		lockedMappingModels = append(lockedMappingModels, model)
	}
	err = models.Err()
	models.Close()
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	if !modelFound {
		return channeladmin.MappingView{}, channeladmin.ErrNotFound
	}
	for _, model := range lockedMappingModels {
		if err := requireNoActivePriceSwitchTx(ctx, tx, model); err != nil {
			return channeladmin.MappingView{}, err
		}
	}
	if mutation.ExpectedPricingRevision != 0 && mutation.ExpectedPricingRevision != pricingRevision {
		return channeladmin.MappingView{}, channeladmin.ErrPricingRevisionConflict
	}
	var writePricing billing.ModelPricing
	if mutation.Create || mutation.RequireOnboardingEvidence {
		// 当前价格已持有共享锁；仅首次写入验证动态状态，已提交 receipt 在上方优先恢复。
		pricing, readErr := scanPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumns+" FROM model_pricing WHERE model=?", mutation.Mapping.Model))
		if readErr != nil {
			return channeladmin.MappingView{}, readErr
		}
		if mutation.RequireOnboardingEvidence {
			if err = validateOnboardingMapping(pricing, mutation); err != nil {
				return channeladmin.MappingView{}, err
			}
		}
		writePricing = pricing
	}
	var channelName string
	if err = tx.QueryRowContext(ctx, `SELECT name FROM upstream_channels WHERE id=? FOR UPDATE`, mutation.Mapping.ChannelID).Scan(&channelName); errors.Is(err, sql.ErrNoRows) {
		return channeladmin.MappingView{}, channeladmin.ErrNotFound
	} else if err != nil {
		return channeladmin.MappingView{}, err
	}
	var before *billing.ChannelMapping
	result := mutation.Mapping
	result.ChannelName = channelName
	if mutation.RequireConsistentRouting {
		excludedID := ""
		if !mutation.Create {
			excludedID = result.ID
		}
		if err = requireConsistentChannelRoutingTx(ctx, tx, result.ChannelID, excludedID, result.Priority, result.Weight); err != nil {
			return channeladmin.MappingView{}, err
		}
	}
	if mutation.Create {
		if result.HasImageAdapterAttestation() ||
			(result.DeclaresImageCapabilities() && (!result.HasPlannedImageContract() || result.Status != billing.MappingDisabled)) {
			return channeladmin.MappingView{}, channeladmin.ErrValidation
		}
		if err = requireWritableChannelTx(ctx, tx, result.ChannelID); err != nil {
			return channeladmin.MappingView{}, err
		}
		if result.DeclaresImageCapabilities() {
			revision, _ := result.ImageEvidencePricingRevision()
			if revision != 0 && revision != pricingRevision {
				return channeladmin.MappingView{}, channeladmin.ErrPricingRevisionConflict
			}
			if writePricing.Serving && result.Status == billing.MappingActive {
				return channeladmin.MappingView{}, channeladmin.ErrValidation
			}
		}
		if err = validateImageMappingWriteTx(ctx, tx, writePricing, result, !result.DeclaresImageCapabilities()); err != nil {
			if errors.Is(err, billing.ErrValidation) {
				return channeladmin.MappingView{}, channeladmin.ErrValidation
			}
			return channeladmin.MappingView{}, err
		}
		err = insertAdminMappingTx(ctx, tx, result, mutation.At)
		if err != nil {
			if isDuplicateKey(err) {
				return channeladmin.MappingView{}, channeladmin.ErrValidation
			}
			return channeladmin.MappingView{}, err
		}
		result.DesiredVersion = 1
		result.CreatedAt = mutation.At
		result.UpdatedAt = mutation.At
	} else {
		current, loadErr := mappingByIDTx(ctx, tx, result.ID, true)
		if loadErr != nil {
			return channeladmin.MappingView{}, loadErr
		}
		if current.ChannelID != result.ChannelID {
			return channeladmin.MappingView{}, channeladmin.ErrNotFound
		}
		if current.Model != oldModel {
			return channeladmin.MappingView{}, channeladmin.ErrVersionConflict
		}
		before = &current
		if current.DesiredVersion != mutation.ExpectedVersion {
			return channeladmin.MappingView{}, channeladmin.ErrVersionConflict
		}
		if err = requireWritableChannelTx(ctx, tx, result.ChannelID); err != nil {
			return channeladmin.MappingView{}, err
		}
		if err := guardImageMappingPatchTx(ctx, tx, current, result, pricingRevision); err != nil {
			if errors.Is(err, billing.ErrValidation) {
				return channeladmin.MappingView{}, channeladmin.ErrValidation
			}
			return channeladmin.MappingView{}, err
		}
		if mutation.RequireOnboardingEvidence && !result.DeclaresImageCapabilities() {
			if err := validateImageMappingTx(ctx, tx, writePricing, result); err != nil {
				return channeladmin.MappingView{}, err
			}
		}
		res, updateErr := tx.ExecContext(ctx, `UPDATE channel_mappings SET model=?,channel_name=?,upstream_model=?,priority=?,weight=?,cost_ratio=?,status=?,verification_evidence=?,desired_version=desired_version+1,updated_at=? WHERE id=? AND desired_version=?`, result.Model, result.ChannelName, result.UpstreamModel, result.Priority, result.Weight, result.CostRatio.String(), string(result.Status), nullableEvidence(result.VerificationEvidence), mutation.At, result.ID, mutation.ExpectedVersion)
		if updateErr != nil {
			return channeladmin.MappingView{}, updateErr
		}
		if affected, _ := res.RowsAffected(); affected != 1 {
			return channeladmin.MappingView{}, channeladmin.ErrVersionConflict
		}
		result.NewAPIChannelID = current.NewAPIChannelID
		result.SyncedVersion = current.SyncedVersion
		result.DesiredVersion = current.DesiredVersion + 1
		result.CreatedAt = current.CreatedAt
		result.UpdatedAt = mutation.At
	}
	// A newly saved disabled declaration has no remote mapping to synchronize.
	outbox := channeladmin.OutboxSummary{}
	if !result.ImageConfigurationOnly() || (before != nil && !before.ImageConfigurationOnly()) {
		if err = insertChannelMirrorEvent(ctx, tx, result.ID, result.DesiredVersion, mutation.At); err != nil {
			return channeladmin.MappingView{}, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE upstream_channels SET synced_version=NULL WHERE id=?`, result.ChannelID); err != nil {
			return channeladmin.MappingView{}, err
		}
		outbox.Status = "pending"
	}
	view := projectMappingValue(result, outbox)
	beforeJSON := []byte(`{}`)
	if before != nil {
		old := projectMappingValue(*before, channeladmin.OutboxSummary{})
		beforeJSON, _ = json.Marshal(old)
	}
	afterJSON, _ := json.Marshal(view)
	if mutation.Create {
		if _, contractErr := billing.ParseFixedImageContract(result.VerificationEvidence); contractErr == nil {
			var publishedAt time.Time
			if err := tx.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(6)`).Scan(&publishedAt); err != nil {
				return channeladmin.MappingView{}, err
			}
			var audit map[string]any
			_ = json.Unmarshal(afterJSON, &audit)
			audit["image_confirmed_at"] = publishedAt
			afterJSON, _ = json.Marshal(audit)
		}
	}
	action := "channel_mapping.update"
	if mutation.Create {
		action = "channel_mapping.create"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,idempotency_key,outcome,resource_version,before_json,after_json,request_id,ip,created_at) VALUES(?,?,?,?,?,?,?,'succeeded',?,?,?,?,?,?)`, mutation.Actor.UserID, mutation.Actor.Role, action, "channel_mapping", result.ID, mutation.Reason, mutation.IdempotencyKey, result.DesiredVersion, beforeJSON, afterJSON, nullAdminString(mutation.Actor.RequestID), nullAdminString(mutation.Actor.IP), mutation.At)
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	response, _ := json.Marshal(view)
	if _, err = tx.ExecContext(ctx, `UPDATE admin_command_receipts SET outcome='succeeded',response_json=?,updated_at=? WHERE id=? AND outcome='processing'`, response, mutation.At, receiptID); err != nil {
		return channeladmin.MappingView{}, err
	}
	if err = tx.Commit(); err != nil {
		return channeladmin.MappingView{}, err
	}
	return view, nil
}

func insertAdminMappingTx(ctx context.Context, tx *sql.Tx, mapping billing.ChannelMapping, at time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO channel_mappings(id,channel_id,model,channel_name,newapi_channel_id,upstream_model,priority,weight,cost_ratio,status,desired_version,synced_version,verification_evidence,created_at,updated_at) VALUES(?,?,?,?,NULL,?,?,?,?,?,1,NULL,?,?,?)`, mapping.ID, mapping.ChannelID, mapping.Model, mapping.ChannelName, mapping.UpstreamModel, mapping.Priority, mapping.Weight, mapping.CostRatio.String(), string(mapping.Status), nullableEvidence(mapping.VerificationEvidence), at, at)
	return err
}

func mappingByIDTx(ctx context.Context, tx *sql.Tx, id string, lock bool) (billing.ChannelMapping, error) {
	suffix := ""
	if lock {
		suffix = " FOR UPDATE"
	}
	return scanMapping(tx.QueryRowContext(ctx, "SELECT "+mappingColumns+" FROM channel_mappings WHERE id=?"+suffix, id))
}
func (r *Repository) projectMapping(ctx context.Context, mapping billing.ChannelMapping) (channeladmin.MappingView, error) {
	var status sql.NullString
	var attempts sql.NullInt64
	var at sql.NullTime
	err := r.db.QueryRowContext(ctx, `SELECT status,attempts,created_at FROM outbox_events WHERE aggregate_type='channel_mapping' AND aggregate_id=? AND event_type='billing.channel_mirror.requested' ORDER BY created_at DESC,id DESC LIMIT 1`, mapping.ID).Scan(&status, &attempts, &at)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return channeladmin.MappingView{}, err
	}
	summary := channeladmin.OutboxSummary{}
	if status.Valid {
		summary.Status = status.String
		summary.Attempts = int(attempts.Int64)
		summary.DeadLettered = status.String == "dead_letter"
	}
	if at.Valid {
		value := at.Time
		summary.LastEventAt = &value
	}
	view := projectMappingValue(mapping, summary)
	if mapping.DeclaresImageCapabilities() {
		var serving bool
		if err := r.db.QueryRowContext(ctx, `SELECT v1_status,serving FROM model_pricing WHERE model=?`, mapping.Model).Scan(&view.ModelState, &serving); err != nil {
			return channeladmin.MappingView{}, err
		}
		view.Serving = &serving
	}
	return view, nil
}
func projectMappingValue(value billing.ChannelMapping, outbox channeladmin.OutboxSummary) channeladmin.MappingView {
	return channeladmin.MappingView{ID: value.ID, ChannelID: value.ChannelID, Model: value.Model, ChannelName: value.ChannelName, NewAPIChannelID: value.NewAPIChannelID, UpstreamModel: value.UpstreamModel, Priority: value.Priority, Weight: value.Weight, CostRatio: value.CostRatio.String(), Status: string(value.Status), DesiredVersion: value.DesiredVersion, SyncedVersion: value.SyncedVersion, VerificationEvidence: value.VerificationEvidence, Outbox: outbox, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt}
}
func (r *Repository) replayMappingMutation(ctx context.Context, actor, scope, key, hash string) (channeladmin.MappingView, error) {
	var storedHash, outcome string
	var response []byte
	err := r.db.QueryRowContext(ctx, `SELECT request_hash,outcome,response_json FROM admin_command_receipts WHERE actor_user_id=? AND command_scope=? AND idempotency_key=? LIMIT 1`, actor, scope, key).Scan(&storedHash, &outcome, &response)
	if err != nil || storedHash != hash || outcome != "succeeded" || json.Unmarshal(response, &channeladmin.MappingView{}) != nil {
		return channeladmin.MappingView{}, channeladmin.ErrIdempotencyConflict
	}
	var result channeladmin.MappingView
	_ = json.Unmarshal(response, &result)
	return result, nil
}
