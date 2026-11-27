package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

type Repository struct{ db *sql.DB }

func New(db *sql.DB) *Repository { return &Repository{db: db} }

const columns = "id,user_id,name,provision_operation_id,key_prefix,key_suffix,key_hash_secure,key_hash_lookup,hmac_version,newapi_token_id,newapi_token_name,status,delivery_status,delivery_expires_at,delivery_consumed_at,last_error_code,last_error,last_used_at,revoked_at,created_at,updated_at"

const insertPendingSQL = `INSERT INTO api_keys(id,user_id,name,provision_operation_id,status,delivery_status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`
const insertOutboxSQL = `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,created_at) VALUES(?,'api_key',?,?,?,'pending',0,?,?)`
const markDeliveryReadyAndActiveSQL = `UPDATE api_keys SET key_prefix=?,key_suffix=?,key_hash_secure=?,key_hash_lookup=?,hmac_version=?,newapi_token_id=?,newapi_token_name=?,status='active',delivery_status='ready',delivery_expires_at=?,last_error_code=NULL,last_error=NULL,updated_at=? WHERE id=? AND provision_operation_id=? AND status='pending' AND delivery_status='not_ready'`
const compareAndConsumeDeliverySQL = `UPDATE api_keys SET delivery_status='consumed',delivery_consumed_at=?,updated_at=? WHERE id=? AND user_id=? AND status='active' AND delivery_status='ready' AND delivery_expires_at>?`

func (r *Repository) CreatePendingWithOutbox(ctx context.Context, key apikey.APIKey, event apikey.OutboxEvent) error {
	if err := validatePendingIntent(key, event); err != nil {
		return err
	}
	payload, err := marshalEventPayload(event)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin API Key creation: %w", err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, insertPendingSQL, key.ID, key.UserID, key.Name, key.ProvisionOperationID, key.Status, key.DeliveryStatus, key.CreatedAt, key.UpdatedAt); err != nil {
		return mapInsertError("insert pending API Key", err)
	}
	if _, err = tx.ExecContext(ctx, insertOutboxSQL, event.ID, event.APIKeyID, event.Type, payload, event.CreatedAt, event.CreatedAt); err != nil {
		return mapInsertError("insert API Key outbox event", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit API Key creation: %w", err)
	}
	return nil
}

func (r *Repository) GetByIDAndUserID(ctx context.Context, keyID, userID string) (apikey.APIKey, error) {
	return scan(r.db.QueryRowContext(ctx, "SELECT "+columns+" FROM api_keys WHERE id=? AND user_id=?", keyID, userID))
}

func (r *Repository) GetOperationByIDAndUserID(ctx context.Context, keyID, userID string) (apikey.Operation, error) {
	key, err := r.GetByIDAndUserID(ctx, keyID, userID)
	if err != nil {
		return apikey.Operation{}, err
	}
	operation := apikey.Operation{APIKey: key}
	switch key.Status {
	case apikey.StatusActive:
		operation.OperationStatus = apikey.OperationActive
	case apikey.StatusRevocationPending:
		operation.OperationStatus = apikey.OperationRevocationPending
	case apikey.StatusRevoked:
		operation.OperationStatus = apikey.OperationRevoked
	case apikey.StatusPending:
		var status string
		err := r.db.QueryRowContext(ctx, `SELECT status FROM outbox_events WHERE aggregate_type='api_key' AND aggregate_id=? AND event_type=? ORDER BY created_at DESC,id DESC LIMIT 1`, key.ID, apikey.EventProvisionRequested).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			operation.OperationStatus = apikey.OperationFailed
			return operation, nil
		}
		if err != nil {
			return apikey.Operation{}, fmt.Errorf("read API Key operation: %w", err)
		}
		operation.OperationStatus = projectOperationStatus(status)
	default:
		return apikey.Operation{}, fmt.Errorf("%w: unknown API Key status", apikey.ErrConflict)
	}
	return operation, nil
}

