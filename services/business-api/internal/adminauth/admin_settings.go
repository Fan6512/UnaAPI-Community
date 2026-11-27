package adminauth

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

var (
	ErrAdminAccountNotFound    = errors.New("admin account not found")
	ErrAdminAccountConflict    = errors.New("admin account version conflict")
	ErrAdminEmailConflict      = errors.New("admin account email conflict")
	ErrLastActiveAdmin         = errors.New("last active admin is protected")
	ErrSelfMutation            = errors.New("admin cannot downgrade or disable self")
	ErrAdminSettingsValidation = errors.New("admin settings validation failed")
)

type AdminAccount struct {
	ID                 string    `json:"id"`
	Email              string    `json:"email"`
	Role               string    `json:"role"`
	Status             string    `json:"status"`
	TokenVersion       int64     `json:"token_version"`
	MustChangePassword bool      `json:"must_change_password"`
	MFAStatus          MFAStatus `json:"mfa_status"`
	MFAVersion         uint64    `json:"mfa_version"`
	CreatedAt          time.Time `json:"created_at"`
}
type SettingsActor struct{ UserID, Role, Assurance, RequestID, IP string }
type CreateAdminCommand struct {
	ID, Email, PasswordHash, Role, Reason string
	Actor                                 SettingsActor
	At                                    time.Time
}
type MutateAdminCommand struct {
	ID, Role, Status, Reason, Action string
	ExpectedTokenVersion             int64
	Actor                            SettingsActor
	At                               time.Time
}
type ChangePasswordCommand struct {
	ID, PasswordHash, Reason string
	ExpectedTokenVersion     int64
	Actor                    SettingsActor
	At                       time.Time
}
type RotateRecoveryCommand struct {
	ID, Reason           string
	ExpectedTokenVersion int64
	ExpectedMFAVersion   uint64
	Generation           uint32
	Codes                []RecoveryCode
	Actor                SettingsActor
	At                   time.Time
}
type ResetMFACommand struct {
	ID, Reason           string
	ExpectedTokenVersion int64
	ExpectedMFAVersion   uint64
	Actor                SettingsActor
	At                   time.Time
}
type SettingsAudit struct {
	Actor                               SettingsActor
	Action, ResourceID, Reason, Outcome string
	ResourceVersion                     uint64
	Before, After                       map[string]any
	At                                  time.Time
}

type AdminAccountRepository interface {
	AccountRepository
	ListAdminAccounts(context.Context) ([]AdminAccount, error)
	CreateAdminAccount(context.Context, CreateAdminCommand) (AdminAccount, error)
	MutateAdminAccount(context.Context, MutateAdminCommand) (AdminAccount, error)
	ChangeAdminPassword(context.Context, ChangePasswordCommand) (AdminAccount, error)
	RotateAdminRecoveryCodes(context.Context, RotateRecoveryCommand) (AdminAccount, error)
	ResetAdminMFA(context.Context, ResetMFACommand) (AdminAccount, error)
	RecordSettingsAudit(context.Context, SettingsAudit) error
}

type AdminSettingsService struct {
	auth       *Service
	repository AdminAccountRepository
	now        func() time.Time
}

