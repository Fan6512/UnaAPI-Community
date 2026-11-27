package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
)

type Repository struct{ db *sql.DB }

func New(db *sql.DB) *Repository { return &Repository{db: db} }

const activeRulesSQL = `SELECT r.id,r.rule_key,r.version,r.supersedes_rule_id,r.name,r.scope,r.condition_json,r.action,r.priority,r.status,r.effective_at,r.created_by,r.created_at,r.updated_at
FROM risk_rules r
JOIN (SELECT rule_key,MAX(version) version FROM risk_rules WHERE effective_at<=? GROUP BY rule_key) latest ON latest.rule_key=r.rule_key AND latest.version=r.version
WHERE r.scope=? AND r.status='active' AND r.effective_at<=?
ORDER BY r.priority DESC,r.id ASC`

func (r *Repository) ActiveRules(ctx context.Context, scope risk.Scope, at time.Time) ([]risk.Rule, error) {
	rows, err := r.db.QueryContext(ctx, activeRulesSQL, at, string(scope), at)
	if err != nil {
		return nil, fmt.Errorf("query active risk rules: %w", err)
	}
	defer rows.Close()
	var out []risk.Rule
	for rows.Next() {
		var v risk.Rule
		var cond []byte
		var supersedes sql.NullInt64
		var creator sql.NullString
		if err := rows.Scan(&v.ID, &v.RuleKey, &v.Version, &supersedes, &v.Name, &v.Scope, &cond, &v.Action, &v.Priority, &v.Status, &v.EffectiveAt, &creator, &v.CreatedAt, &v.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(cond, &v.Condition); err != nil {
			return nil, fmt.Errorf("decode condition for %s v%d: %w", v.RuleKey, v.Version, err)
		}
		if err := v.Validate(); err != nil {
			return nil, fmt.Errorf("validate %s v%d: %w", v.RuleKey, v.Version, err)
		}
		if supersedes.Valid {
			x := supersedes.Int64
			v.SupersedesRuleID = &x
		}
		if creator.Valid {
			x := creator.String
			v.CreatedBy = &x
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *Repository) CreateVersion(ctx context.Context, rule risk.Rule, audit risk.AuditLog) (risk.Rule, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return risk.Rule{}, err
	}
	defer tx.Rollback()
	var latestID int64
	var latestVersion int
	err = tx.QueryRowContext(ctx, "SELECT id,version FROM risk_rules WHERE rule_key=? ORDER BY version DESC LIMIT 1 FOR UPDATE", rule.RuleKey).Scan(&latestID, &latestVersion)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return risk.Rule{}, err
	}
	if errors.Is(err, sql.ErrNoRows) {
		rule.Version = 1
		rule.SupersedesRuleID = nil
	} else {
		rule.Version = latestVersion + 1
		rule.SupersedesRuleID = &latestID
	}
	if err := rule.Validate(); err != nil {
		return risk.Rule{}, err
	}
	condition, err := json.Marshal(rule.Condition)
	if err != nil {
		return risk.Rule{}, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO risk_rules(rule_key,version,supersedes_rule_id,name,scope,condition_json,action,priority,status,effective_at,created_by) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, rule.RuleKey, rule.Version, rule.SupersedesRuleID, rule.Name, rule.Scope, condition, rule.Action, rule.Priority, rule.Status, rule.EffectiveAt, rule.CreatedBy)
	if err != nil {
		return risk.Rule{}, err
	}
	rule.ID, err = res.LastInsertId()
	if err != nil {
		return risk.Rule{}, err
	}
	audit.ResourceID = fmt.Sprintf("%d", rule.ID)
	if err := insertAudit(ctx, tx, audit); err != nil {
		return risk.Rule{}, err
	}
	if err := tx.Commit(); err != nil {
		return risk.Rule{}, err
	}
	return rule, nil
}

func (r *Repository) RecordRiskEvent(ctx context.Context, e risk.Event) error {
	detail, err := json.Marshal(e.Detail)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO risk_events(user_id,api_key_id,request_id,event_type,risk_level,rule_id,detail,action_taken,ip,user_agent_hash,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, e.UserID, e.APIKeyID, nullString(e.RequestID), e.EventType, e.RiskLevel, e.RuleID, detail, e.ActionTaken, nullString(e.IP), nullString(e.UserAgentHash), e.CreatedAt)
	return err
}

func (r *Repository) RecordAuditLog(ctx context.Context, a risk.AuditLog) error {
	return insertAudit(ctx, r.db, a)
}

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func insertAudit(ctx context.Context, e execer, a risk.AuditLog) error {
	before, err := json.Marshal(a.Before)
	if err != nil {
		return err
	}
	after, err := json.Marshal(a.After)
	if err != nil {
		return err
	}
	outcome := a.Outcome
	if outcome == "" {
		outcome = risk.AuditSucceeded
	}
	_, err = e.ExecContext(ctx, `INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,idempotency_key,outcome,resource_version,before_json,after_json,request_id,ip,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, a.ActorUserID, nullString(a.ActorRole), a.Action, a.ResourceType, a.ResourceID, nullString(a.Reason), nullString(a.IdempotencyKey), outcome, nullUint64(a.ResourceVersion), before, after, nullString(a.RequestID), nullString(a.IP), a.CreatedAt)
	return err
}

func nullUint64(v uint64) any {
	if v == 0 {
		return nil
	}
	return v
}

func nullString(v string) any {
	if v == "" {
		return nil
	}
	return v
}
