package mysqlrepo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

type Repository struct {
	db              *sql.DB
	commitDailyHook func(*sql.Tx) error
}

func New(db *sql.DB) *Repository {
	return &Repository{db: db}
}

const profileColumns = "user_id, referral_code, role, agent_status, agent_marked_by, agent_marked_at, agent_paused_reason, created_at, updated_at"
const linkColumns = "id, invited_user_id, inviter_user_id, inviter_role_snapshot, referral_code_snapshot, source, status, bound_at, voided_by, voided_at, void_reason, updated_at"
const ruleColumns = "id, version, user_rebate_rate_bps, agent_rebate_rate_bps, promo_max_discount_bps, withdraw_min_amount, default_payout_method, settlement_delay_days, daily_withdraw_count_limit, daily_withdraw_amount_limit, manual_review_threshold, status, effective_from, created_at, updated_at"
const commissionAccountColumns = "user_id, pending_amount, available_amount, frozen_amount, paid_amount, reversed_amount, version, updated_at"
const commissionLedgerColumns = "id, user_id, type, bucket, amount, pending_after, available_after, frozen_after, paid_after, related_request_id, transaction_no, created_at"
const withdrawalColumns = "id, user_id, amount, fee_amount, net_amount, payout_method, payee_display_name, payee_account_masked, payee_encrypted_ref, status, rule_version_snapshot, min_amount_snapshot, review_by, review_at, review_reason, paid_by, paid_at, payment_proof_summary, second_confirmation_required, second_confirmation_by, second_confirmation_at, created_at, updated_at"