func (r *Repository) MarkDeliveryReadyAndActive(ctx context.Context, activation apikey.Activation) error {
	if activation.APIKeyID == "" || activation.OperationID == "" || activation.KeyPrefix == "" || activation.KeySuffix == "" || activation.KeyHashSecure == "" || activation.KeyHashLookup == "" || activation.HMACVersion == "" || activation.NewAPITokenID == "" || activation.DeliveryExpiresAt.IsZero() || activation.UpdatedAt.IsZero() {
		return apikey.ErrValidation
	}
	result, err := r.db.ExecContext(ctx, markDeliveryReadyAndActiveSQL,
		activation.KeyPrefix, activation.KeySuffix, activation.KeyHashSecure, activation.KeyHashLookup,
		activation.HMACVersion, activation.NewAPITokenID, nullString(activation.NewAPITokenName),
		activation.DeliveryExpiresAt, activation.UpdatedAt, activation.APIKeyID, activation.OperationID,
	)
	if err != nil {
		return mapInsertError("activate API Key delivery", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read API Key activation result: %w", err)
	}
	if affected != 1 {
		return apikey.ErrConflict
	}
	return nil
}

func (r *Repository) CompareAndConsumeDelivery(ctx context.Context, userID, keyID string, at time.Time) (bool, error) {
	if userID == "" || keyID == "" || at.IsZero() {
		return false, apikey.ErrValidation
	}
	result, err := r.db.ExecContext(ctx, compareAndConsumeDeliverySQL, at, at, keyID, userID, at)
	if err != nil {
		return false, fmt.Errorf("consume API Key delivery: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read API Key delivery CAS result: %w", err)
	}
	if affected > 1 {
		return false, errors.New("API Key delivery CAS affected multiple rows")
	}
	return affected == 1, nil
}

func (r *Repository) RequestRevocationWithOutbox(ctx context.Context, userID, keyID string, event apikey.OutboxEvent, at time.Time) (apikey.APIKey, error) {
	if userID == "" || keyID == "" || event.APIKeyID != keyID || event.Type != apikey.EventRevokeRequested || event.ContractVersion != apikey.RevokeContractVersion || event.OperationID != "" || at.IsZero() {
		return apikey.APIKey{}, apikey.ErrValidation
	}
	payload, err := marshalEventPayload(event)
	if err != nil {
		return apikey.APIKey{}, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return apikey.APIKey{}, fmt.Errorf("begin API Key revocation: %w", err)
	}
	defer tx.Rollback()
	key, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM api_keys WHERE id=? AND user_id=? FOR UPDATE", keyID, userID))
	if err != nil {
		return apikey.APIKey{}, err
	}
	if key.Status == apikey.StatusRevoked {
		if err := tx.Commit(); err != nil {
			return apikey.APIKey{}, fmt.Errorf("commit existing API Key revocation: %w", err)
		}
		return key, nil
	}
	if key.Status != apikey.StatusRevocationPending {
		result, err := tx.ExecContext(ctx, `UPDATE api_keys SET status='revocation_pending',delivery_status='expired',last_error_code=NULL,last_error=NULL,updated_at=? WHERE id=? AND user_id=? AND status IN ('pending','active')`, at, keyID, userID)
		if err != nil {
			return apikey.APIKey{}, fmt.Errorf("request API Key revocation: %w", err)
		}
		if err := requireOne(result, apikey.ErrConflict); err != nil {
			return apikey.APIKey{}, err
		}
		key.Status = apikey.StatusRevocationPending
		key.DeliveryStatus = apikey.DeliveryExpired
		key.UpdatedAt = at
	}
	inserted, err := ensureOutboxEvent(ctx, tx, event, payload)
	if err != nil {
		return apikey.APIKey{}, err
	}
	_ = inserted
	if err := tx.Commit(); err != nil {
		return apikey.APIKey{}, fmt.Errorf("commit API Key revocation: %w", err)
	}
	return key, nil
}

func (r *Repository) RequestRecoveryWithOutbox(ctx context.Context, userID, keyID string, event apikey.OutboxEvent, at time.Time) (bool, error) {
	if userID == "" || keyID == "" || event.APIKeyID != keyID || event.Type != apikey.EventRecoveryRequested || event.ContractVersion != apikey.ProvisionContractVersion || event.OperationID == "" || at.IsZero() {
		return false, apikey.ErrValidation
	}
	payload, err := marshalEventPayload(event)
	if err != nil {
		return false, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, fmt.Errorf("begin API Key delivery recovery: %w", err)
	}
	defer tx.Rollback()
	key, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM api_keys WHERE id=? AND user_id=? FOR UPDATE", keyID, userID))
	if err != nil {
		return false, err
	}
	if key.Status != apikey.StatusActive || key.DeliveryStatus != apikey.DeliveryReady || key.DeliveryExpiresAt == nil || !key.DeliveryExpiresAt.After(at) || key.ProvisionOperationID != event.OperationID {
		return false, apikey.ErrConflict
	}
	inserted, err := ensureOutboxEvent(ctx, tx, event, payload)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit API Key delivery recovery: %w", err)
	}
	return inserted, nil
}

