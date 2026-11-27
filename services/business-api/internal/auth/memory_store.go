package auth

import (
	"context"
	"sync"
	"time"
)

type MemoryStore struct {
	mu                    sync.RWMutex
	users                 map[string]User
	emails                map[string]string
	sessions              map[string]RefreshSession
	outbox                []OutboxEvent
	emailChallenges       map[string]EmailVerificationChallenge
	emailCooldowns        map[string]time.Time
	emailLockouts         map[string]time.Time
	passwordResets        map[string]PasswordResetChallenge
	passwordResetActive   map[string]string
	passwordResetCooldown map[string]time.Time
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		users: make(map[string]User), emails: make(map[string]string),
		sessions: make(map[string]RefreshSession), outbox: make([]OutboxEvent, 0),
		emailChallenges: make(map[string]EmailVerificationChallenge), emailCooldowns: make(map[string]time.Time), emailLockouts: make(map[string]time.Time),
		passwordResets: make(map[string]PasswordResetChallenge), passwordResetActive: make(map[string]string), passwordResetCooldown: make(map[string]time.Time),
	}
}

func (s *MemoryStore) CreateWithOutbox(_ context.Context, user User, events ...OutboxEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.emails[user.Email]; exists {
		return ErrEmailExists
	}
	s.users[user.ID] = user
	s.emails[user.Email] = user.ID
	s.outbox = append(s.outbox, events...)
	return nil
}

func (s *MemoryStore) ByEmail(_ context.Context, email string) (User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.emails[email]
	if !ok {
		return User{}, ErrNotFound
	}
	return s.users[id], nil
}
func (s *MemoryStore) ByID(_ context.Context, id string) (User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	user, ok := s.users[id]
	if !ok {
		return User{}, ErrNotFound
	}
	return user, nil
}
func (s *MemoryStore) UpdatePassword(_ context.Context, userID, passwordHash string, _ time.Time) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, ok := s.users[userID]
	if !ok {
		return User{}, ErrNotFound
	}
	user.PasswordHash = passwordHash
	user.TokenVersion++
	s.users[userID] = user
	return user, nil
}

func (s *MemoryStore) Save(_ context.Context, session RefreshSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[session.TokenHash] = session
	return nil
}
func (s *MemoryStore) ByHash(_ context.Context, hash string) (RefreshSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	value, ok := s.sessions[hash]
	if !ok {
		return RefreshSession{}, ErrNotFound
	}
	return value, nil
}
func (s *MemoryStore) Rotate(_ context.Context, oldHash string, next RefreshSession, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.sessions[oldHash]
	if !ok {
		return ErrInvalidToken
	}
	if current.RevokedAt != nil {
		for key, value := range s.sessions {
			if value.FamilyID == current.FamilyID {
				stamp := at
				value.RevokedAt = &stamp
				s.sessions[key] = value
			}
		}
		return ErrRefreshReused
	}
	if !at.Before(current.ExpiresAt) {
		return ErrInvalidToken
	}
	stamp := at
	current.RevokedAt = &stamp
	s.sessions[oldHash] = current
	s.sessions[next.TokenHash] = next
	return nil
}
func (s *MemoryStore) Revoke(_ context.Context, hash string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.sessions[hash]
	if !ok {
		return ErrNotFound
	}
	value.RevokedAt = &at
	s.sessions[hash] = value
	return nil
}
func (s *MemoryStore) RevokeFamily(_ context.Context, familyID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, value := range s.sessions {
		if value.FamilyID == familyID {
			stamp := at
			value.RevokedAt = &stamp
			s.sessions[key] = value
		}
	}
	return nil
}

func (s *MemoryStore) SaveEmailVerification(_ context.Context, challenge EmailVerificationChallenge, cooldown time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if until, ok := s.emailLockouts[challenge.Email]; ok && until.After(now) {
		return ErrVerifyCodeLocked
	}
	if until, ok := s.emailCooldowns[challenge.Email]; ok && until.After(now) {
		return ErrRateLimited
	}
	s.emailChallenges[challenge.Email] = challenge
	s.emailCooldowns[challenge.Email] = now.Add(cooldown)
	return nil
}

func (s *MemoryStore) ConsumeEmailVerification(_ context.Context, email, codeHash string, at time.Time, lockout time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if until, ok := s.emailLockouts[email]; ok && until.After(at) {
		return ErrVerifyCodeLocked
	}
	delete(s.emailLockouts, email)
	challenge, ok := s.emailChallenges[email]
	if !ok || !challenge.ExpiresAt.After(at) {
		delete(s.emailChallenges, email)
		return ErrInvalidVerifyCode
	}
	if challenge.AttemptsRemaining <= 0 {
		delete(s.emailChallenges, email)
		s.emailLockouts[email] = at.Add(lockout)
		return ErrVerifyCodeLocked
	}
	if challenge.CodeHash != codeHash {
		challenge.AttemptsRemaining--
		if challenge.AttemptsRemaining <= 0 {
			delete(s.emailChallenges, email)
			s.emailLockouts[email] = at.Add(lockout)
			return ErrVerifyCodeLocked
		}
		s.emailChallenges[email] = challenge
		return ErrInvalidVerifyCode
	}
	delete(s.emailChallenges, email)
	delete(s.emailCooldowns, email)
	return nil
}

func (s *MemoryStore) DeleteEmailVerification(_ context.Context, email string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.emailChallenges, email)
	delete(s.emailCooldowns, email)
	return nil
}

func (s *MemoryStore) SavePasswordReset(_ context.Context, challenge PasswordResetChallenge, cooldown time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if until, ok := s.passwordResetCooldown[challenge.Email]; ok && until.After(now) {
		return ErrRateLimited
	}
	if previous, ok := s.passwordResetActive[challenge.Email]; ok {
		delete(s.passwordResets, previous)
	}
	s.passwordResets[challenge.TokenHash] = challenge
	s.passwordResetActive[challenge.Email] = challenge.TokenHash
	s.passwordResetCooldown[challenge.Email] = now.Add(cooldown)
	return nil
}

func (s *MemoryStore) ConsumePasswordReset(_ context.Context, tokenHash string, at time.Time) (PasswordResetChallenge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	challenge, ok := s.passwordResets[tokenHash]
	if !ok || !challenge.ExpiresAt.After(at) {
		delete(s.passwordResets, tokenHash)
		return PasswordResetChallenge{}, ErrInvalidResetToken
	}
	delete(s.passwordResets, tokenHash)
	if s.passwordResetActive[challenge.Email] == tokenHash {
		delete(s.passwordResetActive, challenge.Email)
	}
	return challenge, nil
}

func (s *MemoryStore) DeletePasswordReset(_ context.Context, tokenHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	challenge, ok := s.passwordResets[tokenHash]
	delete(s.passwordResets, tokenHash)
	if ok && s.passwordResetActive[challenge.Email] == tokenHash {
		delete(s.passwordResetActive, challenge.Email)
	}
	if ok {
		delete(s.passwordResetCooldown, challenge.Email)
	}
	return nil
}

var _ VerificationRepository = (*MemoryStore)(nil)
