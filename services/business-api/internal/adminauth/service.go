package adminauth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/golang-jwt/jwt/v5"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

type Config struct {
	Issuer        string
	JWTSecret     []byte
	ChallengeHMAC []byte
	RecoveryHMAC  []byte
	Keyring       secretbox.Keyring
	AccessTTL     time.Duration
	RefreshTTL    time.Duration
	ChallengeTTL  time.Duration
	StepUpTTL     time.Duration
	BcryptCost    int
	Now           func() time.Time
}

type Service struct {
	accounts AccountRepository
	mfa      Repository
	state    StateRepository
	config   Config
}

type adminClaims struct {
	Email           string    `json:"email"`
	Role            string    `json:"role"`
	TokenVersion    int64     `json:"token_version"`
	Assurance       Assurance `json:"assurance"`
	AuthenticatedAt int64     `json:"auth_time"`
	jwt.RegisteredClaims
}

type mfaEnvelope struct {
	ContractVersion string `json:"contract_version"`
	KEKVersion      string `json:"kek_version"`
	Nonce           []byte `json:"nonce"`
	Ciphertext      []byte `json:"ciphertext"`
}

func NewService(accounts AccountRepository, mfa Repository, state StateRepository, config Config) (*Service, error) {
	if accounts == nil || mfa == nil || state == nil || len(config.JWTSecret) < 32 || len(config.ChallengeHMAC) < 32 || len(config.RecoveryHMAC) < 32 || config.Keyring.CurrentVersion() == "" {
		return nil, errors.New("invalid admin auth configuration")
	}
	if config.Issuer == "" {
		config.Issuer = "unaapi-admin"
	}
	if config.AccessTTL <= 0 {
		config.AccessTTL = 10 * time.Minute
	}
	if config.RefreshTTL <= 0 {
		config.RefreshTTL = 12 * time.Hour
	}
	if config.ChallengeTTL <= 0 {
		config.ChallengeTTL = 5 * time.Minute
	}
	if config.StepUpTTL <= 0 {
		config.StepUpTTL = 5 * time.Minute
	}
	if config.BcryptCost == 0 {
		config.BcryptCost = 12
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	return &Service{accounts: accounts, mfa: mfa, state: state, config: config}, nil
}

// Login 只建立短期 challenge，不在密码校验后直接签发管理会话。
func (s *Service) Login(ctx context.Context, email, password string) (LoginChallenge, error) {
	account, err := s.accounts.ByEmail(ctx, strings.ToLower(strings.TrimSpace(email)))
	if err != nil || account.Status != "active" || (account.Role != "viewer" && account.Role != "admin") || bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte(password)) != nil {
		return LoginChallenge{}, ErrInvalidCredentials
	}
	stage := ChallengePasswordChange
	if !account.MustChangePassword {
		stage, err = s.nextMFAStage(ctx, account.ID)
		if err != nil {
			return LoginChallenge{}, err
		}
	}
	return s.newChallenge(ctx, account.ID, stage)
}

func (s *Service) ChangeInitialPassword(ctx context.Context, rawChallenge, password string) (LoginChallenge, error) {
	challenge, err := s.challenge(ctx, rawChallenge, ChallengePasswordChange)
	if err != nil {
		return LoginChallenge{}, err
	}
	if !validPassword(password) {
		return LoginChallenge{}, ErrPasswordPolicy
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.config.BcryptCost)
	if err != nil {
		return LoginChallenge{}, err
	}
	if err := s.state.ConsumeChallenge(ctx, challenge.TokenHash); err != nil {
		return LoginChallenge{}, ErrChallengeInvalid
	}
	account, err := s.accounts.UpdateInitialPassword(ctx, challenge.UserID, string(hash), s.now())
	if err != nil {
		s.restoreChallenge(ctx, challenge)
		return LoginChallenge{}, err
	}
	stage, err := s.nextMFAStage(ctx, account.ID)
	if err != nil {
		return LoginChallenge{}, err
	}
	return s.newChallenge(ctx, account.ID, stage)
}