func ensureOutboxEvent(ctx context.Context, tx *sql.Tx, event apikey.OutboxEvent, payload []byte) (bool, error) {
	var count int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox_events WHERE aggregate_type='api_key' AND aggregate_id=? AND event_type=? AND status IN ('pending','processing','retry') FOR UPDATE`, event.APIKeyID, event.Type).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("check existing API Key outbox event: %w", err)
	}
	if count > 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, insertOutboxSQL, event.ID, event.APIKeyID, event.Type, payload, event.CreatedAt, event.CreatedAt); err != nil {
		return false, mapInsertError("insert API Key outbox event", err)
	}
	return true, nil
}

func marshalEventPayload(event apikey.OutboxEvent) ([]byte, error) {
	if event.ID == "" || event.APIKeyID == "" || event.CreatedAt.IsZero() {
		return nil, apikey.ErrValidation
	}
	switch event.Type {
	case apikey.EventProvisionRequested, apikey.EventRecoveryRequested:
		if event.ContractVersion != apikey.ProvisionContractVersion || event.OperationID == "" {
			return nil, apikey.ErrValidation
		}
		return json.Marshal(struct {
			ContractVersion string `json:"contract_version"`
			APIKeyID        string `json:"api_key_id"`
			OperationID     string `json:"operation_id"`
		}{event.ContractVersion, event.APIKeyID, event.OperationID})
	case apikey.EventRevokeRequested:
		if event.ContractVersion != apikey.RevokeContractVersion || event.OperationID != "" {
			return nil, apikey.ErrValidation
		}
		return json.Marshal(struct {
			ContractVersion string `json:"contract_version"`
			APIKeyID        string `json:"api_key_id"`
		}{event.ContractVersion, event.APIKeyID})
	default:
		return nil, apikey.ErrValidation
	}
}

func validatePendingIntent(key apikey.APIKey, event apikey.OutboxEvent) error {
	if key.ID == "" || key.UserID == "" || key.Name == "" || key.ProvisionOperationID == "" || key.Status != apikey.StatusPending || key.DeliveryStatus != apikey.DeliveryNotReady || key.CreatedAt.IsZero() || key.UpdatedAt.IsZero() {
		return apikey.ErrValidation
	}
	if key.KeyPrefix != "" || key.KeySuffix != "" || key.KeyHashSecure != "" || key.KeyHashLookup != "" || key.HMACVersion != "" || key.NewAPITokenID != "" || key.DeliveryExpiresAt != nil || key.DeliveryConsumedAt != nil {
		return apikey.ErrValidation
	}
	if event.Type != apikey.EventProvisionRequested || event.APIKeyID != key.ID || event.OperationID != key.ProvisionOperationID {
		return apikey.ErrValidation
	}
	return nil
}

func projectOperationStatus(status string) apikey.OperationStatus {
	switch status {
	case "pending":
		return apikey.OperationPending
	case "processing":
		return apikey.OperationProvisioning
	case "retry":
		return apikey.OperationRetryWait
	case "dead_letter", "completed":
		return apikey.OperationFailed
	default:
		return apikey.OperationFailed
	}
}

func (r *Repository) ListByUser(ctx context.Context, userID string) ([]apikey.APIKey, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT "+columns+" FROM api_keys WHERE user_id=? ORDER BY created_at DESC,id DESC", userID)
	if err != nil {
		return nil, fmt.Errorf("list API Keys: %w", err)
	}
	defer rows.Close()
	out := make([]apikey.APIKey, 0)
	for rows.Next() {
		key, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

// ListGatewaySnapshots 仅返回网关重建必需的不可逆 lookup 元数据。
func (r *Repository) ListGatewaySnapshots(ctx context.Context, afterID string, limit int) ([]apikey.GatewaySnapshot, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id,user_id,key_hash_lookup,hmac_version,status
		FROM api_keys
		WHERE id>? AND status IN ('active','revoked')
		  AND key_hash_lookup IS NOT NULL AND hmac_version IS NOT NULL
		ORDER BY id ASC LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("list gateway API Key snapshots: %w", err)
	}
	defer rows.Close()
	out := make([]apikey.GatewaySnapshot, 0, limit)
	for rows.Next() {
		var snapshot apikey.GatewaySnapshot
		if err := rows.Scan(&snapshot.APIKeyID, &snapshot.UserID, &snapshot.LookupHash, &snapshot.HMACVersion, &snapshot.Status); err != nil {
			return nil, fmt.Errorf("scan gateway API Key snapshot: %w", err)
		}
		out = append(out, snapshot)
	}
	return out, rows.Err()
}

type scanner interface{ Scan(...any) error }

func scan(row scanner) (apikey.APIKey, error) {
	var key apikey.APIKey
	var operationID, prefix, suffix, secureHash, lookupHash, hmacVersion sql.NullString
	var tokenID, tokenName, lastErrorCode, lastError sql.NullString
	if err := row.Scan(
		&key.ID, &key.UserID, &key.Name, &operationID, &prefix, &suffix, &secureHash, &lookupHash,
		&hmacVersion, &tokenID, &tokenName, &key.Status, &key.DeliveryStatus, &key.DeliveryExpiresAt,
		&key.DeliveryConsumedAt, &lastErrorCode, &lastError, &key.LastUsedAt, &key.RevokedAt,
		&key.CreatedAt, &key.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apikey.APIKey{}, apikey.ErrNotFound
		}
		return apikey.APIKey{}, fmt.Errorf("scan API Key: %w", err)
	}
	key.ProvisionOperationID = operationID.String
	key.KeyPrefix = prefix.String
	key.KeySuffix = suffix.String
	key.KeyHashSecure = secureHash.String
	key.KeyHashLookup = lookupHash.String
	key.HMACVersion = hmacVersion.String
	key.NewAPITokenID = tokenID.String
	key.NewAPITokenName = tokenName.String
	key.LastErrorCode = lastErrorCode.String
	key.LastError = lastError.String
	return key, nil
}

func mapInsertError(action string, err error) error {
	var mysqlErr *mysqlDriver.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
		return apikey.ErrConflict
	}
	return fmt.Errorf("%s: %w", action, err)
}

func requireOne(result sql.Result, empty error) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return empty
	}
	return nil
}

func nullString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}