func NewAdminSettingsService(auth *Service, repository AdminAccountRepository) (*AdminSettingsService, error) {
	if auth == nil || repository == nil {
		return nil, errors.New("admin settings dependencies are required")
	}
	return &AdminSettingsService{auth: auth, repository: repository, now: time.Now}, nil
}
func (s *AdminSettingsService) List(ctx context.Context) ([]AdminAccount, error) {
	return s.repository.ListAdminAccounts(ctx)
}
func (s *AdminSettingsService) Create(ctx context.Context, actor SettingsActor, email, password, role, reason string) (AdminAccount, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	role = strings.TrimSpace(role)
	reason = strings.TrimSpace(reason)
	command := CreateAdminCommand{Email: email, Role: role, Reason: reason, Actor: actor, At: s.now().UTC()}
	if !adminStepUp(actor) {
		s.auditFailure(ctx, "admin.account.create", "unknown", reason, actor, ErrForbidden, 0)
		return AdminAccount{}, ErrForbidden
	}
	if !validPassword(password) {
		s.auditFailure(ctx, "admin.account.create", "unknown", reason, actor, ErrPasswordPolicy, 0)
		return AdminAccount{}, ErrPasswordPolicy
	}
	if !validAdminEmail(email) || (role != "viewer" && role != "admin") || !validSettingsReason(reason) {
		s.auditFailure(ctx, "admin.account.create", "unknown", reason, actor, ErrAdminSettingsValidation, 0)
		return AdminAccount{}, ErrAdminSettingsValidation
	}
	id, err := randomToken("", 16)
	if err != nil {
		return AdminAccount{}, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.auth.config.BcryptCost)
	if err != nil {
		return AdminAccount{}, err
	}
	command.ID = id
	command.PasswordHash = string(hash)
	value, err := s.repository.CreateAdminAccount(ctx, command)
	if err != nil {
		s.auditFailure(ctx, "admin.account.create", id, reason, actor, err, 0)
	}
	return value, err
}
func (s *AdminSettingsService) Mutate(ctx context.Context, actor SettingsActor, id string, expected int64, role, status, reason string) (AdminAccount, error) {
	id = strings.TrimSpace(id)
	role = strings.TrimSpace(role)
	status = strings.TrimSpace(status)
	reason = strings.TrimSpace(reason)
	action := "admin.account.update"
	if role != "" {
		action = "admin.account.role.update"
	}
	if status != "" {
		action = "admin.account.status.update"
	}
	command := MutateAdminCommand{ID: id, Role: role, Status: status, Reason: reason, Action: action, ExpectedTokenVersion: expected, Actor: actor, At: s.now().UTC()}
	if !adminStepUp(actor) || len(id) != 32 || expected <= 0 || role == "" && status == "" || role != "" && role != "viewer" && role != "admin" || status != "" && status != "active" && status != "suspended" || !validSettingsReason(reason) {
		s.auditFailure(ctx, action, defaultAdminResource(id), reason, actor, ErrAdminSettingsValidation, uint64(maxInt64(expected)))
		return AdminAccount{}, ErrAdminSettingsValidation
	}
	if actor.UserID == id && (role != "" && role != "admin" || status != "" && status != "active") {
		s.auditFailure(ctx, action, id, reason, actor, ErrSelfMutation, uint64(expected))
		return AdminAccount{}, ErrSelfMutation
	}
	value, err := s.repository.MutateAdminAccount(ctx, command)
	if err != nil {
		s.auditFailure(ctx, action, id, reason, actor, err, uint64(expected))
	}
	return value, err
}
func (s *AdminSettingsService) ChangePassword(ctx context.Context, actor SettingsActor, currentPassword, newPassword, reason string) (AdminAccount, error) {
	reason = strings.TrimSpace(reason)
	account, err := s.repository.ByID(ctx, actor.UserID)
	if err != nil {
		return AdminAccount{}, ErrAdminAccountNotFound
	}
	command := ChangePasswordCommand{ID: actor.UserID, Reason: reason, ExpectedTokenVersion: account.TokenVersion, Actor: actor, At: s.now().UTC()}
	if !adminStepUp(actor) {
		s.auditFailure(ctx, "admin.password.change", actor.UserID, reason, actor, ErrForbidden, uint64(account.TokenVersion))
		return AdminAccount{}, ErrForbidden
	}
	if bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte(currentPassword)) != nil {
		s.auditFailure(ctx, "admin.password.change", actor.UserID, reason, actor, ErrInvalidCredentials, uint64(account.TokenVersion))
		return AdminAccount{}, ErrInvalidCredentials
	}
	if !validPassword(newPassword) || bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte(newPassword)) == nil {
		s.auditFailure(ctx, "admin.password.change", actor.UserID, reason, actor, ErrPasswordPolicy, uint64(account.TokenVersion))
		return AdminAccount{}, ErrPasswordPolicy
	}
	if !validSettingsReason(reason) {
		s.auditFailure(ctx, "admin.password.change", actor.UserID, reason, actor, ErrAdminSettingsValidation, uint64(account.TokenVersion))
		return AdminAccount{}, ErrAdminSettingsValidation
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), s.auth.config.BcryptCost)
	if err != nil {
		return AdminAccount{}, err
	}
	command.PasswordHash = string(hash)
	value, err := s.repository.ChangeAdminPassword(ctx, command)
	if err != nil {
		s.auditFailure(ctx, "admin.password.change", actor.UserID, reason, actor, err, uint64(account.TokenVersion))
	}
	return value, err
}
func (s *AdminSettingsService) RotateRecovery(ctx context.Context, actor SettingsActor, reason string) ([]string, AdminAccount, error) {
	reason = strings.TrimSpace(reason)
	account, err := s.repository.ByID(ctx, actor.UserID)
	if err != nil {
		return nil, AdminAccount{}, ErrAdminAccountNotFound
	}
	credential, err := s.auth.mfa.ByUserID(ctx, actor.UserID)
	if err != nil || credential.Status != MFAStatusActive {
		return nil, AdminAccount{}, ErrMFANotConfigured
	}
	if !adminStepUp(actor) || !validSettingsReason(reason) {
		s.auditFailure(ctx, "admin.recovery.rotate", actor.UserID, reason, actor, ErrForbidden, uint64(account.TokenVersion))
		return nil, AdminAccount{}, ErrForbidden
	}
	generation := credential.RecoveryGeneration + 1
	raw, codes, err := s.auth.recoveryCodes(actor.UserID, generation)
	if err != nil {
		return nil, AdminAccount{}, err
	}
	value, err := s.repository.RotateAdminRecoveryCodes(ctx, RotateRecoveryCommand{ID: actor.UserID, Reason: reason, ExpectedTokenVersion: account.TokenVersion, ExpectedMFAVersion: credential.Version, Generation: generation, Codes: codes, Actor: actor, At: s.now().UTC()})
	if err != nil {
		s.auditFailure(ctx, "admin.recovery.rotate", actor.UserID, reason, actor, err, uint64(account.TokenVersion))
		return nil, AdminAccount{}, err
	}
	return raw, value, nil
}
func (s *AdminSettingsService) ResetMFA(ctx context.Context, actor SettingsActor, id string, expectedToken int64, expectedMFA uint64, reason string) (AdminAccount, error) {
	id = strings.TrimSpace(id)
	reason = strings.TrimSpace(reason)
	if !adminStepUp(actor) || len(id) != 32 || expectedToken <= 0 || expectedMFA == 0 || !validSettingsReason(reason) {
		s.auditFailure(ctx, "admin.mfa.reset", defaultAdminResource(id), reason, actor, ErrAdminSettingsValidation, uint64(maxInt64(expectedToken)))
		return AdminAccount{}, ErrAdminSettingsValidation
	}
	value, err := s.repository.ResetAdminMFA(ctx, ResetMFACommand{ID: id, Reason: reason, ExpectedTokenVersion: expectedToken, ExpectedMFAVersion: expectedMFA, Actor: actor, At: s.now().UTC()})
	if err != nil {
		s.auditFailure(ctx, "admin.mfa.reset", id, reason, actor, err, uint64(expectedToken))
	}
	return value, err
}
func (s *AdminSettingsService) auditFailure(ctx context.Context, action, id, reason string, actor SettingsActor, cause error, version uint64) {
	outcome := "rejected"
	if !errors.Is(cause, ErrForbidden) && !errors.Is(cause, ErrInvalidCredentials) && !errors.Is(cause, ErrAdminAccountNotFound) && !errors.Is(cause, ErrAdminAccountConflict) && !errors.Is(cause, ErrAdminEmailConflict) && !errors.Is(cause, ErrLastActiveAdmin) && !errors.Is(cause, ErrSelfMutation) && !errors.Is(cause, ErrMFANotConfigured) && !errors.Is(cause, ErrAdminSettingsValidation) && !errors.Is(cause, ErrPasswordPolicy) {
		outcome = "failed"
	}
	_ = s.repository.RecordSettingsAudit(ctx, SettingsAudit{Actor: actor, Action: action, ResourceID: id, Reason: reason, Outcome: outcome, ResourceVersion: version, Before: map[string]any{}, After: map[string]any{"error_code": settingsErrorCode(cause)}, At: s.now().UTC()})
}
func adminStepUp(actor SettingsActor) bool {
	return actor.Role == "admin" && actor.Assurance == string(AssuranceStepUp)
}
func validAdminEmail(value string) bool {
	parsed, err := mail.ParseAddress(value)
	return err == nil && strings.EqualFold(parsed.Address, value) && len(value) <= 254
}
func validSettingsReason(value string) bool { n := len([]rune(value)); return n >= 2 && n <= 500 }
func defaultAdminResource(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}
func maxInt64(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

func settingsErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrSelfMutation):
		return "forbidden"
	case errors.Is(err, ErrInvalidCredentials):
		return "invalid_credentials"
	case errors.Is(err, ErrPasswordPolicy):
		return "password_policy"
	case errors.Is(err, ErrAdminSettingsValidation):
		return "validation_error"
	case errors.Is(err, ErrAdminAccountNotFound):
		return "not_found"
	case errors.Is(err, ErrAdminAccountConflict), errors.Is(err, ErrMFAConflict):
		return "version_conflict"
	case errors.Is(err, ErrAdminEmailConflict):
		return "email_conflict"
	case errors.Is(err, ErrLastActiveAdmin):
		return "last_active_admin"
	case errors.Is(err, ErrMFANotConfigured):
		return "mfa_not_configured"
	default:
		return "internal_error"
	}
}
