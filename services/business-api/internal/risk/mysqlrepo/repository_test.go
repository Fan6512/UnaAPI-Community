package mysqlrepo

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
)

func TestActiveRulesReadsLatestValidatedVersions(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	at := time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)
	columns := []string{"id", "rule_key", "version", "supersedes_rule_id", "name", "scope", "condition_json", "action", "priority", "status", "effective_at", "created_by", "created_at", "updated_at"}
	rows := sqlmock.NewRows(columns).AddRow(2, "login_failure_freeze_30m", 2, 1, "freeze", "login", []byte(`{"dimension":"login_subject","stage":"post_failure","window_seconds":1800,"trigger_count":10,"freeze_seconds":1800}`), "block", 300, "active", at, nil, at, at)
	mock.ExpectQuery(regexp.QuoteMeta(activeRulesSQL)).WithArgs(at, "login", at).WillReturnRows(rows)
	rules, err := repo.ActiveRules(context.Background(), risk.ScopeLogin, at)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].Version != 2 || rules[0].Condition.FreezeSeconds != 1800 {
		t.Fatalf("unexpected rules: %#v", rules)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateVersionAndAuditAreOneTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	at := time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)
	actor := "admin-id"
	rule := risk.Rule{RuleKey: "register_ip_block_1h", Name: "threshold update", Scope: risk.ScopeRegister, Condition: risk.Condition{Dimension: "ip", Stage: "pre", WindowSeconds: 3600, TriggerCount: 4}, Action: risk.ActionBlock, Priority: 300, Status: "active", EffectiveAt: at, CreatedBy: &actor}
	audit := risk.AuditLog{ActorUserID: &actor, ActorRole: "admin", Action: "risk_rule.version.create", ResourceType: "risk_rule", Reason: "调整阈值", IdempotencyKey: "idem-1", Outcome: risk.AuditSucceeded, ResourceVersion: 2, Before: map[string]any{"version": 1}, After: map[string]any{"version": 2}, RequestID: "req", IP: "127.0.0.1", CreatedAt: at}
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id,version FROM risk_rules WHERE rule_key=? ORDER BY version DESC LIMIT 1 FOR UPDATE")).WithArgs(rule.RuleKey).WillReturnRows(sqlmock.NewRows([]string{"id", "version"}).AddRow(7, 1))
	mock.ExpectExec("INSERT INTO risk_rules").WithArgs(rule.RuleKey, 2, sqlmock.AnyArg(), rule.Name, rule.Scope, sqlmock.AnyArg(), rule.Action, rule.Priority, rule.Status, rule.EffectiveAt, rule.CreatedBy).WillReturnResult(sqlmock.NewResult(8, 1))
	mock.ExpectExec("INSERT INTO audit_logs").WithArgs(audit.ActorUserID, audit.ActorRole, audit.Action, audit.ResourceType, "8", audit.Reason, audit.IdempotencyKey, audit.Outcome, audit.ResourceVersion, sqlmock.AnyArg(), sqlmock.AnyArg(), audit.RequestID, audit.IP, audit.CreatedAt).WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectCommit()
	created, err := repo.CreateVersion(context.Background(), rule, audit)
	if err != nil {
		t.Fatal(err)
	}
	if created.ID != 8 || created.Version != 2 || created.SupersedesRuleID == nil || *created.SupersedesRuleID != 7 {
		t.Fatalf("unexpected created rule: %#v", created)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRecordRiskEventStoresRedactedJSONFields(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	at := time.Now().UTC()
	ruleID := int64(1)
	mock.ExpectExec("INSERT INTO risk_events").WithArgs(nil, nil, "req", "login_failure_threshold", "high", &ruleID, sqlmock.AnyArg(), "block", "203.0.113.1", "hashed-ua", at).WillReturnResult(sqlmock.NewResult(1, 1))
	err = repo.RecordRiskEvent(context.Background(), risk.Event{RequestID: "req", EventType: "login_failure_threshold", RiskLevel: "high", RuleID: &ruleID, Detail: map[string]any{"dimension_hash": "abc"}, ActionTaken: "block", IP: "203.0.113.1", UserAgentHash: "hashed-ua", CreatedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
