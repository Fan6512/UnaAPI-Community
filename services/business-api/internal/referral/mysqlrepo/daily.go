package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletrepo "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
)

// EligibleBasis 聚合成功消费流水中已经固化的日结基数。
func (r *Repository) EligibleBasis(ctx context.Context, start, end time.Time) ([]referral.DailyBasis, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT users.user_id,COALESCE(SUM(t.rebate_basis_delta),0) FROM (SELECT user_id FROM transactions WHERE rebate_business_date>=? AND rebate_business_date<? UNION SELECT invited_user_id FROM referral_daily_settlements WHERE business_date>=? AND business_date<?) users LEFT JOIN transactions t ON t.user_id=users.user_id AND t.rebate_business_date>=? AND t.rebate_business_date<? GROUP BY users.user_id`, start, end, start, end, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []referral.DailyBasis
	for rows.Next() {
		var uid, raw string
		if err := rows.Scan(&uid, &raw); err != nil {
			return nil, err
		}
		amount, err := parseDecimalAmount(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, referral.DailyBasis{InvitedUserID: uid, Basis: amount})
	}
	return out, rows.Err()
}

func (r *Repository) ListDailySettlements(ctx context.Context, inviterUserID string, limit int, cursor *referral.DailySettlementCursor) ([]referral.DailySettlement, error) {
	query := `SELECT id,business_date,rate_bps_snapshot,CAST(basis_total AS CHAR),CAST(rebate_target AS CHAR),CAST(rebate_applied AS CHAR),status,updated_at FROM referral_daily_settlements WHERE inviter_user_id=?`
	args := []any{inviterUserID}
	if cursor != nil {
		query += ` AND (business_date<? OR (business_date=? AND id<?))`
		args = append(args, string(cursor.BusinessDate), string(cursor.BusinessDate), cursor.ID)
	}
	query += ` ORDER BY business_date DESC,id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list referral daily settlements: %w", err)
	}
	defer rows.Close()
	items := make([]referral.DailySettlement, 0)
	for rows.Next() {
		var item referral.DailySettlement
		var date time.Time
		var basis, target, applied, status string
		if err := rows.Scan(&item.ID, &date, &item.RateBPS, &basis, &target, &applied, &status, &item.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan referral daily settlement: %w", err)
		}
		item.Date = referral.BusinessDateFromTime(date)
		item.Status = referral.DailySettlementStatus(status)
		if item.Basis, err = parseDecimalAmount(basis); err != nil {
			return nil, err
		}
		if item.Target, err = parseDecimalAmount(target); err != nil {
			return nil, err
		}
		if item.Applied, err = parseDecimalAmount(applied); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate referral daily settlements: %w", err)
	}
	return items, nil
}

func (r *Repository) loadDaily(ctx context.Context, date referral.BusinessDate, uid string, lock bool) (referral.DailySettlement, error) {
	return loadDailyFrom(ctx, r.db, date, uid, lock)
}

type dailyQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func loadDailyFrom(ctx context.Context, q dailyQuerier, date referral.BusinessDate, uid string, lock bool) (referral.DailySettlement, error) {
	suffix := ""
	if lock {
		suffix = " FOR UPDATE"
	}
	var v referral.DailySettlement
	var role, rawRate, rawBasis, rawTarget, rawApplied, rawPending, status, lastError, pendingTx string
	var storedDate time.Time
	err := q.QueryRowContext(ctx, "SELECT id,invited_user_id,inviter_user_id,business_date,role_snapshot,rule_version_snapshot,rate_bps_snapshot,basis_total,rebate_target,rebate_applied,pending_delta,status,COALESCE(last_error_code,''),COALESCE(pending_transaction_no,''),updated_at FROM referral_daily_settlements WHERE invited_user_id=? AND business_date=?"+suffix, uid, string(date)).Scan(&v.ID, &v.InvitedUserID, &v.InviterUserID, &storedDate, &role, &v.RuleVersion, &rawRate, &rawBasis, &rawTarget, &rawApplied, &rawPending, &status, &lastError, &pendingTx, &v.UpdatedAt)
	if err != nil {
		return v, err
	}
	_ = storedDate
	v.Date = date
	v.InviterRole = referral.Role(role)
	v.Status = referral.DailySettlementStatus(status)
	v.LastError = lastError
	v.PendingTransactionNo = pendingTx
	if v.RateBPS, err = strconv.Atoi(rawRate); err != nil {
		return v, err
	}
	if v.Basis, err = parseDecimalAmount(rawBasis); err != nil {
		return v, err
	}
	if v.Target, err = parseDecimalAmount(rawTarget); err != nil {
		return v, err
	}
	if v.Applied, err = parseDecimalAmount(rawApplied); err != nil {
		return v, err
	}
	if v.PendingDelta, err = parseDecimalAmount(rawPending); err != nil {
		return v, err
	}
	return v, nil
}