func (r *Repository) EnsureProfile(ctx context.Context, profile referral.Profile) (referral.Profile, error) {
	if profile.UserID == "" || profile.ReferralCode == "" {
		return referral.Profile{}, referral.ErrInvalidArgument
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return referral.Profile{}, fmt.Errorf("begin referral profile transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanProfile(tx.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM referral_profiles WHERE user_id = ? LIMIT 1 FOR UPDATE", profile.UserID))
	if err == nil {
		if err := tx.Commit(); err != nil {
			return referral.Profile{}, fmt.Errorf("commit existing referral profile: %w", err)
		}
		return existing, nil
	}
	if !errors.Is(err, referral.ErrNotFound) {
		return referral.Profile{}, err
	}

	if profile.Role == "" {
		profile.Role = referral.RoleUser
	}
	if profile.AgentStatus == "" {
		profile.AgentStatus = referral.AgentStatusNone
	}
	if profile.CreatedAt.IsZero() {
		profile.CreatedAt = time.Now().UTC()
	}
	if profile.UpdatedAt.IsZero() {
		profile.UpdatedAt = profile.CreatedAt
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO referral_profiles (user_id, referral_code, role, agent_status, agent_marked_by, agent_marked_at, agent_paused_reason, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		profile.UserID, profile.ReferralCode, profile.Role, profile.AgentStatus, profile.AgentMarkedBy, profile.AgentMarkedAt, profile.AgentPausedReason, profile.CreatedAt, profile.UpdatedAt)
	if err != nil {
		if isDuplicateProfileUser(err) {
			existing, selectErr := scanProfile(tx.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM referral_profiles WHERE user_id = ? LIMIT 1", profile.UserID))
			if selectErr != nil {
				return referral.Profile{}, fmt.Errorf("load existing referral profile: %w", selectErr)
			}
			if err := tx.Commit(); err != nil {
				return referral.Profile{}, fmt.Errorf("commit referral profile replay: %w", err)
			}
			return existing, nil
		}
		if isDuplicateProfileCode(err) {
			return referral.Profile{}, referral.ErrReferralCodeExists
		}
		return referral.Profile{}, fmt.Errorf("insert referral profile: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return referral.Profile{}, fmt.Errorf("commit referral profile: %w", err)
	}
	return profile, nil
}

func (r *Repository) ProfileByUserID(ctx context.Context, userID string) (referral.Profile, error) {
	return scanProfile(r.db.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM referral_profiles WHERE user_id = ? LIMIT 1", userID))
}

func (r *Repository) ProfileByCode(ctx context.Context, referralCode string) (referral.Profile, error) {
	return scanProfile(r.db.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM referral_profiles WHERE referral_code = ? LIMIT 1", referralCode))
}

func (r *Repository) BindLink(ctx context.Context, link referral.Link) (referral.Link, error) {
	if link.InvitedUserID == "" || link.InviterUserID == "" || link.ReferralCodeSnapshot == "" {
		return referral.Link{}, referral.ErrInvalidArgument
	}
	if link.InvitedUserID == link.InviterUserID {
		return referral.Link{}, referral.ErrSelfInvite
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return referral.Link{}, fmt.Errorf("begin referral link transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanLink(tx.QueryRowContext(ctx, "SELECT "+linkColumns+" FROM referral_links WHERE invited_user_id = ? LIMIT 1 FOR UPDATE", link.InvitedUserID))
	if err == nil {
		if err := tx.Commit(); err != nil {
			return referral.Link{}, fmt.Errorf("commit existing referral link: %w", err)
		}
		return existing, referral.ErrAlreadyBound
	}
	if !errors.Is(err, referral.ErrNotFound) {
		return referral.Link{}, err
	}

	if link.Status == "" {
		link.Status = referral.LinkStatusActive
	}
	if link.Source == "" {
		link.Source = referral.LinkSourceRegister
	}
	if link.BoundAt.IsZero() {
		link.BoundAt = time.Now().UTC()
	}
	if link.UpdatedAt.IsZero() {
		link.UpdatedAt = link.BoundAt
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO referral_links (id, invited_user_id, inviter_user_id, inviter_role_snapshot, referral_code_snapshot, source, status, bound_at, voided_by, voided_at, void_reason, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		link.ID, link.InvitedUserID, link.InviterUserID, link.InviterRoleSnapshot, link.ReferralCodeSnapshot, link.Source, link.Status, link.BoundAt, link.VoidedBy, link.VoidedAt, link.VoidReason, link.UpdatedAt)
	if err != nil {
		if isDuplicateLinkInvited(err) {
			return referral.Link{}, referral.ErrAlreadyBound
		}
		return referral.Link{}, fmt.Errorf("insert referral link: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return referral.Link{}, fmt.Errorf("commit referral link: %w", err)
	}
	return link, nil
}

func (r *Repository) LinkByInvitedUser(ctx context.Context, invitedUserID string) (referral.Link, error) {
	return scanLink(r.db.QueryRowContext(ctx, "SELECT "+linkColumns+" FROM referral_links WHERE invited_user_id = ? LIMIT 1", invitedUserID))
}

func (r *Repository) CountInvitees(ctx context.Context, inviterUserID string) (int, error) {
	var count int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM referral_links WHERE inviter_user_id = ? AND status = 'active'", inviterUserID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count referral invitees: %w", err)
	}
	return count, nil
}

func (r *Repository) MarkAgent(ctx context.Context, userID, actorUserID, reason string, at time.Time) (referral.Profile, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return referral.Profile{}, fmt.Errorf("begin referral agent transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	current, err := scanProfile(tx.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM referral_profiles WHERE user_id = ? LIMIT 1 FOR UPDATE", userID))
	if err != nil {
		return referral.Profile{}, err
	}
	if current.Role == referral.RoleAgent && current.AgentStatus == referral.AgentStatusActive {
		if err := tx.Commit(); err != nil {
			return referral.Profile{}, fmt.Errorf("commit existing referral agent profile: %w", err)
		}
		return current, nil
	}
	// 代理标记属于后台审计动作，和 profile 变更一起提交，避免状态和证据脱节。
	stamp := at.UTC()
	_, err = tx.ExecContext(ctx, `UPDATE referral_profiles SET role = 'agent', agent_status = 'active', agent_marked_by = ?, agent_marked_at = ?, agent_paused_reason = NULL, updated_at = ? WHERE user_id = ?`,
		actorUserID, stamp, stamp, userID)
	if err != nil {
		return referral.Profile{}, fmt.Errorf("update referral profile agent status: %w", err)
	}
	metadata, err := json.Marshal(map[string]any{
		"previous_role":   current.Role,
		"previous_status": current.AgentStatus,
		"next_role":       referral.RoleAgent,
		"next_status":     referral.AgentStatusActive,
		"reason":          reason,
	})
	if err != nil {
		return referral.Profile{}, fmt.Errorf("marshal referral audit metadata: %w", err)
	}
	auditID, err := randomHex(16)
	if err != nil {
		return referral.Profile{}, fmt.Errorf("generate referral audit id: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO referral_admin_audit_logs (id, actor_user_id, action, target_type, target_id, reason, metadata, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		auditID, actorUserID, "referral.mark_agent", "referral_profile", userID, nullString(reason), metadata, stamp)
	if err != nil {
		return referral.Profile{}, fmt.Errorf("insert referral audit log: %w", err)
	}
	updated, err := scanProfile(tx.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM referral_profiles WHERE user_id = ? LIMIT 1", userID))
	if err != nil {
		return referral.Profile{}, err
	}
	if err := tx.Commit(); err != nil {
		return referral.Profile{}, fmt.Errorf("commit referral agent update: %w", err)
	}
	return updated, nil
}

func (r *Repository) ActiveRule(ctx context.Context, at time.Time) (referral.Rule, error) {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	return scanRule(r.db.QueryRowContext(ctx, "SELECT "+ruleColumns+" FROM referral_rules WHERE status = 'active' AND effective_from <= ? ORDER BY effective_from DESC, id DESC LIMIT 1", at.UTC()))
}

func (r *Repository) CommissionAccountByUserID(ctx context.Context, userID string) (referral.CommissionAccount, error) {
	return scanCommissionAccount(r.db.QueryRowContext(ctx, "SELECT "+commissionAccountColumns+" FROM agent_commission_accounts WHERE user_id = ? LIMIT 1", userID))
}

func (r *Repository) CreateRule(ctx context.Context, rule referral.Rule, actor string) (referral.Rule, error) {
	if rule.Status != referral.RuleStatusDraft || rule.Version == "" {
		return referral.Rule{}, referral.ErrInvalidArgument
	}
	if rule.ID == "" {
		id, e := randomHex(16)
		if e != nil {
			return referral.Rule{}, e
		}
		rule.ID = id
	}
	if rule.EffectiveFrom.IsZero() {
		rule.EffectiveFrom = time.Now().UTC()
	}
	if rule.CreatedAt.IsZero() {
		rule.CreatedAt = rule.EffectiveFrom
	}
	rule.UpdatedAt = rule.CreatedAt
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return referral.Rule{}, err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `INSERT INTO referral_rules (id,version,user_rebate_rate_bps,agent_rebate_rate_bps,promo_max_discount_bps,withdraw_min_amount,default_payout_method,settlement_delay_days,daily_withdraw_count_limit,daily_withdraw_amount_limit,manual_review_threshold,status,effective_from,created_by,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, rule.ID, rule.Version, rule.UserRebateRateBPS, rule.AgentRebateRateBPS, rule.PromoMaxDiscountBPS, amountToDecimal(rule.WithdrawMinAmount), rule.DefaultPayoutMethod, rule.SettlementDelayDays, rule.DailyWithdrawCountLimit, amountToDecimal(rule.DailyWithdrawAmountLimit), amountToDecimal(rule.ManualReviewThreshold), rule.Status, rule.EffectiveFrom, actor, rule.CreatedAt, rule.UpdatedAt)
	if err != nil {
		return referral.Rule{}, err
	}
	if err := insertReferralAudit(ctx, tx, actor, "referral.rule.create", "referral_rule", rule.Version, "创建返利规则", nil, rule.CreatedAt); err != nil {
		return referral.Rule{}, err
	}
	if err := tx.Commit(); err != nil {
		return referral.Rule{}, err
	}
	return rule, nil
}
func (r *Repository) ListRules(ctx context.Context, status string, page referral.LedgerPage) ([]referral.Rule, error) {
	q := "SELECT " + ruleColumns + " FROM referral_rules"
	args := []any{}
	if status != "" {
		q += " WHERE status = ?"
		args = append(args, status)
	}
	q += " ORDER BY effective_from DESC,id DESC LIMIT ? OFFSET ?"
	args = append(args, page.Limit, page.Offset)
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []referral.Rule{}
	for rows.Next() {
		v, e := scanRule(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) PublishRule(ctx context.Context, version, actor string, at time.Time) (referral.Rule, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return referral.Rule{}, err
	}
	defer tx.Rollback()
	if _, err = scanRule(tx.QueryRowContext(ctx, "SELECT "+ruleColumns+" FROM referral_rules WHERE version=? FOR UPDATE", version)); err != nil {
		return referral.Rule{}, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE referral_rules SET status='retired',updated_at=? WHERE status='active'", at); err != nil {
		return referral.Rule{}, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE referral_rules SET status='active',effective_from=?,updated_at=? WHERE version=?", at, at, version); err != nil {
		return referral.Rule{}, err
	}
	current, err := scanRule(tx.QueryRowContext(ctx, "SELECT "+ruleColumns+" FROM referral_rules WHERE version=?", version))
	if err != nil {
		return referral.Rule{}, err
	}
	if err = insertReferralAudit(ctx, tx, actor, "referral.rule.publish", "referral_rule", version, "发布返利规则", nil, at); err != nil {
		return referral.Rule{}, err
	}
	if err = tx.Commit(); err != nil {
		return referral.Rule{}, err
	}
	return current, nil
}
func (r *Repository) RetireRule(ctx context.Context, version, actor string, at time.Time) (referral.Rule, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return referral.Rule{}, err
	}
	defer tx.Rollback()
	v, err := scanRule(tx.QueryRowContext(ctx, "SELECT "+ruleColumns+" FROM referral_rules WHERE version=? FOR UPDATE", version))
	if err != nil {
		return referral.Rule{}, err
	}
	if v.Status == referral.RuleStatusActive {
		return referral.Rule{}, referral.ErrInvalidStatus
	}
	if _, err = tx.ExecContext(ctx, "UPDATE referral_rules SET status='retired',updated_at=? WHERE version=?", at, version); err != nil {
		return referral.Rule{}, err
	}
	if err = insertReferralAudit(ctx, tx, actor, "referral.rule.retire", "referral_rule", version, "退休返利规则", nil, at); err != nil {
		return referral.Rule{}, err
	}
	if err = tx.Commit(); err != nil {
		return referral.Rule{}, err
	}
	v.Status = referral.RuleStatusRetired
	v.UpdatedAt = at
	return v, nil
}

func (r *Repository) ListRiskEvents(ctx context.Context, f referral.RiskEventFilter) ([]referral.ReferralRiskEvent, error) {
	q := "SELECT id,target_type,target_id,rule_version,reason,status,resolved_by,resolved_at,created_at FROM referral_risk_events"
	args := []any{}
	w := []string{}
	if f.Status != "" {
		w = append(w, "status=?")
		args = append(args, f.Status)
	}
	if f.TargetType != "" {
		w = append(w, "target_type=?")
		args = append(args, f.TargetType)
	}
	if len(w) > 0 {
		q += " WHERE " + strings.Join(w, " AND ")
	}
	q += " ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?"
	args = append(args, f.Limit, f.Offset)
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []referral.ReferralRiskEvent{}
	for rows.Next() {
		var e referral.ReferralRiskEvent
		var by sql.NullString
		var resolved sql.NullTime
		if err := rows.Scan(&e.ID, &e.TargetType, &e.TargetID, &e.RuleVersion, &e.Reason, &e.Status, &by, &resolved, &e.CreatedAt); err != nil {
			return nil, err
		}
		if by.Valid {
			x := by.String
			e.ResolvedBy = &x
		}
		if resolved.Valid {
			x := resolved.Time.UTC()
			e.ResolvedAt = &x
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
func (r *Repository) ResolveRiskEvent(ctx context.Context, id, action, actor, reason string, at time.Time) (referral.ReferralRiskEvent, error) {
	if action != "release" && action != "hold" && action != "reject" {
		return referral.ReferralRiskEvent{}, referral.ErrInvalidArgument
	}
	var targetType, targetID string
	if err := r.db.QueryRowContext(ctx, "SELECT target_type,target_id FROM referral_risk_events WHERE id=?", id).Scan(&targetType, &targetID); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	payeeUserID, err := r.riskPayeeUser(ctx, r.db, targetType, targetID)
	if err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	if targetType == "daily_settlement" && action == "release" {
		return r.releaseDailyRiskEvent(ctx, id, targetID, payeeUserID, actor, reason, at)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	defer tx.Rollback()
	var walletID string
	if err = tx.QueryRowContext(ctx, "SELECT id FROM wallets WHERE user_id=? FOR UPDATE", payeeUserID).Scan(&walletID); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	var e referral.ReferralRiskEvent
	var by sql.NullString
	var resolved sql.NullTime
	if err = tx.QueryRowContext(ctx, "SELECT id,target_type,target_id,rule_version,reason,status,resolved_by,resolved_at,created_at FROM referral_risk_events WHERE id=? FOR UPDATE", id).Scan(&e.ID, &e.TargetType, &e.TargetID, &e.RuleVersion, &e.Reason, &e.Status, &by, &resolved, &e.CreatedAt); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	if e.TargetType != targetType || e.TargetID != targetID {
		return referral.ReferralRiskEvent{}, referral.ErrInvalidStatus
	}
	if e.Status == referral.RiskEventReleased || e.Status == referral.RiskEventRejected {
		return referral.ReferralRiskEvent{}, referral.ErrInvalidStatus
	}
	status := referral.RiskEventHeld
	if action == "release" {
		status = referral.RiskEventReleased
	}
	if action == "reject" {
		status = referral.RiskEventRejected
	}
	if _, err = tx.ExecContext(ctx, "UPDATE referral_risk_events SET status=?,resolved_by=?,resolved_at=? WHERE id=?", status, actor, at, id); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	if err = insertReferralAudit(ctx, tx, actor, "referral.risk."+action, "risk_event", id, reason, nil, at); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	if err = tx.Commit(); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	e.Status = status
	e.ResolvedBy = &actor
	stamp := at.UTC()
	e.ResolvedAt = &stamp
	return e, nil
}

func (r *Repository) releaseDailyRiskEvent(ctx context.Context, id, targetID, payeeUserID, actor, reason string, at time.Time) (referral.ReferralRiskEvent, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	defer tx.Rollback()
	var invitedUserID, inviterUserID, rawTarget, rawApplied string
	var businessDate time.Time
	var rate int
	if err = tx.QueryRowContext(ctx, `SELECT invited_user_id,inviter_user_id,business_date,rate_bps_snapshot,CAST(rebate_target AS CHAR),CAST(rebate_applied AS CHAR) FROM referral_daily_settlements WHERE id=? FOR UPDATE`, targetID).Scan(&invitedUserID, &inviterUserID, &businessDate, &rate, &rawTarget, &rawApplied); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	if inviterUserID != payeeUserID {
		return referral.ReferralRiskEvent{}, referral.ErrInvalidStatus
	}
	var walletID string
	if err = tx.QueryRowContext(ctx, `SELECT id FROM wallets WHERE user_id=? FOR UPDATE`, payeeUserID).Scan(&walletID); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	var e referral.ReferralRiskEvent
	var by sql.NullString
	var resolved sql.NullTime
	if err = tx.QueryRowContext(ctx, `SELECT id,target_type,target_id,rule_version,reason,status,resolved_by,resolved_at,created_at FROM referral_risk_events WHERE id=? FOR UPDATE`, id).Scan(&e.ID, &e.TargetType, &e.TargetID, &e.RuleVersion, &e.Reason, &e.Status, &by, &resolved, &e.CreatedAt); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	if e.TargetType != "daily_settlement" || e.TargetID != targetID || e.Status == referral.RiskEventReleased || e.Status == referral.RiskEventRejected {
		return referral.ReferralRiskEvent{}, referral.ErrInvalidStatus
	}
	date := referral.BusinessDate(businessDate.Format("2006-01-02"))
	var rawBasis string
	if err = tx.QueryRowContext(ctx, `SELECT CAST(COALESCE(SUM(rebate_basis_delta),0) AS CHAR) FROM transactions WHERE user_id=? AND rebate_business_date=?`, invitedUserID, string(date)).Scan(&rawBasis); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	basis, err := parseDecimalAmount(rawBasis)
	if err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	applied, err := parseDecimalAmount(rawApplied)
	if err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	target := referral.RebateAmountFromBasis(basis, rate)
	code := ""
	if basis < 0 {
		code = referral.DailyErrorNegativeBasis
		target, err = parseDecimalAmount(rawTarget)
		if err != nil {
			return referral.ReferralRiskEvent{}, err
		}
	} else if target < applied {
		code = referral.DailyErrorTargetBelowApplied
	}
	if code != "" {
		overage := applied - target
		currentReason, marshalErr := json.Marshal(map[string]string{"risk_code": code, "basis_total": basis.String(), "rebate_target": target.String(), "rebate_applied": applied.String(), "overage": overage.String(), "source_risk_event_id": id})
		if marshalErr != nil {
			return referral.ReferralRiskEvent{}, marshalErr
		}
		if _, err = tx.ExecContext(ctx, `UPDATE referral_daily_settlements SET basis_total=?,rebate_target=?,pending_delta=0,pending_transaction_no=NULL,status='manual_review',last_error_code=?,next_retry_at=NULL,updated_at=? WHERE id=?`, basis.String(), target.String(), code, at, targetID); err != nil {
			return referral.ReferralRiskEvent{}, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE referral_risk_events SET reason=?,status='review_required',resolved_by=NULL,resolved_at=NULL WHERE id=?`, string(currentReason), id); err != nil {
			return referral.ReferralRiskEvent{}, err
		}
		e.Reason = string(currentReason)
		e.Status = referral.RiskEventReviewRequired
		e.ResolvedBy = nil
		e.ResolvedAt = nil
	} else {
		if _, err = tx.ExecContext(ctx, `UPDATE referral_risk_events SET status='released',resolved_by=?,resolved_at=? WHERE id=?`, actor, at, id); err != nil {
			return referral.ReferralRiskEvent{}, err
		}
		e.Status = referral.RiskEventReleased
		e.ResolvedBy = &actor
		stamp := at.UTC()
		e.ResolvedAt = &stamp
	}
	if err = insertReferralAudit(ctx, tx, actor, "referral.risk.release", "risk_event", id, reason, nil, at); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	if err = tx.Commit(); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	_ = walletID
	return e, nil
}

type riskPayeeQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (r *Repository) riskPayeeUser(ctx context.Context, query riskPayeeQuerier, targetType, targetID string) (string, error) {
	var userID string
	switch targetType {
	case "daily_settlement":
		if err := query.QueryRowContext(ctx, "SELECT inviter_user_id FROM referral_daily_settlements WHERE id=?", targetID).Scan(&userID); err != nil {
			return "", err
		}
	case "withdrawal":
		if err := query.QueryRowContext(ctx, "SELECT user_id FROM agent_withdrawal_requests WHERE id=?", targetID).Scan(&userID); err != nil {
			return "", err
		}
	default:
		return "", referral.ErrInvalidArgument
	}
	return userID, nil
}

func (r *Repository) CreateReferralRiskEvent(ctx context.Context, in referral.RiskDetectionInput) (referral.ReferralRiskEvent, error) {
	payeeUserID, err := r.riskPayeeUser(ctx, r.db, in.TargetType, in.TargetID)
	if err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	id, err := randomHex(16)
	if err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	defer tx.Rollback()
	var walletID, lockedTargetID string
	if err = tx.QueryRowContext(ctx, "SELECT id FROM wallets WHERE user_id=? FOR UPDATE", payeeUserID).Scan(&walletID); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	if err = tx.QueryRowContext(ctx, "SELECT id FROM agent_withdrawal_requests WHERE id=? AND user_id=? FOR UPDATE", in.TargetID, payeeUserID).Scan(&lockedTargetID); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO referral_risk_events (id,target_type,target_id,rule_version,reason,status,created_at) VALUES (?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE id=id", id, in.TargetType, in.TargetID, in.RuleVersion, in.Reason, referral.RiskEventReviewRequired, in.At)
	if err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE agent_withdrawal_requests SET risk_status='review_required',risk_event_id=?,updated_at=? WHERE id=? AND user_id=?", id, in.At, in.TargetID, payeeUserID); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	if err = tx.Commit(); err != nil {
		return referral.ReferralRiskEvent{}, err
	}
	_ = walletID
	_ = lockedTargetID
	return referral.ReferralRiskEvent{ID: id, TargetType: in.TargetType, TargetID: in.TargetID, RuleVersion: in.RuleVersion, Reason: in.Reason, Status: referral.RiskEventReviewRequired, CreatedAt: in.At}, nil
}
func (r *Repository) SetRegistrationFingerprints(ctx context.Context, invitedUserID, ipHash, deviceHash string) error {
	_, err := r.db.ExecContext(ctx, "UPDATE referral_links SET registration_ip_hash=?,registration_device_hash=?,updated_at=UTC_TIMESTAMP(6) WHERE invited_user_id=? AND status='active'", ipHash, deviceHash, invitedUserID)
	return err
}
func (r *Repository) ExistingPayeeAccountHashes(ctx context.Context, hash string, limit int) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT payee_account_hash FROM agent_withdrawal_requests WHERE payee_account_hash=? ORDER BY created_at DESC LIMIT ?", hash, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) MarkWithdrawalRisk(ctx context.Context, withdrawalID, eventID, status string) error {
	if status != "review_required" && status != "held" && status != "rejected" {
		return referral.ErrInvalidArgument
	}
	var storedStatus, storedEventID string
	if err := r.db.QueryRowContext(ctx, "SELECT COALESCE(risk_status,''),COALESCE(risk_event_id,'') FROM agent_withdrawal_requests WHERE id=?", withdrawalID).Scan(&storedStatus, &storedEventID); err != nil {
		return err
	}
	if storedStatus != status || storedEventID != eventID {
		return referral.ErrInvalidStatus
	}
	return nil
}

func (r *Repository) ListCommissionLedger(ctx context.Context, userID string, page referral.LedgerPage) ([]referral.CommissionLedgerEntry, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id,user_id,type,bucket,amount,pending_after,available_after,frozen_after,paid_after,related_request_id,transaction_no,created_at FROM agent_commission_entries WHERE user_id = ? ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?`, userID, page.Limit, page.Offset)
	if err != nil {
		return nil, fmt.Errorf("list commission ledger: %w", err)
	}
	defer rows.Close()
	items := make([]referral.CommissionLedgerEntry, 0)
	for rows.Next() {
		item, err := scanCommissionLedgerEntry(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *Repository) ListWithdrawalsByUser(ctx context.Context, userID string) ([]referral.WithdrawalRequest, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT "+withdrawalColumns+" FROM agent_withdrawal_requests WHERE user_id = ? ORDER BY created_at DESC, id DESC", userID)
	if err != nil {
		return nil, fmt.Errorf("list agent withdrawal requests: %w", err)
	}
	defer rows.Close()
	withdrawals := make([]referral.WithdrawalRequest, 0)
	for rows.Next() {
		request, err := scanWithdrawal(rows)
		if err != nil {
			return nil, err
		}
		withdrawals = append(withdrawals, request)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate agent withdrawal requests: %w", err)
	}
	return withdrawals, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanProfile(row rowScanner) (referral.Profile, error) {
	var profile referral.Profile
	var markedBy, pausedReason sql.NullString
	var markedAt sql.NullTime
	if err := row.Scan(&profile.UserID, &profile.ReferralCode, &profile.Role, &profile.AgentStatus, &markedBy, &markedAt, &pausedReason, &profile.CreatedAt, &profile.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return referral.Profile{}, referral.ErrNotFound
		}
		return referral.Profile{}, fmt.Errorf("scan referral profile: %w", err)
	}
	if markedBy.Valid {
		value := markedBy.String
		profile.AgentMarkedBy = &value
	}
	if markedAt.Valid {
		value := markedAt.Time.UTC()
		profile.AgentMarkedAt = &value
	}
	if pausedReason.Valid {
		value := pausedReason.String
		profile.AgentPausedReason = &value
	}
	return profile, nil
}

func scanLink(row rowScanner) (referral.Link, error) {
	var link referral.Link
	var voidedBy, voidReason sql.NullString
	var voidedAt sql.NullTime
	if err := row.Scan(&link.ID, &link.InvitedUserID, &link.InviterUserID, &link.InviterRoleSnapshot, &link.ReferralCodeSnapshot, &link.Source, &link.Status, &link.BoundAt, &voidedBy, &voidedAt, &voidReason, &link.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return referral.Link{}, referral.ErrNotFound
		}
		return referral.Link{}, fmt.Errorf("scan referral link: %w", err)
	}
	if voidedBy.Valid {
		value := voidedBy.String
		link.VoidedBy = &value
	}
	if voidedAt.Valid {
		value := voidedAt.Time.UTC()
		link.VoidedAt = &value
	}
	if voidReason.Valid {
		value := voidReason.String
		link.VoidReason = &value
	}
	link.BoundAt = link.BoundAt.UTC()
	link.UpdatedAt = link.UpdatedAt.UTC()
	return link, nil
}

func scanRule(row rowScanner) (referral.Rule, error) {
	var rule referral.Rule
	var withdrawMin, dailyWithdrawLimit, manualReviewThreshold string
	if err := row.Scan(&rule.ID, &rule.Version, &rule.UserRebateRateBPS, &rule.AgentRebateRateBPS, &rule.PromoMaxDiscountBPS, &withdrawMin, &rule.DefaultPayoutMethod, &rule.SettlementDelayDays, &rule.DailyWithdrawCountLimit, &dailyWithdrawLimit, &manualReviewThreshold, &rule.Status, &rule.EffectiveFrom, &rule.CreatedAt, &rule.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return referral.Rule{}, referral.ErrNotFound
		}
		return referral.Rule{}, fmt.Errorf("scan referral rule: %w", err)
	}
	var err error
	if rule.WithdrawMinAmount, err = parseDecimalAmount(withdrawMin); err != nil {
		return referral.Rule{}, fmt.Errorf("scan referral withdraw min amount: %w", err)
	}
	if rule.DailyWithdrawAmountLimit, err = parseDecimalAmount(dailyWithdrawLimit); err != nil {
		return referral.Rule{}, fmt.Errorf("scan referral daily withdraw amount limit: %w", err)
	}
	if rule.ManualReviewThreshold, err = parseDecimalAmount(manualReviewThreshold); err != nil {
		return referral.Rule{}, fmt.Errorf("scan referral manual review threshold: %w", err)
	}
	rule.EffectiveFrom = rule.EffectiveFrom.UTC()
	rule.CreatedAt = rule.CreatedAt.UTC()
	rule.UpdatedAt = rule.UpdatedAt.UTC()
	return rule, nil
}

func (r *Repository) ListWithdrawalsAdmin(ctx context.Context, filter referral.AdminWithdrawalFilter) ([]referral.WithdrawalRequest, error) {
	query := "SELECT " + withdrawalColumns + " FROM agent_withdrawal_requests"
	args := make([]any, 0, 3)
	if filter.Status != "" {
		query += " WHERE status = ?"
		args = append(args, filter.Status)
	}
	query += " ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?"
	args = append(args, filter.Limit, filter.Offset)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list admin withdrawals: %w", err)
	}
	defer rows.Close()
	items := make([]referral.WithdrawalRequest, 0)
	for rows.Next() {
		item, err := scanWithdrawal(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *Repository) ListProfilesAdmin(ctx context.Context, filter referral.ProfileFilter) ([]referral.Profile, error) {
	query := "SELECT " + profileColumns + " FROM referral_profiles"
	args := []any{}
	where := []string{}
	if filter.Role != "" {
		where = append(where, "role = ?")
		args = append(args, filter.Role)
	}
	if filter.AgentStatus != "" {
		where = append(where, "agent_status = ?")
		args = append(args, filter.AgentStatus)
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY user_id LIMIT ? OFFSET ?"
	args = append(args, filter.Limit, filter.Offset)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []referral.Profile{}
	for rows.Next() {
		p, e := scanProfile(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
func (r *Repository) ListAuditLogsAdmin(ctx context.Context, filter referral.AuditLogFilter) ([]referral.AdminAuditLog, error) {
	query := "SELECT id,actor_user_id,action,target_type,target_id,COALESCE(reason,''),created_at FROM referral_admin_audit_logs"
	args := []any{}
	where := []string{}
	if filter.TargetType != "" {
		where = append(where, "target_type = ?")
		args = append(args, filter.TargetType)
	}
	if filter.TargetID != "" {
		where = append(where, "target_id = ?")
		args = append(args, filter.TargetID)
	}
	if filter.Action != "" {
		where = append(where, "action = ?")
		args = append(args, filter.Action)
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?"
	args = append(args, filter.Limit, filter.Offset)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []referral.AdminAuditLog{}
	for rows.Next() {
		var l referral.AdminAuditLog
		if err := rows.Scan(&l.ID, &l.ActorUserID, &l.Action, &l.TargetType, &l.TargetID, &l.Reason, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
func (r *Repository) PauseAgent(ctx context.Context, userID, actorID, reason string, at time.Time) (referral.Profile, error) {
	return r.changeAgentStatus(ctx, userID, actorID, reason, at, "paused")
}
func (r *Repository) ResumeAgent(ctx context.Context, userID, actorID, reason string, at time.Time) (referral.Profile, error) {
	return r.changeAgentStatus(ctx, userID, actorID, reason, at, "active")
}
func (r *Repository) changeAgentStatus(ctx context.Context, userID, actorID, reason string, at time.Time, status string) (referral.Profile, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return referral.Profile{}, err
	}
	defer tx.Rollback()
	p, err := scanProfile(tx.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM referral_profiles WHERE user_id = ? LIMIT 1 FOR UPDATE", userID))
	if err != nil {
		return referral.Profile{}, err
	}
	if status == "paused" && p.AgentStatus != referral.AgentStatusActive {
		return referral.Profile{}, referral.ErrInvalidStatus
	}
	if status == "active" && p.AgentStatus != referral.AgentStatusPaused {
		return referral.Profile{}, referral.ErrInvalidStatus
	}
	_, err = tx.ExecContext(ctx, "UPDATE referral_profiles SET agent_status = ?, agent_paused_reason = ?, updated_at = ? WHERE user_id = ?", status, reason, at, userID)
	if err != nil {
		return referral.Profile{}, err
	}
	if err = insertReferralAudit(ctx, tx, actorID, "referral.agent."+status, "referral_profile", userID, reason, nil, at); err != nil {
		return referral.Profile{}, err
	}
	p, err = scanProfile(tx.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM referral_profiles WHERE user_id = ? LIMIT 1", userID))
	if err != nil {
		return referral.Profile{}, err
	}
	if err = tx.Commit(); err != nil {
		return referral.Profile{}, err
	}
	return p, nil
}

func scanCommissionLedgerEntry(row rowScanner) (referral.CommissionLedgerEntry, error) {
	var item referral.CommissionLedgerEntry
	var amount, pending, available, frozen, paid string
	var requestID sql.NullString
	if err := row.Scan(&item.ID, &item.UserID, &item.Type, &item.Bucket, &amount, &pending, &available, &frozen, &paid, &requestID, &item.TransactionNo, &item.CreatedAt); err != nil {
		return item, fmt.Errorf("scan commission ledger: %w", err)
	}
	var err error
	if item.Amount, err = parseDecimalAmount(amount); err != nil {
		return item, err
	}
	if item.PendingAfter, err = parseDecimalAmount(pending); err != nil {
		return item, err
	}
	if item.AvailableAfter, err = parseDecimalAmount(available); err != nil {
		return item, err
	}
	if item.FrozenAfter, err = parseDecimalAmount(frozen); err != nil {
		return item, err
	}
	if item.PaidAfter, err = parseDecimalAmount(paid); err != nil {
		return item, err
	}
	if requestID.Valid {
		item.RelatedRequestID = &requestID.String
	}
	return item, nil
}

func scanCommissionAccount(row rowScanner) (referral.CommissionAccount, error) {
	var account referral.CommissionAccount
	var pending, available, frozen, paid, reversed string
	if err := row.Scan(&account.UserID, &pending, &available, &frozen, &paid, &reversed, &account.Version, &account.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return referral.CommissionAccount{}, referral.ErrNotFound
		}
		return referral.CommissionAccount{}, fmt.Errorf("scan commission account: %w", err)
	}
	var err error
	if account.PendingAmount, err = parseDecimalAmount(pending); err != nil {
		return referral.CommissionAccount{}, fmt.Errorf("scan commission pending amount: %w", err)
	}
	if account.AvailableAmount, err = parseDecimalAmount(available); err != nil {
		return referral.CommissionAccount{}, fmt.Errorf("scan commission available amount: %w", err)
	}
	if account.FrozenAmount, err = parseDecimalAmount(frozen); err != nil {
		return referral.CommissionAccount{}, fmt.Errorf("scan commission frozen amount: %w", err)
	}
	if account.PaidAmount, err = parseDecimalAmount(paid); err != nil {
		return referral.CommissionAccount{}, fmt.Errorf("scan commission paid amount: %w", err)
	}
	if account.ReversedAmount, err = parseDecimalAmount(reversed); err != nil {
		return referral.CommissionAccount{}, fmt.Errorf("scan commission reversed amount: %w", err)
	}
	account.UpdatedAt = account.UpdatedAt.UTC()
	return account, nil
}

func scanWithdrawal(row rowScanner) (referral.WithdrawalRequest, error) {
	var request referral.WithdrawalRequest
	var amount, feeAmount, netAmount, minAmount string
	var reviewBy, reviewReason, paidBy, paymentProofSummary, secondConfirmationBy sql.NullString
	var reviewAt, paidAt sql.NullTime
	var secondConfirmationRequired bool
	var secondConfirmationAt sql.NullTime
	if err := row.Scan(&request.ID, &request.UserID, &amount, &feeAmount, &netAmount, &request.PayoutMethod, &request.PayeeDisplayName, &request.PayeeAccountMasked, &request.PayeeEncryptedRef, &request.Status, &request.RuleVersionSnapshot, &minAmount, &reviewBy, &reviewAt, &reviewReason, &paidBy, &paidAt, &paymentProofSummary, &secondConfirmationRequired, &secondConfirmationBy, &secondConfirmationAt, &request.CreatedAt, &request.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return referral.WithdrawalRequest{}, referral.ErrNotFound
		}
		return referral.WithdrawalRequest{}, fmt.Errorf("scan agent withdrawal request: %w", err)
	}
	var err error
	if request.Amount, err = parseDecimalAmount(amount); err != nil {
		return referral.WithdrawalRequest{}, fmt.Errorf("scan withdrawal amount: %w", err)
	}
	if request.FeeAmount, err = parseDecimalAmount(feeAmount); err != nil {
		return referral.WithdrawalRequest{}, fmt.Errorf("scan withdrawal fee amount: %w", err)
	}
	if request.NetAmount, err = parseDecimalAmount(netAmount); err != nil {
		return referral.WithdrawalRequest{}, fmt.Errorf("scan withdrawal net amount: %w", err)
	}
	if request.MinAmountSnapshot, err = parseDecimalAmount(minAmount); err != nil {
		return referral.WithdrawalRequest{}, fmt.Errorf("scan withdrawal min amount snapshot: %w", err)
	}
	if reviewBy.Valid {
		value := reviewBy.String
		request.ReviewBy = &value
	}
	if reviewAt.Valid {
		value := reviewAt.Time.UTC()
		request.ReviewAt = &value
	}
	if reviewReason.Valid {
		value := reviewReason.String
		request.ReviewReason = &value
	}
	if paidBy.Valid {
		value := paidBy.String
		request.PaidBy = &value
	}
	if paidAt.Valid {
		value := paidAt.Time.UTC()
		request.PaidAt = &value
	}
	if paymentProofSummary.Valid {
		value := paymentProofSummary.String
		request.PaymentProofSummary = &value
	}
	request.SecondConfirmationRequired = secondConfirmationRequired
	if secondConfirmationBy.Valid {
		value := secondConfirmationBy.String
		request.SecondConfirmationBy = &value
	}
	if secondConfirmationAt.Valid {
		value := secondConfirmationAt.Time.UTC()
		request.SecondConfirmationAt = &value
	}
	request.CreatedAt = request.CreatedAt.UTC()
	request.UpdatedAt = request.UpdatedAt.UTC()
	return request, nil
}

func insertReferralAudit(ctx context.Context, tx *sql.Tx, actorUserID, action, targetType, targetID, reason string, metadata map[string]any, at time.Time) error {
	auditID, err := randomHex(16)
	if err != nil {
		return fmt.Errorf("generate referral audit id: %w", err)
	}
	rawMetadata, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("marshal referral audit metadata: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO referral_admin_audit_logs (id, actor_user_id, action, target_type, target_id, reason, metadata, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		auditID, actorUserID, action, targetType, targetID, nullString(reason), rawMetadata, at)
	if err != nil {
		return fmt.Errorf("insert referral audit log: %w", err)
	}
	return nil
}

func isDuplicateProfileUser(err error) bool {
	var mysqlErr *mysqlDriver.MySQLError
	if !errors.As(err, &mysqlErr) || mysqlErr.Number != 1062 {
		return false
	}
	message := strings.ToLower(mysqlErr.Message)
	return strings.Contains(message, "uk_referral_profiles_user") || strings.Contains(message, "primary")
}

func isDuplicateProfileCode(err error) bool {
	var mysqlErr *mysqlDriver.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 && strings.Contains(strings.ToLower(mysqlErr.Message), "uk_referral_profiles_code")
}

func isDuplicateLinkInvited(err error) bool {
	var mysqlErr *mysqlDriver.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 && strings.Contains(strings.ToLower(mysqlErr.Message), "uk_referral_links_invited")
}

func nullString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func amountToDecimal(amount referral.Amount) string {
	sign := ""
	value := int64(amount)
	if value < 0 {
		sign = "-"
		value = -value
	}
	return fmt.Sprintf("%s%d.%04d", sign, value/10000, value%10000)
}

func parseDecimalAmount(value string) (referral.Amount, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, strconv.ErrSyntax
	}
	sign := int64(1)
	if strings.HasPrefix(value, "-") {
		sign = -1
		value = strings.TrimPrefix(value, "-")
	}
	parts := strings.SplitN(value, ".", 2)
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, err
	}
	fractionText := ""
	if len(parts) == 2 {
		fractionText = parts[1]
	}
	if len(fractionText) > 4 {
		fractionText = fractionText[:4]
	}
	for len(fractionText) < 4 {
		fractionText += "0"
	}
	fraction, err := strconv.ParseInt(fractionText, 10, 64)
	if err != nil {
		return 0, err
	}
	return referral.Amount(sign * (whole*10000 + fraction)), nil
}

func randomHex(size int) (string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