func (s *Service) BeginEnrollment(ctx context.Context, rawChallenge string) (Enrollment, error) {
	challenge, err := s.challenge(ctx, rawChallenge, ChallengeMFAEnrollment)
	if err != nil {
		return Enrollment{}, err
	}
	account, err := s.accounts.ByID(ctx, challenge.UserID)
	if err != nil {
		return Enrollment{}, ErrChallengeInvalid
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "UnaAPI", AccountName: account.Email, Period: 30, SecretSize: 20, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	if err != nil {
		return Enrollment{}, err
	}
	envelope, err := s.sealSecret(account.ID, key.Secret())
	if err != nil {
		return Enrollment{}, err
	}
	now := s.now()
	if err := s.mfa.SaveEnrollment(ctx, MFACredential{UserID: account.ID, Status: MFAStatusPending, SecretEnvelope: envelope, SecretKEKVersion: s.config.Keyring.CurrentVersion(), SecretFingerprint: s.hmacHex(s.config.RecoveryHMAC, []byte(key.Secret())), RecoveryGeneration: 1, Version: 1, CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		return Enrollment{}, err
	}
	return Enrollment{Secret: key.Secret(), URI: key.URL()}, nil
}

func (s *Service) ConfirmEnrollment(ctx context.Context, rawChallenge, code string) (TokenPair, []string, error) {
	challenge, err := s.challenge(ctx, rawChallenge, ChallengeMFAEnrollment)
	if err != nil {
		return TokenPair{}, nil, err
	}
	credential, err := s.mfa.ByUserID(ctx, challenge.UserID)
	if err != nil || credential.Status != MFAStatusPending {
		return TokenPair{}, nil, ErrMFANotConfigured
	}
	timestep, err := s.verifyTOTP(credential, code)
	if err != nil {
		return TokenPair{}, nil, err
	}
	rawCodes, codes, err := s.recoveryCodes(challenge.UserID, credential.RecoveryGeneration)
	if err != nil {
		return TokenPair{}, nil, err
	}
	if err := s.state.ConsumeChallenge(ctx, challenge.TokenHash); err != nil {
		return TokenPair{}, nil, ErrChallengeInvalid
	}
	updated, err := s.mfa.ReplaceRecoveryCodes(ctx, challenge.UserID, credential.Version, credential.RecoveryGeneration, codes, s.now())
	if err != nil {
		s.restoreChallenge(ctx, challenge)
		return TokenPair{}, nil, err
	}
	if _, err := s.mfa.Activate(ctx, challenge.UserID, updated.Version, timestep, s.now()); err != nil {
		s.restoreChallenge(ctx, challenge)
		return TokenPair{}, nil, err
	}
	pair, err := s.issuePair(ctx, challenge.UserID, "", s.now())
	return pair, rawCodes, err
}

func (s *Service) VerifyMFA(ctx context.Context, rawChallenge, code string, recovery bool) (TokenPair, error) {
	challenge, err := s.challenge(ctx, rawChallenge, ChallengeMFAVerification)
	if err != nil {
		return TokenPair{}, err
	}
	credential, err := s.mfa.ByUserID(ctx, challenge.UserID)
	if err != nil || credential.Status != MFAStatusActive {
		return TokenPair{}, ErrMFANotConfigured
	}
	if recovery {
		if err := s.state.ConsumeChallenge(ctx, challenge.TokenHash); err != nil {
			return TokenPair{}, ErrChallengeInvalid
		}
		if err := s.mfa.ConsumeRecoveryCode(ctx, challenge.UserID, credential.RecoveryGeneration, s.hmacHex(s.config.RecoveryHMAC, []byte(normalizeRecovery(code))), s.now()); err != nil {
			s.restoreChallenge(ctx, challenge)
			return TokenPair{}, ErrRecoveryCodeUsed
		}
	} else {
		timestep, err := s.verifyTOTP(credential, code)
		if err != nil {
			return TokenPair{}, err
		}
		if err := s.state.ConsumeChallenge(ctx, challenge.TokenHash); err != nil {
			return TokenPair{}, ErrChallengeInvalid
		}
		if _, err := s.mfa.AcceptTimestep(ctx, challenge.UserID, credential.Version, timestep, s.now()); err != nil {
			s.restoreChallenge(ctx, challenge)
			return TokenPair{}, err
		}
	}
	return s.issuePair(ctx, challenge.UserID, "", s.now())
}

func (s *Service) Refresh(ctx context.Context, raw string) (TokenPair, error) {
	oldHash := hashToken(raw)
	current, err := s.state.ByRefreshHash(ctx, oldHash)
	if err != nil || current.RevokedAt != nil || !current.ExpiresAt.After(s.now()) {
		return TokenPair{}, ErrRefreshInvalid
	}
	account, err := s.accounts.ByID(ctx, current.UserID)
	if err != nil || account.Status != "active" || account.TokenVersion != current.TokenVersion {
		return TokenPair{}, ErrRefreshInvalid
	}
	return s.issueRotatedPair(ctx, account, current, oldHash)
}

// Logout 只撤销独立管理员 refresh session。
func (s *Service) Logout(ctx context.Context, raw string) {
	if strings.HasPrefix(raw, "adm_rt_") {
		_ = s.state.RevokeSession(ctx, hashToken(raw), s.now())
	}
}

func (s *Service) Authenticate(ctx context.Context, raw string) (Principal, error) {
	parsed, err := jwt.ParseWithClaims(raw, &adminClaims{}, func(token *jwt.Token) (any, error) {
		if token.Method.Alg() != jwt.SigningMethodHS256.Alg() {
			return nil, ErrRefreshInvalid
		}
		return s.config.JWTSecret, nil
	}, jwt.WithIssuer(s.config.Issuer), jwt.WithAudience("una-admin"), jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithTimeFunc(s.config.Now))
	if err != nil || !parsed.Valid {
		return Principal{}, ErrRefreshInvalid
	}
	claims, ok := parsed.Claims.(*adminClaims)
	if !ok || claims.Subject == "" {
		return Principal{}, ErrRefreshInvalid
	}
	account, err := s.accounts.ByID(ctx, claims.Subject)
	if err != nil || account.Status != "active" || account.TokenVersion != claims.TokenVersion || account.Role != claims.Role {
		return Principal{}, ErrRefreshInvalid
	}
	return Principal{UserID: account.ID, Email: account.Email, Role: account.Role, Assurance: claims.Assurance, AuthenticatedAt: time.Unix(claims.AuthenticatedAt, 0).UTC()}, nil
}

func (s *Service) StepUp(ctx context.Context, rawAccess, code string) (string, error) {
	principal, err := s.Authenticate(ctx, rawAccess)
	if err != nil {
		return "", err
	}
	credential, err := s.mfa.ByUserID(ctx, principal.UserID)
	if err != nil {
		return "", ErrMFANotConfigured
	}
	timestep, err := s.verifyTOTP(credential, code)
	if err != nil {
		return "", err
	}
	if _, err := s.mfa.AcceptTimestep(ctx, principal.UserID, credential.Version, timestep, s.now()); err != nil {
		return "", err
	}
	account, err := s.accounts.ByID(ctx, principal.UserID)
	if err != nil {
		return "", ErrRefreshInvalid
	}
	return s.issueAccess(account, AssuranceStepUp, s.now())
}

func (s *Service) newChallenge(ctx context.Context, userID string, stage ChallengeStage) (LoginChallenge, error) {
	raw, err := randomToken("adm_ch_", 32)
	if err != nil {
		return LoginChallenge{}, err
	}
	now := s.now()
	value := Challenge{TokenHash: s.hmacHex(s.config.ChallengeHMAC, []byte(raw)), UserID: userID, Stage: stage, CreatedAt: now, ExpiresAt: now.Add(s.config.ChallengeTTL)}
	if err := s.state.SaveChallenge(ctx, value); err != nil {
		return LoginChallenge{}, err
	}
	return LoginChallenge{ChallengeToken: raw, Stage: stage, ExpiresIn: int(s.config.ChallengeTTL.Seconds())}, nil
}

func (s *Service) nextMFAStage(ctx context.Context, userID string) (ChallengeStage, error) {
	credential, err := s.mfa.ByUserID(ctx, userID)
	if errors.Is(err, ErrMFANotConfigured) {
		return ChallengeMFAEnrollment, nil
	}
	if err != nil {
		return "", err
	}
	if credential.Status != MFAStatusActive {
		return ChallengeMFAEnrollment, nil
	}
	return ChallengeMFAVerification, nil
}

func (s *Service) restoreChallenge(ctx context.Context, challenge Challenge) {
	if challenge.ExpiresAt.After(s.now()) {
		_ = s.state.SaveChallenge(ctx, challenge)
	}
}

func (s *Service) challenge(ctx context.Context, raw string, stage ChallengeStage) (Challenge, error) {
	value, err := s.state.ByChallengeHash(ctx, s.hmacHex(s.config.ChallengeHMAC, []byte(raw)))
	if err != nil || !value.ExpiresAt.After(s.now()) {
		return Challenge{}, ErrChallengeInvalid
	}
	if value.Stage != stage {
		return Challenge{}, ErrChallengeConflict
	}
	return value, nil
}

func (s *Service) verifyTOTP(credential MFACredential, code string) (int64, error) {
	secret, err := s.openSecret(credential)
	if err != nil {
		return 0, ErrMFANotConfigured
	}
	defer clear(secret)
	nowStep := s.now().Unix() / 30
	for _, step := range []int64{nowStep, nowStep - 1, nowStep + 1} {
		generated, err := totp.GenerateCodeCustom(string(secret), time.Unix(step*30, 0), totp.ValidateOpts{Period: 30, Skew: 0, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
		if err == nil && subtle.ConstantTimeCompare([]byte(generated), []byte(strings.TrimSpace(code))) == 1 {
			if credential.LastAcceptedTimestep != nil && step <= *credential.LastAcceptedTimestep {
				return 0, ErrMFAReplay
			}
			return step, nil
		}
	}
	return 0, ErrMFAInvalid
}

func (s *Service) issuePair(ctx context.Context, userID, familyID string, authenticatedAt time.Time) (TokenPair, error) {
	account, err := s.accounts.ByID(ctx, userID)
	if err != nil {
		return TokenPair{}, err
	}
	refresh, session, err := s.newRefresh(account, familyID, authenticatedAt)
	if err != nil {
		return TokenPair{}, err
	}
	if err := s.state.SaveSession(ctx, session); err != nil {
		return TokenPair{}, err
	}
	access, err := s.issueAccess(account, AssuranceMFA, authenticatedAt)
	if err != nil {
		return TokenPair{}, err
	}
	return TokenPair{AccessToken: access, RefreshToken: refresh, ExpiresIn: int(s.config.AccessTTL.Seconds()), TokenType: "Bearer", Principal: Principal{UserID: account.ID, Email: account.Email, Role: account.Role, Assurance: AssuranceMFA, AuthenticatedAt: authenticatedAt}}, nil
}

func (s *Service) issueRotatedPair(ctx context.Context, account Account, current RefreshSession, oldHash string) (TokenPair, error) {
	raw, next, err := s.newRefresh(account, current.FamilyID, current.AuthenticatedAt)
	if err != nil {
		return TokenPair{}, err
	}
	if err := s.state.RotateSession(ctx, oldHash, next, s.now()); err != nil {
		return TokenPair{}, ErrRefreshReused
	}
	access, err := s.issueAccess(account, AssuranceMFA, current.AuthenticatedAt)
	if err != nil {
		return TokenPair{}, err
	}
	return TokenPair{AccessToken: access, RefreshToken: raw, ExpiresIn: int(s.config.AccessTTL.Seconds()), TokenType: "Bearer", Principal: Principal{UserID: account.ID, Email: account.Email, Role: account.Role, Assurance: AssuranceMFA, AuthenticatedAt: current.AuthenticatedAt}}, nil
}

func (s *Service) issueAccess(account Account, assurance Assurance, authenticatedAt time.Time) (string, error) {
	now := s.now()
	value := adminClaims{Email: account.Email, Role: account.Role, TokenVersion: account.TokenVersion, Assurance: assurance, AuthenticatedAt: authenticatedAt.Unix(), RegisteredClaims: jwt.RegisteredClaims{Issuer: s.config.Issuer, Subject: account.ID, Audience: jwt.ClaimStrings{"una-admin"}, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(s.config.AccessTTL))}}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, value).SignedString(s.config.JWTSecret)
}

func (s *Service) newRefresh(account Account, familyID string, authenticatedAt time.Time) (string, RefreshSession, error) {
	raw, err := randomToken("adm_rt_", 48)
	if err != nil {
		return "", RefreshSession{}, err
	}
	if familyID == "" {
		familyID, err = randomToken("", 16)
		if err != nil {
			return "", RefreshSession{}, err
		}
	}
	now := s.now()
	return raw, RefreshSession{TokenHash: hashToken(raw), FamilyID: familyID, UserID: account.ID, TokenVersion: account.TokenVersion, Role: account.Role, AuthenticatedAt: authenticatedAt, ExpiresAt: now.Add(s.config.RefreshTTL)}, nil
}

func (s *Service) sealSecret(userID, secret string) ([]byte, error) {
	aad := []byte("admin-mfa.v1:" + userID)
	sealed, err := s.config.Keyring.Seal([]byte(secret), aad)
	if err != nil {
		return nil, err
	}
	return json.Marshal(mfaEnvelope{ContractVersion: "admin-mfa.v1", KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext})
}

func (s *Service) openSecret(value MFACredential) ([]byte, error) {
	var envelope mfaEnvelope
	if json.Unmarshal(value.SecretEnvelope, &envelope) != nil || envelope.ContractVersion != "admin-mfa.v1" || envelope.KEKVersion != value.SecretKEKVersion {
		return nil, ErrMFANotConfigured
	}
	return s.config.Keyring.Open(secretbox.Sealed{KEKVersion: envelope.KEKVersion, Nonce: envelope.Nonce, Ciphertext: envelope.Ciphertext}, []byte("admin-mfa.v1:"+value.UserID))
}

func (s *Service) recoveryCodes(userID string, generation uint32) ([]string, []RecoveryCode, error) {
	raw := make([]string, 10)
	values := make([]RecoveryCode, 10)
	now := s.now()
	for i := range raw {
		bytes := make([]byte, 10)
		if _, err := rand.Read(bytes); err != nil {
			return nil, nil, err
		}
		raw[i] = strings.TrimRight(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(bytes), "=")
		id, err := randomToken("", 16)
		if err != nil {
			return nil, nil, err
		}
		values[i] = RecoveryCode{ID: id, UserID: userID, Generation: generation, CodeHash: s.hmacHex(s.config.RecoveryHMAC, []byte(raw[i])), CreatedAt: now}
	}
	return raw, values, nil
}

func (s *Service) hmacHex(key, value []byte) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(value)
	return hex.EncodeToString(mac.Sum(nil))
}
func (s *Service) now() time.Time { return s.config.Now().UTC() }
func hashToken(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func normalizeRecovery(value string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(value), "-", ""))
}
func validPassword(value string) bool {
	if len(value) < 12 || len(value) > 128 {
		return false
	}
	var letter, digit bool
	for _, r := range value {
		if r >= '0' && r <= '9' {
			digit = true
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			letter = true
		}
	}
	return letter && digit
}
func randomToken(prefix string, size int) (string, error) {
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(value), nil
}
func IsRoleAllowed(role, minimum string) bool {
	// operator 仅作为已存在测试/数据的读取兼容别名；新会话与账户变更不再接受该角色。
	rank := map[string]int{"operator": 1, "viewer": 1, "admin": 2}
	roleRank, roleKnown := rank[role]
	minimumRank, minimumKnown := rank[minimum]
	return roleKnown && minimumKnown && roleRank >= minimumRank
}
func RequiresFreshStepUp(principal Principal, now time.Time, ttl time.Duration) bool {
	return principal.Assurance != AssuranceStepUp || now.UTC().Sub(principal.AuthenticatedAt) > ttl
}
func IsNotFound(err error) bool { return errors.Is(err, ErrMFANotConfigured) }
func WrapRepositoryError(operation string, err error) error {
	return fmt.Errorf("%s: %w", operation, err)
}