var _ referral.DailyRepository = (*Repository)(nil)

// SettleDailyAtomic serializes the daily fact and its money effect in one database transaction.
func (r *Repository) SettleDailyAtomic(ctx context.Context, date referral.BusinessDate, uid string, at time.Time) error {
	_, end, err := referral.BusinessDateBounds(date)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = ensureDailyTx(ctx, tx, date, uid, end.Add(-time.Nanosecond)); errors.Is(err, referral.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	item, err := loadDailyFrom(ctx, tx, date, uid, true)
	if err != nil {
		return err
	}
	if err = r.lockDailyRecipient(ctx, tx, item); err != nil {
		return err
	}
	if item.Status == referral.DailyManualReview {
		var blocked bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM referral_risk_events WHERE target_type='daily_settlement' AND target_id=? AND status IN ('review_required','held','rejected'))", item.ID).Scan(&blocked); err != nil {
			return err
		}
		if blocked {
			return tx.Commit()
		}
	}
	var raw string
	if err = tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(rebate_basis_delta),0) FROM transactions WHERE user_id=? AND rebate_business_date=?", uid, string(date)).Scan(&raw); err != nil {
		return err
	}
	basis, err := parseDecimalAmount(raw)
	if err != nil {
		return err
	}
	target := referral.RebateAmountFromBasis(basis, item.RateBPS)
	if basis < 0 {
		return r.dailyManualReview(ctx, tx, item, basis, item.Target, item.Applied, referral.DailyErrorNegativeBasis, at)
	}
	if target < item.Applied {
		return r.dailyManualReview(ctx, tx, item, basis, target, item.Applied-target, referral.DailyErrorTargetBelowApplied, at)
	}
	delta := target - item.Applied
	if delta == 0 {
		_, err = tx.ExecContext(ctx, "UPDATE referral_daily_settlements SET basis_total=?,rebate_target=?,pending_delta=0,pending_transaction_no=NULL,status='settled',last_error_code=NULL,next_retry_at=NULL,updated_at=? WHERE id=?", basis.String(), target.String(), at, item.ID)
		if err != nil {
			return err
		}
		if err = r.commitDaily(tx); err != nil {
			verified, verifyErr := r.verifyDailyCommit(date, uid, item, basis, target, item.Applied, referral.DailySettled, "")
			if verifyErr == nil && verified {
				return nil
			}
			if verifyErr != nil {
				return fmt.Errorf("%s: %w", referral.DailyErrorCommitRecoveryMismatch, errors.Join(err, verifyErr))
			}
			return err
		}
		return nil
	}
	// A target identifies an incremental payment; a later target gets a new ID.
	// An uncertain commit is resolved against this exact persisted target.
	no := fmt.Sprintf("referral:credit:%s:%s", item.ID, target.String())
	if item.PendingTransactionNo != "" && item.PendingTransactionNo != no {
		var priorEffects int
		if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE transaction_no=?", item.PendingTransactionNo).Scan(&priorEffects); err != nil {
			return err
		}
		if priorEffects != 0 {
			return r.dailyManualReview(ctx, tx, item, basis, target, item.Applied, referral.DailyErrorCommitRecoveryMismatch, at)
		}
	}
	res, err := tx.ExecContext(ctx, "UPDATE referral_daily_settlements SET status='applying',pending_transaction_no=?,attempt_count=attempt_count+1,updated_at=? WHERE id=?", no, at, item.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("daily claim lost")
	}
	id, err := randomHex(16)
	if err != nil {
		return err
	}
	outbox, err := randomHex(16)
	if err != nil {
		return err
	}
	_, err = walletrepo.New(r.db).ApplyMutationTx(ctx, tx, wallet.Mutation{WriteCommand: wallet.WriteCommand{UserID: item.InviterUserID, TransactionNo: no, Type: wallet.TransactionPromoCredit, Amount: wallet.Amount(delta), FundingSource: wallet.FundingSourceOther}, TransactionID: id, OutboxEventID: outbox, CreatedAt: at})
	if err != nil {
		_ = tx.Rollback()
		return r.markAtomicRetryable(ctx, item, basis, target, no, err, at)
	}
	_, err = tx.ExecContext(ctx, "UPDATE referral_daily_settlements SET basis_total=?,rebate_target=?,rebate_applied=?,pending_delta=0,pending_transaction_no=NULL,status='settled',last_error_code=NULL,next_retry_at=NULL,updated_at=? WHERE id=?", basis.String(), target.String(), target.String(), at, item.ID)
	if err != nil {
		_ = tx.Rollback()
		return r.markAtomicRetryable(ctx, item, basis, target, no, err, at)
	}
	if err = r.commitDaily(tx); err != nil {
		verified, verifyErr := r.verifyAtomicCommit(date, uid, item, no, basis, delta, target)
		if verifyErr == nil && verified {
			return nil
		}
		if verifyErr != nil {
			return fmt.Errorf("%s: %w", referral.DailyErrorCommitRecoveryMismatch, errors.Join(err, verifyErr))
		}
		return r.markAtomicRetryable(context.WithoutCancel(ctx), item, basis, target, no, err, at)
	}
	return nil
}

