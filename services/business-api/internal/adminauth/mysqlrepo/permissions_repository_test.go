package mysqlrepo

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
)

const (
	permissionRoleSelect = "SELECT role FROM users WHERE id=? FOR UPDATE"
	permissionDelete     = "DELETE FROM admin_permissions WHERE admin_id=?"
	permissionInsert     = "INSERT INTO admin_permissions(admin_id,permission,granted_at,granted_by) VALUES(?,?,?,?)"
	permissionAudit      = "INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,outcome,after_json,created_at) VALUES(?,?,?,?,?,?, 'succeeded',?,?)"
)

func TestReplacePermissionsCommitsGrantAndAuditTogether(t *testing.T) {
	repository, mock := newMockRepository(t)
	at := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	command := permissionCommand(at)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(permissionRoleSelect)).
		WithArgs(command.AdminID).
		WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("viewer"))
	mock.ExpectExec(regexp.QuoteMeta(permissionDelete)).
		WithArgs(command.AdminID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(permissionInsert)).
		WithArgs(command.AdminID, adminauth.PermLogsRead, at, command.Actor.UserID).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(regexp.QuoteMeta(permissionAudit)).
		WithArgs(command.Actor.UserID, command.Actor.Role, "admin.permission.replace", "admin_permission", command.AdminID, command.Reason, []byte(`{"permissions":["logs:read"]}`), at).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	grants, err := repository.ReplacePermissions(context.Background(), command)
	if err != nil || len(grants) != 1 || grants[0].Permission != adminauth.PermLogsRead {
		t.Fatalf("replace permissions: grants=%#v err=%v", grants, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestReplacePermissionsRollsBackWhenAuditFails(t *testing.T) {
	repository, mock := newMockRepository(t)
	at := time.Date(2026, 8, 28, 12, 5, 0, 0, time.UTC)
	command := permissionCommand(at)
	auditFailure := errors.New("audit unavailable")

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(permissionRoleSelect)).
		WithArgs(command.AdminID).
		WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("viewer"))
	mock.ExpectExec(regexp.QuoteMeta(permissionDelete)).
		WithArgs(command.AdminID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(permissionInsert)).
		WithArgs(command.AdminID, adminauth.PermLogsRead, at, command.Actor.UserID).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(regexp.QuoteMeta(permissionAudit)).
		WithArgs(command.Actor.UserID, command.Actor.Role, "admin.permission.replace", "admin_permission", command.AdminID, command.Reason, sqlmock.AnyArg(), at).
		WillReturnError(auditFailure)
	mock.ExpectRollback()

	if _, err := repository.ReplacePermissions(context.Background(), command); !errors.Is(err, auditFailure) {
		t.Fatalf("expected audit failure, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func permissionCommand(at time.Time) adminauth.ReplacePermissionsCommand {
	return adminauth.ReplacePermissionsCommand{
		AdminID:     "11111111111111111111111111111111",
		Reason:      "授权日志只读权限",
		Permissions: []adminauth.Permission{adminauth.PermLogsRead},
		Actor: adminauth.SettingsActor{
			UserID: "22222222222222222222222222222222",
			Role:   "admin",
		},
		At: at,
	}
}
