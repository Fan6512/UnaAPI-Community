package adminauth

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
)

type Permission string

const (
	PermMetricsRead        Permission = "metrics:read"
	PermLogsRead           Permission = "logs:read"
	PermUserRead           Permission = "user:read"
	PermUserManage         Permission = "user:manage"
	PermBillingRead        Permission = "billing:read"
	PermBillingAdjust      Permission = "billing:adjust"
	PermChannelRead        Permission = "channel:read"
	PermChannelOperate     Permission = "channel:operate"
	PermChannelSecretRead  Permission = "channel:secret:read"
	PermChannelSecretWrite Permission = "channel:secret:write"
	PermPricingWrite       Permission = "pricing:write"
	PermModelManage        Permission = "model:manage"
	PermRiskWrite          Permission = "risk:write"
	PermAdminManage        Permission = "admin:manage"
)

var knownPermissions = map[Permission]struct{}{PermMetricsRead: {}, PermLogsRead: {}, PermUserRead: {}, PermUserManage: {}, PermBillingRead: {}, PermBillingAdjust: {}, PermChannelRead: {}, PermChannelOperate: {}, PermChannelSecretRead: {}, PermChannelSecretWrite: {}, PermPricingWrite: {}, PermModelManage: {}, PermRiskWrite: {}, PermAdminManage: {}}

var viewerPermissions = map[Permission]struct{}{PermMetricsRead: {}, PermLogsRead: {}, PermUserRead: {}, PermBillingRead: {}, PermChannelRead: {}}

func IsKnownPermission(value Permission) bool { _, ok := knownPermissions[value]; return ok }

type PermissionGrant struct {
	Permission Permission `json:"permission"`
	GrantedAt  time.Time  `json:"granted_at"`
	GrantedBy  string     `json:"granted_by"`
}
type ReplacePermissionsCommand struct {
	AdminID     string
	Reason      string
	Permissions []Permission
	Actor       SettingsActor
	At          time.Time
}
type PermissionRepository interface {
	ListPermissions(context.Context, string) ([]PermissionGrant, error)
	ReplacePermissions(context.Context, ReplacePermissionsCommand) ([]PermissionGrant, error)
}

func HasPermission(ctx context.Context, repository PermissionRepository, principal Principal, permission Permission) bool {
	if principal.Role == "admin" {
		return IsKnownPermission(permission)
	}
	if principal.Role != "viewer" || repository == nil || !IsKnownPermission(permission) {
		return false
	}
	if _, ok := viewerPermissions[permission]; !ok {
		return false
	}
	grants, err := repository.ListPermissions(ctx, principal.UserID)
	if err != nil {
		return false
	}
	for _, grant := range grants {
		if grant.Permission == permission {
			return true
		}
	}
	return false
}
func normalizePermissions(items []Permission) ([]Permission, bool) {
	unique := map[Permission]struct{}{}
	for _, item := range items {
		item = Permission(strings.TrimSpace(string(item)))
		if !IsKnownPermission(item) {
			return nil, false
		}
		if _, ok := viewerPermissions[item]; !ok {
			return nil, false
		}
		unique[item] = struct{}{}
	}
	values := make([]Permission, 0, len(unique))
	for item := range unique {
		values = append(values, item)
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	return values, true
}
func (s *MemoryStore) ListPermissions(_ context.Context, id string) ([]PermissionGrant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	grants := s.Permissions[id]
	values := make([]PermissionGrant, 0, len(grants))
	for _, grant := range grants {
		values = append(values, grant)
	}
	sort.Slice(values, func(i, j int) bool { return values[i].Permission < values[j].Permission })
	return values, nil
}
func (s *MemoryStore) ReplacePermissions(_ context.Context, command ReplacePermissionsCommand) ([]PermissionGrant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	account, ok := s.Accounts[command.AdminID]
	if !ok || account.Role != "viewer" {
		return nil, ErrAdminAccountNotFound
	}
	permissions, ok := normalizePermissions(command.Permissions)
	if !ok {
		return nil, ErrAdminSettingsValidation
	}
	grants := map[Permission]PermissionGrant{}
	values := make([]PermissionGrant, 0, len(permissions))
	for _, permission := range permissions {
		grant := PermissionGrant{Permission: permission, GrantedAt: command.At, GrantedBy: command.Actor.UserID}
		grants[permission] = grant
		values = append(values, grant)
	}
	s.Permissions[command.AdminID] = grants
	s.SettingsAudits = append(s.SettingsAudits, SettingsAudit{Actor: command.Actor, Action: "admin.permission.replace", ResourceID: command.AdminID, Reason: command.Reason, Outcome: "succeeded", After: map[string]any{"permissions": permissions}, At: command.At})
	return values, nil
}

// ReplacePermissions 仅允许完成 Step-up 的 admin 更新 viewer 授权，并由仓储将授权和审计写入同一事务。
func (s *AdminSettingsService) ReplacePermissions(ctx context.Context, actor SettingsActor, id, reason string, permissions []Permission) ([]PermissionGrant, error) {
	id, reason = strings.TrimSpace(id), strings.TrimSpace(reason)
	if !adminStepUp(actor) || len(id) != 32 || !validSettingsReason(reason) {
		return nil, ErrForbidden
	}
	values, ok := normalizePermissions(permissions)
	if !ok {
		return nil, ErrAdminSettingsValidation
	}
	repository, ok := s.repository.(PermissionRepository)
	if !ok {
		return nil, errors.New("admin permission repository is unavailable")
	}
	return repository.ReplacePermissions(ctx, ReplacePermissionsCommand{AdminID: id, Reason: reason, Permissions: values, Actor: actor, At: s.now().UTC()})
}
