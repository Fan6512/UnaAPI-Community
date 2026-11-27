package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/reconciliation"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

func (r *Repository) LocalFindings(ctx context.Context, staleBefore time.Time, limit int) ([]reconciliation.Finding, error) {
	if limit < 1 || limit > 10000 {
		return nil, billing.ErrValidation
	}
	findings := make([]reconciliation.Finding, 0)
	rows, err := r.db.QueryContext(ctx, `SELECT rl.id,rl.newapi_log_id,rl.is_billed,CAST(rl.cost AS CHAR),rl.created_at,t.transaction_no,t.type,t.related_log_id,CAST(t.amount AS CHAR),rl.user_id,t.user_id FROM request_logs rl LEFT JOIN image_api_reservations iar ON iar.fork_request_id=JSON_UNQUOTE(JSON_EXTRACT(rl.image_billing_snapshot,'$.request_id')) AND iar.token_id=rl.newapi_token_id AND iar.user_id=rl.user_id AND iar.api_key_id=rl.api_key_id LEFT JOIN transactions t ON t.transaction_no=IF(iar.request_id IS NULL,CONCAT('bill:',rl.newapi_log_id),CONCAT('image-resolve:',iar.request_id)) AND (iar.request_id IS NULL OR t.type='consume') ORDER BY rl.created_at DESC,rl.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("reconcile request wallet facts: %w", err)
	}
	for rows.Next() {
		var id, logID, costText, userID string
		var billed bool
		var createdAt time.Time
		var transactionNo, transactionType, relatedLogID, amountText, walletUserID sql.NullString
		if err := rows.Scan(&id, &logID, &billed, &costText, &createdAt, &transactionNo, &transactionType, &relatedLogID, &amountText, &userID, &walletUserID); err != nil {
			rows.Close()
			return nil, err
		}
		cost, parseErr := billing.ParsePrice(costText, billing.MaxCost)
		if parseErr != nil {
			findings = append(findings, finding("request_cost_invalid", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID}))
			continue
		}
		expected, amountErr := billing.CostToWalletAmount(cost)
		if amountErr != nil {
			findings = append(findings, finding("request_cost_unsettleable", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID}))
			continue
		}
		if err := billing.ValidateSettlementTransactionNo(logID); err != nil {
			findings = append(findings, finding("settlement_key_out_of_bounds", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID}))
		}
		if billed && expected > 0 && !transactionNo.Valid {
			findings = append(findings, finding("billed_without_wallet_transaction", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID}))
		}
		if !billed && transactionNo.Valid {
			findings = append(findings, finding("wallet_transaction_without_billed_flag", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID}))
		}
		if !billed && expected > 0 && !transactionNo.Valid && createdAt.UTC().Before(staleBefore.UTC()) {
			findings = append(findings, finding("unbilled_request_stalled", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID, "created_at": createdAt.UTC().Format(time.RFC3339)}))
		}
		if expected == 0 && transactionNo.Valid {
			findings = append(findings, finding("zero_cost_has_wallet_transaction", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID}))
		}
		if transactionNo.Valid {
			// 金额和关联日志一致仍不足以证明扣对账户，必须核对消费与钱包属主。
			if !walletUserID.Valid || walletUserID.String != userID {
				findings = append(findings, finding("wallet_user_mismatch", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID, "request_user_id": userID, "wallet_user_id": walletUserID.String}))
			}
			if !transactionType.Valid || transactionType.String != string(wallet.TransactionConsume) {
				findings = append(findings, finding("wallet_transaction_type_mismatch", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID}))
			}
			if !relatedLogID.Valid || relatedLogID.String != id {
				findings = append(findings, finding("wallet_related_log_mismatch", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID}))
			}
			actual, err := wallet.ParseAmount(amountText.String)
			expectedLedgerAmount := -expected
			if !amountText.Valid || err != nil || actual != expectedLedgerAmount {
				findings = append(findings, finding("wallet_amount_mismatch", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID, "expected": expectedLedgerAmount.String()}))
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	reservationRows, err := r.db.QueryContext(ctx, `SELECT iar.request_id,iar.user_id,iar.state,COALESCE(iar.freeze_id,''),CAST(iar.sale_amount AS CHAR),f.id,f.type,f.user_id,CAST(f.amount AS CHAR),t.transaction_no,t.type,t.user_id,t.related_transaction_id,CAST(t.amount AS CHAR) FROM image_api_reservations iar LEFT JOIN transactions f ON f.id=iar.freeze_id LEFT JOIN transactions t ON t.transaction_no=CONCAT('image-resolve:',iar.request_id) WHERE iar.state IN ('charged','released') OR t.id IS NOT NULL LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("reconcile image reservations: %w", err)
	}
	for reservationRows.Next() {
		var id, userID, state, freezeID, saleText string
		var freezeRowID, freezeType, freezeUser, freezeAmount sql.NullString
		var resolveNo, resolveType, resolveUser, relatedFreeze, resolveAmount sql.NullString
		if err := reservationRows.Scan(&id, &userID, &state, &freezeID, &saleText, &freezeRowID, &freezeType, &freezeUser, &freezeAmount, &resolveNo, &resolveType, &resolveUser, &relatedFreeze, &resolveAmount); err != nil {
			reservationRows.Close()
			return nil, err
		}
		sale, saleErr := wallet.ParseAmount(saleText)
		if saleErr != nil || sale <= 0 {
			findings = append(findings, finding("image_reservation_sale_invalid", reconciliation.SeverityCritical, id, map[string]any{"state": state}))
			continue
		}
		freezeAmountValue, freezeErr := wallet.ParseAmount(freezeAmount.String)
		if freezeID == "" || !freezeRowID.Valid || freezeRowID.String != freezeID || !freezeType.Valid || freezeType.String != string(wallet.TransactionFreeze) || !freezeUser.Valid || freezeUser.String != userID || !freezeAmount.Valid || freezeErr != nil || freezeAmountValue != -sale {
			findings = append(findings, finding("image_reservation_freeze_mismatch", reconciliation.SeverityCritical, id, map[string]any{"state": state}))
		}
		if !resolveNo.Valid {
			if state == "charged" || state == "released" {
				findings = append(findings, finding("image_reservation_terminal_without_wallet_transaction", reconciliation.SeverityCritical, id, map[string]any{"state": state}))
			}
			continue
		}
		wantType, wantAmount := string(wallet.TransactionConsume), -sale
		if state == "released" {
			wantType, wantAmount = string(wallet.TransactionUnfreeze), sale
		} else if state != "charged" {
			findings = append(findings, finding("image_reservation_nonterminal_wallet_transaction", reconciliation.SeverityCritical, id, map[string]any{"state": state, "transaction_no": resolveNo.String}))
			continue
		}
		actual, amountErr := wallet.ParseAmount(resolveAmount.String)
		if !resolveType.Valid || resolveType.String != wantType || !resolveUser.Valid || resolveUser.String != userID || !relatedFreeze.Valid || relatedFreeze.String != freezeID || !resolveAmount.Valid || amountErr != nil || actual != wantAmount {
			findings = append(findings, finding("image_reservation_wallet_transaction_mismatch", reconciliation.SeverityCritical, id, map[string]any{"state": state, "transaction_no": resolveNo.String}))
		}
	}
	if err := reservationRows.Err(); err != nil {
		reservationRows.Close()
		return nil, err
	}
	if err := reservationRows.Close(); err != nil {
		return nil, err
	}

	orphanRows, err := r.db.QueryContext(ctx, `SELECT t.transaction_no,t.user_id,t.type FROM transactions t LEFT JOIN image_api_reservations iar ON iar.request_id=SUBSTRING(t.transaction_no,15) WHERE t.transaction_no LIKE 'image-resolve:%' AND iar.request_id IS NULL LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("reconcile orphan image transactions: %w", err)
	}
	for orphanRows.Next() {
		var transactionNo, userID, transactionType string
		if err := orphanRows.Scan(&transactionNo, &userID, &transactionType); err != nil {
			orphanRows.Close()
			return nil, err
		}
		findings = append(findings, finding("orphan_image_reservation_wallet_transaction", reconciliation.SeverityCritical, transactionNo, map[string]any{"user_id": userID, "type": transactionType}))
	}
	if err := orphanRows.Err(); err != nil {
		orphanRows.Close()
		return nil, err
	}
	if err := orphanRows.Close(); err != nil {
		return nil, err
	}

	doubleRows, err := r.db.QueryContext(ctx, `SELECT rl.id,rl.newapi_log_id,iar.request_id FROM request_logs rl JOIN image_api_reservations iar ON iar.fork_request_id=JSON_UNQUOTE(JSON_EXTRACT(rl.image_billing_snapshot,'$.request_id')) AND iar.token_id=rl.newapi_token_id AND iar.user_id=rl.user_id AND iar.api_key_id=rl.api_key_id JOIN transactions reserved_tx ON reserved_tx.transaction_no=CONCAT('image-resolve:',iar.request_id) AND reserved_tx.user_id=rl.user_id AND reserved_tx.type='consume' JOIN transactions legacy_tx ON legacy_tx.transaction_no=CONCAT('bill:',rl.newapi_log_id) AND legacy_tx.type='consume' LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("reconcile duplicate image settlements: %w", err)
	}
	for doubleRows.Next() {
		var id, logID, reservationID string
		if err := doubleRows.Scan(&id, &logID, &reservationID); err != nil {
			doubleRows.Close()
			return nil, err
		}
		findings = append(findings, finding("duplicate_reserved_image_wallet_charge", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID, "reservation_id": reservationID}))
	}
	if err := doubleRows.Err(); err != nil {
		doubleRows.Close()
		return nil, err
	}
	if err := doubleRows.Close(); err != nil {
		return nil, err
	}

	holdRows, err := r.db.QueryContext(ctx, `SELECT h.id,h.newapi_log_id FROM billing_ingest_hold h JOIN transactions t ON t.transaction_no=CONCAT('bill:',h.newapi_log_id) WHERE h.resolved_at IS NULL LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("reconcile held wallet facts: %w", err)
	}
	for holdRows.Next() {
		var id, logID string
		if err := holdRows.Scan(&id, &logID); err != nil {
			holdRows.Close()
			return nil, err
		}
		findings = append(findings, finding("hold_has_wallet_transaction", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID}))
	}
	if err := holdRows.Err(); err != nil {
		holdRows.Close()
		return nil, err
	}
	if err := holdRows.Close(); err != nil {
		return nil, err
	}

	marginRows, err := r.db.QueryContext(ctx, `SELECT id,newapi_log_id FROM request_logs WHERE upstream_cost IS NOT NULL AND (gross_margin IS NULL OR ABS(gross_margin-(cost-upstream_cost))>0.000001) ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("reconcile billing margins: %w", err)
	}
	for marginRows.Next() {
		var id, logID string
		if err := marginRows.Scan(&id, &logID); err != nil {
			marginRows.Close()
			return nil, err
		}
		findings = append(findings, finding("gross_margin_mismatch", reconciliation.SeverityCritical, id, map[string]any{"newapi_log_id": logID}))
	}
	if err := marginRows.Err(); err != nil {
		marginRows.Close()
		return nil, err
	}
	if err := marginRows.Close(); err != nil {
		return nil, err
	}

	driftRows, err := r.db.QueryContext(ctx, `SELECT id,model,desired_version,synced_version FROM channel_mappings WHERE synced_version IS NULL OR synced_version<>desired_version ORDER BY updated_at ASC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("reconcile channel mirror drift: %w", err)
	}
	for driftRows.Next() {
		var id, model string
		var desired uint64
		var synced sql.NullInt64
		if err := driftRows.Scan(&id, &model, &desired, &synced); err != nil {
			driftRows.Close()
			return nil, err
		}
		findings = append(findings, finding("channel_mirror_drift", reconciliation.SeverityWarning, id, map[string]any{"model": model, "desired_version": desired, "synced": synced.Valid}))
	}
	if err := driftRows.Err(); err != nil {
		driftRows.Close()
		return nil, err
	}
	if err := driftRows.Close(); err != nil {
		return nil, err
	}

	servingDriftRows, err := r.db.QueryContext(ctx, `SELECT m.model,cm.id,TIMESTAMPDIFF(SECOND,cm.updated_at,UTC_TIMESTAMP()) FROM model_pricing m JOIN channel_mappings cm ON cm.model=m.model WHERE m.serving=0 AND cm.status='active' AND (cm.synced_version IS NULL OR cm.synced_version<>cm.desired_version) AND TIMESTAMPDIFF(SECOND,cm.updated_at,UTC_TIMESTAMP())>=60 ORDER BY cm.updated_at ASC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("reconcile serving mirror drift: %w", err)
	}
	for servingDriftRows.Next() {
		var model, id string
		var age int64
		if err := servingDriftRows.Scan(&model, &id, &age); err != nil {
			servingDriftRows.Close()
			return nil, err
		}
		findings = append(findings, finding(reconciliation.FindingServingMirrorDrift, reconciliation.SeverityCritical, id, map[string]any{"model": model, "age_seconds": age, "threshold_seconds": 60}))
	}
	if err := servingDriftRows.Err(); err != nil {
		servingDriftRows.Close()
		return nil, err
	}
	if err := servingDriftRows.Close(); err != nil {
		return nil, err
	}

	var updatedAt time.Time
	err = r.db.QueryRowContext(ctx, `SELECT updated_at FROM billing_ingest_state WHERE source=? LIMIT 1`, "newapi").Scan(&updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		findings = append(findings, finding("ingest_state_missing", reconciliation.SeverityCritical, "newapi", map[string]any{"source": "newapi"}))
	} else if err != nil {
		return nil, fmt.Errorf("reconcile ingest state: %w", err)
	} else if updatedAt.UTC().Before(staleBefore.UTC()) {
		findings = append(findings, finding("ingest_watermark_stalled", reconciliation.SeverityCritical, "newapi", map[string]any{"updated_at": updatedAt.UTC().Format(time.RFC3339)}))
	}
	staleRows, err := r.db.QueryContext(ctx, `SELECT request_id,user_id,state,COALESCE(freeze_id,''),COALESCE(fork_request_id,''),updated_at FROM image_api_reservations WHERE state IN ('reserved','hold') AND updated_at < ? ORDER BY updated_at,request_id LIMIT ?`, staleBefore.UTC(), limit)
	if err != nil {
		return nil, fmt.Errorf("reconcile stale image reservations: %w", err)
	}
	defer staleRows.Close()
	for staleRows.Next() {
		var id, userID, state, freezeID, forkID string
		var updatedAt time.Time
		if err := staleRows.Scan(&id, &userID, &state, &freezeID, &forkID, &updatedAt); err != nil {
			return nil, err
		}
		findings = append(findings, finding("image_reservation_stalled", reconciliation.SeverityWarning, id,
			map[string]any{"user_id": userID, "state": state, "freeze_id": freezeID, "fork_request_id": forkID, "updated_at": updatedAt.UTC().Format(time.RFC3339)}))
	}
	return findings, staleRows.Err()
}

func (r *Repository) ClassifySourceIDs(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	if len(ids) > 1000 {
		return nil, billing.ErrValidation
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for index, id := range ids {
		args[index] = id
	}
	rows, err := r.db.QueryContext(ctx, `SELECT newapi_log_id FROM request_logs WHERE newapi_log_id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("classify accepted source ids: %w", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		out[id] = "accepted"
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	// 已解决或已死信的 hold 仅作为审计证据，不能再次参与活动状态分类。
	rows, err = r.db.QueryContext(ctx, `SELECT newapi_log_id FROM billing_ingest_hold WHERE resolved_at IS NULL AND dead_lettered_at IS NULL AND newapi_log_id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("classify held source ids: %w", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		if out[id] == "accepted" {
			out[id] = "conflict"
		} else {
			out[id] = "held"
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return out, nil
}

func finding(code string, severity reconciliation.Severity, resourceID string, detail map[string]any) reconciliation.Finding {
	return reconciliation.Finding{Code: code, Severity: severity, ResourceID: resourceID, Detail: detail}
}
