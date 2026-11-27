package adminauth

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"
)

// MemoryStore 只用于测试和非生产开发，生产环境必须使用 MySQL + Redis。
type MemoryStore struct {
	mu             sync.Mutex
	Accounts       map[string]Account
	EmailIndex     map[string]string
	Credentials    map[string]MFACredential
	Codes          map[string]RecoveryCode
	Challenges     map[string]Challenge
	Sessions       map[string]RefreshSession
	SettingsAudits []SettingsAudit
	Permissions    map[string]map[Permission]PermissionGrant
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{Accounts: map[string]Account{}, EmailIndex: map[string]string{}, Credentials: map[string]MFACredential{}, Codes: map[string]RecoveryCode{}, Challenges: map[string]Challenge{}, Sessions: map[string]RefreshSession{}, Permissions: map[string]map[Permission]PermissionGrant{}}
}
func (s *MemoryStore) AddAccount(value Account) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Accounts[value.ID] = value
	s.EmailIndex[value.Email] = value.ID
}
func (s *MemoryStore) ByEmail(_ context.Context, email string) (Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.EmailIndex[email]
	if !ok {
		return Account{}, ErrInvalidCredentials
	}
	return s.Accounts[id], nil
}
func (s *MemoryStore) ByID(_ context.Context, id string) (Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.Accounts[id]
	if !ok {
		return Account{}, ErrInvalidCredentials
	}
	return value, nil
}
func (s *MemoryStore) UpdateInitialPassword(_ context.Context, id, hash string, _ time.Time) (Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.Accounts[id]
	if !ok {
		return Account{}, ErrInvalidCredentials
	}
	value.PasswordHash, value.MustChangePassword, value.TokenVersion = hash, false, value.TokenVersion+1
	s.Accounts[id] = value
	return value, nil
}
func (s *MemoryStore) ByUserID(_ context.Context, id string) (MFACredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.Credentials[id]
	if !ok {
		return MFACredential{}, ErrMFANotConfigured
	}
	return value, nil
}
func (s *MemoryStore) SaveEnrollment(_ context.Context, value MFACredential, codes []RecoveryCode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Credentials[value.UserID] = value
	for _, code := range codes {
		s.Codes[codeKey(code.UserID, code.Generation, code.CodeHash)] = code
	}
	return nil
}
func (s *MemoryStore) Activate(_ context.Context, id string, expected uint64, step int64, at time.Time) (MFACredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.Credentials[id]
	if !ok {
		return MFACredential{}, ErrMFANotConfigured
	}
	if value.Version != expected {
		return MFACredential{}, ErrMFAConflict
	}
	value.Status, value.LastAcceptedTimestep, value.EnabledAt, value.Version, value.UpdatedAt = MFAStatusActive, &step, &at, value.Version+1, at
	s.Credentials[id] = value
	return value, nil
}
func (s *MemoryStore) AcceptTimestep(_ context.Context, id string, expected uint64, step int64, at time.Time) (MFACredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.Credentials[id]
	if !ok {
		return MFACredential{}, ErrMFANotConfigured
	}
	if value.Version != expected {
		return MFACredential{}, ErrMFAConflict
	}
	if value.LastAcceptedTimestep != nil && step <= *value.LastAcceptedTimestep {
		return MFACredential{}, ErrMFAReplay
	}
	value.LastAcceptedTimestep, value.Version, value.UpdatedAt = &step, value.Version+1, at
	s.Credentials[id] = value
	return value, nil
}
func (s *MemoryStore) ConsumeRecoveryCode(_ context.Context, id string, generation uint32, hash string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := codeKey(id, generation, hash)
	value, ok := s.Codes[key]
	if !ok || value.UsedAt != nil {
		return ErrRecoveryCodeUsed
	}
	value.UsedAt = &at
	s.Codes[key] = value
	return nil
}
func (s *MemoryStore) ReplaceRecoveryCodes(_ context.Context, id string, expected uint64, generation uint32, codes []RecoveryCode, at time.Time) (MFACredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.Credentials[id]
	if !ok {
		return MFACredential{}, ErrMFANotConfigured
	}
	if value.Version != expected {
		return MFACredential{}, ErrMFAConflict
	}
	for key, code := range s.Codes {
		if code.UserID == id {
			delete(s.Codes, key)
		}
	}
	for _, code := range codes {
		s.Codes[codeKey(code.UserID, code.Generation, code.CodeHash)] = code
	}
	value.RecoveryGeneration, value.Version, value.UpdatedAt = generation, value.Version+1, at
	s.Credentials[id] = value
	return value, nil
}
func (s *MemoryStore) Disable(_ context.Context, id string, expected uint64, at time.Time) (MFACredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.Credentials[id]
	if !ok {
		return MFACredential{}, ErrMFANotConfigured
	}
	if value.Version != expected {
		return MFACredential{}, ErrMFAConflict
	}
	value.Status, value.Version, value.UpdatedAt = MFAStatusDisabled, value.Version+1, at
	s.Credentials[id] = value
	return value, nil
}
func (s *MemoryStore) SaveChallenge(_ context.Context, value Challenge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Challenges[value.TokenHash] = value
	return nil
}
func (s *MemoryStore) ByChallengeHash(_ context.Context, hash string) (Challenge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.Challenges[hash]
	if !ok {
		return Challenge{}, ErrChallengeInvalid
	}
	return value, nil
}
func (s *MemoryStore) ConsumeChallenge(_ context.Context, hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.Challenges[hash]; !ok {
		return ErrChallengeInvalid
	}
	delete(s.Challenges, hash)
	return nil
}
func (s *MemoryStore) SaveSession(_ context.Context, value RefreshSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Sessions[value.TokenHash] = value
	return nil
}
func (s *MemoryStore) ByRefreshHash(_ context.Context, hash string) (RefreshSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.Sessions[hash]
	if !ok {
		return RefreshSession{}, ErrRefreshInvalid
	}
	return value, nil
}
func (s *MemoryStore) RotateSession(_ context.Context, old string, next RefreshSession, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.Sessions[old]
	if !ok || value.RevokedAt != nil {
		return ErrRefreshReused
	}
	value.RevokedAt = &at
	s.Sessions[old] = value
	s.Sessions[next.TokenHash] = next
	return nil
}
func (s *MemoryStore) RevokeSession(_ context.Context, hash string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.Sessions[hash]
	if !ok {
		return errors.New("session not found")
	}
	value.RevokedAt = &at
	s.Sessions[hash] = value
	return nil
}
func codeKey(id string, generation uint32, hash string) string {
	return id + ":" + strconv.FormatUint(uint64(generation), 10) + ":" + hash
}