func (r *Repository) commitDaily(tx *sql.Tx) error {
	if r.commitDailyHook != nil {
		return r.commitDailyHook(tx)
	}
	return tx.Commit()
}

func (r *Repository) markAtomicRetryable(ctx context.Context, item referral.DailySettlement, basis, target referral.Amount, no string, cause error, at time.Time) error {
	// Recreate the first-attempt row after rollback using the original snapshot.
	// A concurrent successful settlement wins; never overwrite newer money state.
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, "INSERT INTO referral_daily_settlements(id,invited_user_id,inviter_user_id,business_date,role_snapshot,destination,rule_version_snapshot,rate_bps_snapshot) VALUES(?,?,?,?,?,'promo',?,?) ON DUPLICATE KEY UPDATE id=id", item.ID, item.InvitedUserID, item.InviterUserID, string(item.Date), item.InviterRole, item.RuleVersion, item.RateBPS)
	if err != nil {
		return err
	}
	current, err := loadDailyFrom(ctx, tx, item.Date, item.InvitedUserID, true)
	if err != nil {
		return err
	}
	if current.Status == referral.DailySettled || current.Status == referral.DailyManualReview || current.Applied != item.Applied {
		return cause
	}
	_, err = tx.ExecContext(ctx, "UPDATE referral_daily_settlements SET basis_total=?,rebate_target=?,pending_delta=?,status='retryable_failed',pending_transaction_no=?,last_error_code=?,attempt_count=attempt_count+1,next_retry_at=?,updated_at=? WHERE id=?", basis.String(), target.String(), (target - current.Applied).String(), no, referral.DailyErrorStorageRetryable, at.Add(time.Minute), at, current.ID)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return cause
}

