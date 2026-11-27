package mysqlrepo

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

func TestCreateRuleCommitsWithAuditOrRollsBack(t *testing.T) {
	for _, auditFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "commit", true: "audit_failure"}[auditFails], func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			at := time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)
			rule := referral.Rule{ID: "rule-id", Version: "v1", Status: referral.RuleStatusDraft, CreatedAt: at, EffectiveFrom: at}
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO referral_rules").WillReturnResult(sqlmock.NewResult(1, 1))
			audit := mock.ExpectExec("INSERT INTO referral_admin_audit_logs").WithArgs(sqlmock.AnyArg(), "admin-id", "referral.rule.create", "referral_rule", "v1", "创建返利规则", sqlmock.AnyArg(), at)
			if auditFails {
				audit.WillReturnError(errors.New("audit unavailable"))
				mock.ExpectRollback()
			} else {
				audit.WillReturnResult(sqlmock.NewResult(1, 1))
				mock.ExpectCommit()
			}
			_, err = New(db).CreateRule(context.Background(), rule, "admin-id")
			if (err != nil) != auditFails {
				t.Fatalf("auditFails=%v err=%v", auditFails, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestEnsureProfileCreatesRowAndReturnsExisting(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	at := time.Date(2026, 8, 5, 10, 11, 12, 0, time.UTC)
	profile := referral.Profile{UserID: "user-id", ReferralCode: "refcode01", Role: referral.RoleUser, AgentStatus: referral.AgentStatusNone, CreatedAt: at, UpdatedAt: at}

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + profileColumns + " FROM referral_profiles WHERE user_id = ? LIMIT 1 FOR UPDATE")).WithArgs(profile.UserID).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "referral_code", "role", "agent_status", "agent_marked_by", "agent_marked_at", "agent_paused_reason", "created_at", "updated_at"}))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO referral_profiles (user_id, referral_code, role, agent_status, agent_marked_by, agent_marked_at, agent_paused_reason, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)")).
		WithArgs(profile.UserID, profile.ReferralCode, profile.Role, profile.AgentStatus, nil, nil, nil, at, at).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	if _, err := repo.EnsureProfile(context.Background(), profile); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBindLinkRejectsDuplicateInvitee(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	at := time.Date(2026, 8, 5, 10, 11, 12, 0, time.UTC)
	link := referral.Link{ID: "link-id", InvitedUserID: "invitee-id", InviterUserID: "inviter-id", InviterRoleSnapshot: referral.RoleUser, ReferralCodeSnapshot: "refcode01", Source: referral.LinkSourceRegister, Status: referral.LinkStatusActive, BoundAt: at, UpdatedAt: at}

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + linkColumns + " FROM referral_links WHERE invited_user_id = ? LIMIT 1 FOR UPDATE")).WithArgs(link.InvitedUserID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "invited_user_id", "inviter_user_id", "inviter_role_snapshot", "referral_code_snapshot", "source", "status", "bound_at", "voided_by", "voided_at", "void_reason", "updated_at"}))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO referral_links (id, invited_user_id, inviter_user_id, inviter_role_snapshot, referral_code_snapshot, source, status, bound_at, voided_by, voided_at, void_reason, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")).
		WithArgs(link.ID, link.InvitedUserID, link.InviterUserID, link.InviterRoleSnapshot, link.ReferralCodeSnapshot, link.Source, link.Status, at, nil, nil, nil, at).
		WillReturnError(&mysqlDriver.MySQLError{Number: 1062, Message: "Duplicate entry for key 'referral_links.uk_referral_links_invited'"})
	mock.ExpectRollback()
	if _, err := repo.BindLink(context.Background(), link); err != referral.ErrAlreadyBound {
		t.Fatalf("expected duplicate invitee rejection, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMarkAgentWritesAuditAndReloadsProfile(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	at := time.Date(2026, 8, 5, 10, 11, 12, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + profileColumns + " FROM referral_profiles WHERE user_id = ? LIMIT 1 FOR UPDATE")).WithArgs("target-id").
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "referral_code", "role", "agent_status", "agent_marked_by", "agent_marked_at", "agent_paused_reason", "created_at", "updated_at"}).
			AddRow("target-id", "refcode01", "user", "none", nil, nil, nil, at, at))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE referral_profiles SET role = 'agent', agent_status = 'active', agent_marked_by = ?, agent_marked_at = ?, agent_paused_reason = NULL, updated_at = ? WHERE user_id = ?")).
		WithArgs("admin-id", at, at, "target-id").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO referral_admin_audit_logs (id, actor_user_id, action, target_type, target_id, reason, metadata, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)")).
		WithArgs(sqlmock.AnyArg(), "admin-id", "referral.mark_agent", "referral_profile", "target-id", "manual mark", sqlmock.AnyArg(), at).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + profileColumns + " FROM referral_profiles WHERE user_id = ? LIMIT 1")).WithArgs("target-id").
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "referral_code", "role", "agent_status", "agent_marked_by", "agent_marked_at", "agent_paused_reason", "created_at", "updated_at"}).
			AddRow("target-id", "refcode01", "agent", "active", "admin-id", at, nil, at, at))
	mock.ExpectCommit()

	profile, err := repo.MarkAgent(context.Background(), "target-id", "admin-id", "manual mark", at)
	if err != nil {
		t.Fatal(err)
	}
	if profile.Role != referral.RoleAgent || profile.AgentStatus != referral.AgentStatusActive {
		t.Fatalf("unexpected profile: %+v", profile)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestActiveRuleReturnsLatestEffectiveRule(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	at := time.Date(2026, 8, 5, 10, 11, 12, 0, time.UTC)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + ruleColumns + " FROM referral_rules WHERE status = 'active' AND effective_from <= ? ORDER BY effective_from DESC, id DESC LIMIT 1")).
		WithArgs(at).
		WillReturnRows(sqlmock.NewRows([]string{"id", "version", "user_rebate_rate_bps", "agent_rebate_rate_bps", "promo_max_discount_bps", "withdraw_min_amount", "default_payout_method", "settlement_delay_days", "daily_withdraw_count_limit", "daily_withdraw_amount_limit", "manual_review_threshold", "status", "effective_from", "created_at", "updated_at"}).
			AddRow("rule-id", "ref-20260805-001", 1000, 1000, 10000, "10.0000", "alipay_manual", 0, 0, "0.0000", "0.0000", "active", at, at, at))

	rule, err := repo.ActiveRule(context.Background(), at)
	if err != nil {
		t.Fatal(err)
	}
	if rule.Version != "ref-20260805-001" || rule.UserRebateRateBPS != 1000 || rule.AgentRebateRateBPS != 1000 || rule.PromoMaxDiscountBPS != 10000 || rule.WithdrawMinAmount != referral.Amount(100000) {
		t.Fatalf("unexpected rule: %+v", rule)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
