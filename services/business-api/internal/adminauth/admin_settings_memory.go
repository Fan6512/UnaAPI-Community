package adminauth

import "context"

func (s *MemoryStore) ListAdminAccounts(_ context.Context) ([]AdminAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]AdminAccount, 0)
	for _, account := range s.Accounts {
		if account.Role != "viewer" && account.Role != "admin" {
			continue
		}
		items = append(items, s.projectAdminAccount(account))
	}
	return items, nil
}
func (s *MemoryStore) CreateAdminAccount(_ context.Context, command CreateAdminCommand) (AdminAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.EmailIndex[command.Email]; exists {
		return AdminAccount{}, ErrAdminEmailConflict
	}
	account := Account{ID: command.ID, Email: command.Email, PasswordHash: command.PasswordHash, Role: command.Role, Status: "active", TokenVersion: 1, MustChangePassword: true}
	s.Accounts[account.ID] = account
	s.EmailIndex[account.Email] = account.ID
	s.SettingsAudits = append(s.SettingsAudits, SettingsAudit{Actor: command.Actor, Action: "admin.account.create", ResourceID: command.ID, Reason: command.Reason, Outcome: "succeeded", ResourceVersion: 1, At: command.At})
	return s.projectAdminAccount(account), nil
}
func (s *MemoryStore) MutateAdminAccount(_ context.Context, command MutateAdminCommand) (AdminAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	account, ok := s.Accounts[command.ID]
	if !ok || account.Role != "viewer" && account.Role != "admin" {
		return AdminAccount{}, ErrAdminAccountNotFound
	}
	if account.TokenVersion != command.ExpectedTokenVersion {
		return AdminAccount{}, ErrAdminAccountConflict
	}
	nextRole, nextStatus := account.Role, account.Status
	if command.Role != "" {
		nextRole = command.Role
	}
	if command.Status != "" {
		nextStatus = command.Status
	}
	if command.Actor.UserID == command.ID && (nextRole != "admin" || nextStatus != "active") {
		return AdminAccount{}, ErrSelfMutation
	}
	if account.Role == "admin" && account.Status == "active" && (nextRole != "admin" || nextStatus != "active") {
		count := 0
		for _, candidate := range s.Accounts {
			if candidate.Role == "admin" && candidate.Status == "active" {
				count++
			}
		}
		if count <= 1 {
			return AdminAccount{}, ErrLastActiveAdmin
		}
	}
	account.Role = nextRole
	account.Status = nextStatus
	account.TokenVersion++
	s.Accounts[account.ID] = account
	s.SettingsAudits = append(s.SettingsAudits, SettingsAudit{Actor: command.Actor, Action: command.Action, ResourceID: command.ID, Reason: command.Reason, Outcome: "succeeded", ResourceVersion: uint64(account.TokenVersion), At: command.At})
	return s.projectAdminAccount(account), nil
}
func (s *MemoryStore) ChangeAdminPassword(_ context.Context, command ChangePasswordCommand) (AdminAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	account, ok := s.Accounts[command.ID]
	if !ok {
		return AdminAccount{}, ErrAdminAccountNotFound
	}
	if account.TokenVersion != command.ExpectedTokenVersion {
		return AdminAccount{}, ErrAdminAccountConflict
	}
	account.PasswordHash = command.PasswordHash
	account.MustChangePassword = false
	account.TokenVersion++
	s.Accounts[account.ID] = account
	s.SettingsAudits = append(s.SettingsAudits, SettingsAudit{Actor: command.Actor, Action: "admin.password.change", ResourceID: command.ID, Reason: command.Reason, Outcome: "succeeded", ResourceVersion: uint64(account.TokenVersion), At: command.At})
	return s.projectAdminAccount(account), nil
}
func (s *MemoryStore) RotateAdminRecoveryCodes(_ context.Context, command RotateRecoveryCommand) (AdminAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	account, ok := s.Accounts[command.ID]
	if !ok {
		return AdminAccount{}, ErrAdminAccountNotFound
	}
	credential, ok := s.Credentials[command.ID]
	if !ok || credential.Status != MFAStatusActive {
		return AdminAccount{}, ErrMFANotConfigured
	}
	if account.TokenVersion != command.ExpectedTokenVersion {
		return AdminAccount{}, ErrAdminAccountConflict
	}
	if credential.Version != command.ExpectedMFAVersion {
		return AdminAccount{}, ErrMFAConflict
	}
	for key, code := range s.Codes {
		if code.UserID == command.ID {
			delete(s.Codes, key)
		}
	}
	for _, code := range command.Codes {
		s.Codes[code.ID] = code
	}
	credential.RecoveryGeneration = command.Generation
	credential.Version++
	credential.UpdatedAt = command.At
	s.Credentials[command.ID] = credential
	account.TokenVersion++
	s.Accounts[account.ID] = account
	s.SettingsAudits = append(s.SettingsAudits, SettingsAudit{Actor: command.Actor, Action: "admin.recovery.rotate", ResourceID: command.ID, Reason: command.Reason, Outcome: "succeeded", ResourceVersion: uint64(account.TokenVersion), At: command.At})
	return s.projectAdminAccount(account), nil
}
func (s *MemoryStore) ResetAdminMFA(_ context.Context, command ResetMFACommand) (AdminAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	account, ok := s.Accounts[command.ID]
	if !ok {
		return AdminAccount{}, ErrAdminAccountNotFound
	}
	credential, ok := s.Credentials[command.ID]
	if !ok {
		return AdminAccount{}, ErrMFANotConfigured
	}
	if account.TokenVersion != command.ExpectedTokenVersion {
		return AdminAccount{}, ErrAdminAccountConflict
	}
	if credential.Version != command.ExpectedMFAVersion {
		return AdminAccount{}, ErrMFAConflict
	}
	credential.Status = MFAStatusDisabled
	credential.LastAcceptedTimestep = nil
	credential.EnabledAt = nil
	credential.Version++
	credential.UpdatedAt = command.At
	s.Credentials[command.ID] = credential
	for key, code := range s.Codes {
		if code.UserID == command.ID {
			delete(s.Codes, key)
		}
	}
	account.TokenVersion++
	s.Accounts[account.ID] = account
	s.SettingsAudits = append(s.SettingsAudits, SettingsAudit{Actor: command.Actor, Action: "admin.mfa.reset", ResourceID: command.ID, Reason: command.Reason, Outcome: "succeeded", ResourceVersion: uint64(account.TokenVersion), At: command.At})
	return s.projectAdminAccount(account), nil
}
func (s *MemoryStore) RecordSettingsAudit(_ context.Context, a SettingsAudit) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SettingsAudits = append(s.SettingsAudits, a)
	return nil
}
func (s *MemoryStore) projectAdminAccount(account Account) AdminAccount {
	credential, ok := s.Credentials[account.ID]
	status, version := MFAStatusDisabled, uint64(0)
	if ok {
		status, version = credential.Status, credential.Version
	}
	return AdminAccount{ID: account.ID, Email: account.Email, Role: account.Role, Status: account.Status, TokenVersion: account.TokenVersion, MustChangePassword: account.MustChangePassword, MFAStatus: status, MFAVersion: version}
}