// Schema 0032 preserves the real recomputation facts for manual review without
// reversing an already published rebate. Open risk events are the recovery obligation.
func (r *Repository) dailyManualReview(ctx context.Context, tx *sql.Tx, item referral.DailySettlement, basis, target, amount referral.Amount, code string, at time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT COALESCE(related_transaction_id,id) FROM transactions WHERE user_id=? AND rebate_business_date=? AND rebate_basis_delta<0`, item.InvitedUserID, string(item.Date))
	if err != nil {
		return err
	}
	var originals []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		originals = append(originals, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(originals) == 0 {
		originals = append(originals, "")
	}
	for _, original := range originals {
		reason, e := json.Marshal(map[string]string{"risk_code": code, "amount": amount.String(), "original_transaction_id": original, "basis_total": basis.String()})
		if e != nil {
			return e
		}
		id, e := randomHex(16)
		if e != nil {
			return e
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO referral_risk_events(id,target_type,target_id,rule_version,reason,status,created_at) VALUES(?,'daily_settlement',?,?,?,'review_required',?) ON DUPLICATE KEY UPDATE status='review_required',resolved_by=NULL,resolved_at=NULL`, id, item.ID, item.RuleVersion, string(reason), at); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE referral_daily_settlements SET basis_total=?,rebate_target=?,pending_delta=0,pending_transaction_no=NULL,status='manual_review',last_error_code=?,next_retry_at=NULL,updated_at=? WHERE id=?`, basis.String(), target.String(), code, at, item.ID)
	if err != nil {
		return err
	}
	if err = r.commitDaily(tx); err != nil {
		verified, verifyErr := r.verifyDailyCommit(item.Date, item.InvitedUserID, item, basis, target, item.Applied, referral.DailyManualReview, code)
		if verifyErr != nil {
			return fmt.Errorf("%s: %w", referral.DailyErrorCommitRecoveryMismatch, errors.Join(err, verifyErr))
		}
		if !verified {
			return err
		}
	}
	return fmt.Errorf("daily manual review: %s", code)
}

func (r *Repository) verifyDailyCommit(date referral.BusinessDate, uid string, item referral.DailySettlement, basis, target, applied referral.Amount, status referral.DailySettlementStatus, code string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var settlementID, invitedID, inviterID, role, ruleVersion, destination, storedStatus, pending, lastError string
	var rate int
	var rawBasis, rawTarget, rawApplied string
	err := r.db.QueryRowContext(ctx, `SELECT id,invited_user_id,inviter_user_id,role_snapshot,rule_version_snapshot,rate_bps_snapshot,destination,status,COALESCE(pending_transaction_no,''),COALESCE(last_error_code,''),CAST(basis_total AS CHAR),CAST(rebate_target AS CHAR),CAST(rebate_applied AS CHAR) FROM referral_daily_settlements WHERE invited_user_id=? AND business_date=?`, uid, string(date)).Scan(&settlementID, &invitedID, &inviterID, &role, &ruleVersion, &rate, &destination, &storedStatus, &pending, &lastError, &rawBasis, &rawTarget, &rawApplied)
	if err != nil {
		return false, err
	}
	persistedBasis, err := parseDecimalAmount(rawBasis)
	if err != nil {
		return false, err
	}
	persistedTarget, err := parseDecimalAmount(rawTarget)
	if err != nil {
		return false, err
	}
	persistedApplied, err := parseDecimalAmount(rawApplied)
	if err != nil {
		return false, err
	}
	if settlementID != item.ID || invitedID != uid || inviterID != item.InviterUserID || role != string(item.InviterRole) || ruleVersion != item.RuleVersion || rate != item.RateBPS || destination != "promo" || storedStatus != string(status) || pending != "" || lastError != code || persistedBasis != basis || persistedTarget != target || persistedApplied != applied {
		return false, nil
	}
	if status == referral.DailyManualReview {
		var risks int
		if err = r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM referral_risk_events WHERE target_type='daily_settlement' AND target_id=? AND status='review_required' AND JSON_UNQUOTE(JSON_EXTRACT(reason,'$.risk_code'))=?`, item.ID, code).Scan(&risks); err != nil {
			return false, err
		}
		if risks == 0 {
			return false, nil
		}
	}
	return true, nil
}

