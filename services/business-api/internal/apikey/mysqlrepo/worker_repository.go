package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
)

const RecoveryExpiredErrorCode = "NEWAPI_RECOVERY_EXPIRED"

func (r *Repository) GetByID(ctx context.Context, keyID string) (apikey.APIKey, error) {
	if strings.TrimSpace(keyID) == "" {
		return apikey.APIKey{}, apikey.ErrValidation
	}
	return scan(r.db.QueryRowContext(ctx, "SELECT "+columns+" FROM api_keys WHERE id=?", keyID))
}

func (r *Repository) GetProvisionOutboxStatus(ctx context.Context, keyID string) (string, error) {
	if strings.TrimSpace(keyID) == "" {
		return "", apikey.ErrValidation
	}
	var status string
	err := r.db.QueryRowContext(ctx, `SELECT status FROM outbox_events WHERE aggregate_type='api_key' AND aggregate_id=? AND event_type=? ORDER BY created_at DESC,id DESC LIMIT 1`, keyID, apikey.EventProvisionRequested).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", apikey.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read API Key provision outbox status: %w", err)
	}
	return status, nil
}

func (r *Repository) SaveExternalIDForRevocation(ctx context.Context, keyID, operationID, externalID string, at time.Time) error {
	if keyID == "" || operationID == "" || externalID == "" || at.IsZero() {
		return apikey.ErrValidation
	}
	result, err := r.db.ExecContext(ctx, `UPDATE api_keys SET newapi_token_id=?,updated_at=? WHERE id=? AND provision_operation_id=? AND status='revocation_pending' AND (newapi_token_id IS NULL OR newapi_token_id=?)`, externalID, at, keyID, operationID, externalID)
	if err != nil {
		return mapInsertError("save revoked API Key external id", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read revoked API Key external id result: %w", err)
	}
	if affected == 1 {
		return nil
	}
	key, err := r.GetByID(ctx, keyID)
	if err == nil && key.Status == apikey.StatusRevocationPending && key.ProvisionOperationID == operationID && key.NewAPITokenID == externalID {
		return nil
	}
	return apikey.ErrConflict
}

func (r *Repository) MarkRecoveryExpiredWithOutbox(ctx context.Context, keyID, operationID, externalID string, event apikey.OutboxEvent, at time.Time) error {
	if keyID == "" || operationID == "" || externalID == "" || event.APIKeyID != keyID || event.Type != apikey.EventRevokeRequested || event.ContractVersion != apikey.RevokeContractVersion || event.OperationID != "" || at.IsZero() {
		return apikey.ErrValidation
	}
	payload, err := marshalEventPayload(event)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin API Key recovery expiry: %w", err)
	}
	defer tx.Rollback()
	key, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM api_keys WHERE id=? FOR UPDATE", keyID))
	if err != nil {
		return err
	}
	if key.ProvisionOperationID != operationID || key.Status == apikey.StatusRevoked || key.NewAPITokenID != "" && key.NewAPITokenID != externalID {
		return apikey.ErrConflict
	}
	if key.Status != apikey.StatusPending && key.Status != apikey.StatusActive && key.Status != apikey.StatusRevocationPending {
		return apikey.ErrConflict
	}
	_, err = tx.ExecContext(ctx, `UPDATE api_keys SET status='revocation_pending',delivery_status='expired',newapi_token_id=?,last_error_code=?,last_error=?,updated_at=? WHERE id=?`, externalID, RecoveryExpiredErrorCode, "NewAPI recovery window expired", at, keyID)
	if err != nil {
		return mapInsertError("expire API Key recovery", err)
	}
	if _, err := ensureOutboxEvent(ctx, tx, event, payload); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit API Key recovery expiry: %w", err)
	}
	return nil
}

func (r *Repository) MarkDeliveryExpired(ctx context.Context, keyID, operationID, errorCode string, at time.Time) error {
	if keyID == "" || operationID == "" || errorCode == "" || at.IsZero() {
		return apikey.ErrValidation
	}
	result, err := r.db.ExecContext(ctx, `UPDATE api_keys SET delivery_status='expired',last_error_code=?,last_error=?,updated_at=? WHERE id=? AND provision_operation_id=? AND status='active' AND delivery_status='ready'`, errorCode, "API Key delivery recovery unavailable", at, keyID, operationID)
	if err != nil {
		return fmt.Errorf("expire API Key delivery: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read API Key delivery expiry result: %w", err)
	}
	if affected == 1 {
		return nil
	}
	key, err := r.GetByID(ctx, keyID)
	if err == nil && key.ProvisionOperationID == operationID && key.DeliveryStatus == apikey.DeliveryExpired {
		return nil
	}
	return apikey.ErrConflict
}

func (r *Repository) MarkRevoked(ctx context.Context, keyID string, at time.Time) error {
	if keyID == "" || at.IsZero() {
		return apikey.ErrValidation
	}
	result, err := r.db.ExecContext(ctx, `UPDATE api_keys SET status='revoked',delivery_status='expired',revoked_at=?,last_error_code=NULL,last_error=NULL,updated_at=? WHERE id=? AND status='revocation_pending'`, at, at, keyID)
	if err != nil {
		return fmt.Errorf("mark API Key revoked: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read API Key revoke result: %w", err)
	}
	if affected == 1 {
		return nil
	}
	key, err := r.GetByID(ctx, keyID)
	if err == nil && key.Status == apikey.StatusRevoked {
		return nil
	}
	return apikey.ErrConflict
}