// verifyAtomicCommit 使用独立超时上下文核验本次稳定资金交易、日结和 outbox，
// 避免仅凭累计 applied 推断提交成功。
func (r *Repository) verifyAtomicCommit(date referral.BusinessDate, uid string, item referral.DailySettlement, transactionNo string, basis, delta, target referral.Amount) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var settlementID, invitedID, inviterID, role, ruleVersion, destination, status, pending string
	var rate int
	var rawBasis, rawTarget, rawApplied string
	err := r.db.QueryRowContext(ctx, `SELECT id,invited_user_id,inviter_user_id,role_snapshot,rule_version_snapshot,rate_bps_snapshot,destination,status,COALESCE(pending_transaction_no,''),CAST(basis_total AS CHAR),CAST(rebate_target AS CHAR),CAST(rebate_applied AS CHAR) FROM referral_daily_settlements WHERE invited_user_id=? AND business_date=?`, uid, string(date)).Scan(&settlementID, &invitedID, &inviterID, &role, &ruleVersion, &rate, &destination, &status, &pending, &rawBasis, &rawTarget, &rawApplied)
	if err != nil {
		return false, err
	}
	persistedBasis, err := parseDecimalAmount(rawBasis)
	if err != nil {
		return false, err
	}
	persistedTarget, err := parseDecimalAmount(rawTarget)
	if err != nil {
		return false, err
	}
	persistedApplied, err := parseDecimalAmount(rawApplied)
	if err != nil {
		return false, err
	}
	if settlementID != item.ID || invitedID != uid || inviterID != item.InviterUserID || role != string(item.InviterRole) || ruleVersion != item.RuleVersion || rate != item.RateBPS || destination != "promo" || status != string(referral.DailySettled) || pending != "" || persistedBasis != basis || persistedTarget != target || persistedApplied != target {
		return false, nil
	}
	var transactionID, transactionUser, transactionType, source, rawAmount, rawPromoAfter, walletID string
	err = r.db.QueryRowContext(ctx, `SELECT id,user_id,type,COALESCE(funding_source,''),CAST(amount AS CHAR),CAST(promo_balance_after AS CHAR),wallet_id FROM transactions WHERE transaction_no=?`, transactionNo).Scan(&transactionID, &transactionUser, &transactionType, &source, &rawAmount, &rawPromoAfter, &walletID)
	if err != nil {
		return false, err
	}
	transactionAmount, err := parseDecimalAmount(rawAmount)
	if err != nil {
		return false, err
	}
	promoAfter, err := parseDecimalAmount(rawPromoAfter)
	if err != nil {
		return false, err
	}
	if transactionUser != item.InviterUserID || transactionType != string(wallet.TransactionPromoCredit) || source != string(wallet.FundingSourceOther) || transactionAmount != delta || promoAfter < delta {
		return false, nil
	}
	var outboxCount int
	err = r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox_events WHERE aggregate_type='wallet' AND aggregate_id=? AND event_type='wallet.balance.changed' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.transaction_id'))=?`, walletID, transactionID).Scan(&outboxCount)
	if err != nil {
		return false, err
	}
	return outboxCount == 1, nil
}

// ensureDailyTx creates the unique row inside the same transaction that locks
// and applies the associated money effect.
func ensureDailyTx(ctx context.Context, tx *sql.Tx, date referral.BusinessDate, uid string, snapshotAt time.Time) error {
	var existingID string
	err := tx.QueryRowContext(ctx, "SELECT id FROM referral_daily_settlements WHERE invited_user_id=? AND business_date=? FOR UPDATE", uid, string(date)).Scan(&existingID)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	link, err := scanLink(tx.QueryRowContext(ctx, "SELECT "+linkColumns+" FROM referral_links WHERE invited_user_id=? AND status='active' AND bound_at<=? LIMIT 1 FOR UPDATE", uid, snapshotAt))
	if err != nil {
		return err
	}
	rule, err := scanRule(tx.QueryRowContext(ctx, "SELECT "+ruleColumns+" FROM referral_rules WHERE status='active' AND effective_from<=? ORDER BY effective_from DESC LIMIT 1 FOR UPDATE", snapshotAt))
	if err != nil {
		return err
	}
	snap := referral.DailySnapshot{Link: link, Rule: rule}
	id, err := randomHex(16)
	if err != nil {
		return err
	}
	rate := snap.Rule.UserRebateRateBPS
	destination := "promo"
	if snap.Link.InviterRoleSnapshot == referral.RoleAgent {
		rate = snap.Rule.AgentRebateRateBPS
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO referral_daily_settlements (id,invited_user_id,inviter_user_id,business_date,role_snapshot,destination,rule_version_snapshot,rate_bps_snapshot,basis_total,rebate_target,pending_delta,status) VALUES (?,?,?,?,?,?,?,?,0,0,0,'pending') ON DUPLICATE KEY UPDATE id=id`, id, uid, snap.Link.InviterUserID, string(date), snap.Link.InviterRoleSnapshot, destination, snap.Rule.Version, rate)
	return err
}

func (r *Repository) lockDailyRecipient(ctx context.Context, tx *sql.Tx, item referral.DailySettlement) error {
	var id string
	return tx.QueryRowContext(ctx, "SELECT id FROM wallets WHERE user_id=? FOR UPDATE", item.InviterUserID).Scan(&id)
}
