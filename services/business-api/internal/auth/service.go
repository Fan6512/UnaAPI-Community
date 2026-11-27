package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/mail"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

type Config struct {
	Issuer                   string
	Secret                   []byte
	AccessTTL                time.Duration
	RefreshTTL               time.Duration
	BcryptCost               int
	RequireEmailVerification bool
	VerificationSecret       []byte
	VerificationCodeTTL      time.Duration
	VerificationCooldown     time.Duration
	VerificationAttempts     int
	VerificationLockout      time.Duration
	PasswordResetTTL         time.Duration
	PasswordResetCooldown    time.Duration
	EnumerationMinDelay      time.Duration
	EnumerationJitter        time.Duration
	ConsoleBaseURL           string
	Verification             VerificationRepository
	Mailer                   Mailer
	Risk                     *risk.Service
	Referral                 ReferralTracker
	WeChat                   WeChatClient
	ExternalIdentities       ExternalIdentityRepository
	WeChatState              WeChatStateRepository
	WeChatLoginEnabled       bool
	WeChatStateTTL           time.Duration
}

type Service struct {
	users             UserRepository
	sessions          SessionRepository
	verification      VerificationRepository
	mailer            Mailer
	config            Config
	now               func() time.Time
	risk              *risk.Service
	referral          ReferralTracker
	wechat            WeChatClient
	identities        ExternalIdentityRepository
	wechatStates      WeChatStateRepository
	dummyPasswordHash []byte
}

type TokenPair struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	TokenType    string `json:"token_type"`
	User         User   `json:"user"`
}

type claims struct {
	Email        string `json:"email"`
	Role         string `json:"role"`
	TokenVersion int64  `json:"token_version"`
	jwt.RegisteredClaims
}

func NewService(users UserRepository, sessions SessionRepository, config Config) (*Service, error) {
	if len(config.Secret) < 32 {
		return nil, errors.New("JWT_SECRET must contain at least 32 bytes")
	}
	if config.Issuer == "" {
		config.Issuer = "unaapi-business-api"
	}
	if config.AccessTTL == 0 {
		config.AccessTTL = 15 * time.Minute
	}
	if config.RefreshTTL == 0 {
		config.RefreshTTL = 30 * 24 * time.Hour
	}
	if config.BcryptCost == 0 {
		config.BcryptCost = 12
	}
	if config.VerificationCodeTTL == 0 {
		config.VerificationCodeTTL = 5 * time.Minute
	}
	if config.VerificationCooldown == 0 {
		config.VerificationCooldown = time.Minute
	}
	if config.VerificationAttempts == 0 {
		config.VerificationAttempts = 5
	}
	if config.VerificationLockout == 0 {
		config.VerificationLockout = 10 * time.Minute
	}
	if config.PasswordResetTTL == 0 {
		config.PasswordResetTTL = 30 * time.Minute
	}
	if config.PasswordResetCooldown == 0 {
		config.PasswordResetCooldown = time.Minute
	}
	if config.WeChatStateTTL == 0 {
		config.WeChatStateTTL = 5 * time.Minute
	}
	if config.AccessTTL <= 0 || config.RefreshTTL <= 0 {
		return nil, errors.New("access and refresh token TTLs must be positive")
	}
	if config.BcryptCost < bcrypt.MinCost || config.BcryptCost > bcrypt.MaxCost {
		return nil, fmt.Errorf("BCRYPT_COST must be between %d and %d", bcrypt.MinCost, bcrypt.MaxCost)
	}
	if config.VerificationCodeTTL <= 0 || config.VerificationCooldown <= 0 || config.VerificationAttempts < 1 || config.VerificationAttempts > 10 || config.VerificationLockout <= 0 || config.PasswordResetTTL <= 0 || config.PasswordResetCooldown <= 0 {
		return nil, errors.New("verification and password reset limits must be positive and attempts must be 1-10")
	}
	if config.RequireEmailVerification && (config.Verification == nil || config.Mailer == nil) {
		return nil, ErrEmailNotConfigured
	}
	if config.WeChatLoginEnabled && (config.WeChat == nil || config.ExternalIdentities == nil || config.WeChatState == nil) {
		return nil, errors.New("wechat login requires client, external identities, and state repository")
	}
	if config.EnumerationMinDelay < 0 || config.EnumerationJitter < 0 {
		return nil, errors.New("enumeration delays must not be negative")
	}
	if config.Mailer != nil {
		if config.Verification == nil {
			return nil, ErrEmailNotConfigured
		}
		if len(config.VerificationSecret) < 32 {
			return nil, errors.New("AUTH_CODE_SECRET must contain at least 32 bytes when email delivery is enabled")
		}
		base, err := url.Parse(strings.TrimSpace(config.ConsoleBaseURL))
		if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
			return nil, errors.New("CONSOLE_BASE_URL must be an absolute HTTP(S) URL without credentials, query, or fragment")
		}
		config.ConsoleBaseURL = strings.TrimRight(base.String(), "/")
	}
	dummyHash, err := bcrypt.GenerateFromPassword([]byte("unaapi-dummy-password-never-valid"), config.BcryptCost)
	if err != nil {
		return nil, fmt.Errorf("create dummy password hash: %w", err)
	}
	return &Service{users: users, sessions: sessions, verification: config.Verification, mailer: config.Mailer, config: config, now: time.Now, risk: config.Risk, referral: config.Referral, wechat: config.WeChat, identities: config.ExternalIdentities, wechatStates: config.WeChatState, dummyPasswordHash: dummyHash}, nil
}

func (s *Service) WeChatStart(returnPath string) (string, error) {
	if !s.config.WeChatLoginEnabled || s.wechat == nil || s.wechatStates == nil {
		return "", ErrOAuthUnavailable
	}
	state, err := randomHex(24)
	if err != nil {
		return "", err
	}
	if err := s.wechatStates.SaveWeChatState(context.Background(), state, returnPath, s.now().Add(s.config.WeChatStateTTL)); err != nil {
		return "", fmt.Errorf("save wechat oauth state: %w", err)
	}
	return state, nil
}

func (s *Service) WeChatLogin(ctx context.Context, state, code string) (TokenPair, string, error) {
	if !s.config.WeChatLoginEnabled || s.wechat == nil || s.identities == nil || s.wechatStates == nil {
		return TokenPair{}, "", ErrOAuthUnavailable
	}
	returnPath, err := s.wechatStates.ConsumeWeChatState(ctx, state, s.now())
	if errors.Is(err, ErrNotFound) {
		return TokenPair{}, "", ErrOAuthState
	}
	if err != nil {
		return TokenPair{}, "", fmt.Errorf("consume wechat oauth state: %w", err)
	}
	if strings.TrimSpace(code) == "" {
		return TokenPair{}, "", ErrOAuthUnavailable
	}
	profile, err := s.wechat.ExchangeCode(ctx, code)
	if err != nil {
		return TokenPair{}, "", ErrOAuthUnavailable
	}
	subject := strings.TrimSpace(profile.UnionID)
	if subject == "" {
		return TokenPair{}, "", ErrWeChatUnionIDRequired
	}
	userID, err := s.identities.ByProviderSubject(ctx, "wechat", subject)
	if err == nil {
		user, e := s.users.ByID(ctx, userID)
		if e != nil {
			return TokenPair{}, "", ErrInvalidCredentials
		}
		pair, e := s.issuePair(ctx, user, "")
		return pair, returnPath, e
	}
	if !errors.Is(err, ErrNotFound) {
		return TokenPair{}, "", fmt.Errorf("lookup wechat identity: %w", err)
	}
	userID, err = randomHex(16)
	if err != nil {
		return TokenPair{}, "", err
	}
	rawPassword, err := randomHex(32)
	if err != nil {
		return TokenPair{}, "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(rawPassword), s.config.BcryptCost)
	if err != nil {
		return TokenPair{}, "", err
	}
	now := s.now().UTC()
	email := "wechat_" + subject + "@identity.una.local"
	if len(email) > 254 {
		email = "wechat_" + hashToken(subject)[:32] + "@identity.una.local"
	}
	user := User{ID: userID, Email: email, PasswordHash: string(hash), Role: "user", Status: "active", ProvisioningStatus: "ready", TokenVersion: 1, CreatedAt: now, EmailVerifiedAt: &now}
	eventID, err := randomHex(16)
	if err != nil {
		return TokenPair{}, "", err
	}
	if err := s.users.CreateWithOutbox(ctx, user, OutboxEvent{ID: eventID, AggregateID: user.ID, EventType: "user.status.changed", Payload: map[string]any{"user_id": user.ID, "status": user.Status, "provisioning_status": user.ProvisioningStatus, "version": uint64(1)}, CreatedAt: now}); err != nil {
		if !errors.Is(err, ErrEmailExists) {
			return TokenPair{}, "", err
		}
		// 并发首次登录可能同时生成同一合成邮箱；复用已提交的用户，避免签发不存在的用户令牌。
		user, err = s.users.ByEmail(ctx, email)
		if err != nil {
			return TokenPair{}, "", err
		}
	}
	if err := s.identities.Bind(ctx, "wechat", subject, user.ID, now); err != nil {
		if errors.Is(err, ErrIdentityConflict) {
			userID, err = s.identities.ByProviderSubject(ctx, "wechat", subject)
			if err != nil {
				return TokenPair{}, "", err
			}
			user, err = s.users.ByID(ctx, userID)
			if err != nil {
				return TokenPair{}, "", err
			}
		} else {
			return TokenPair{}, "", err
		}
	}
	pair, err := s.issuePair(ctx, user, "")
	return pair, returnPath, err
}

func (s *Service) Register(ctx context.Context, email, password, verificationCode string) (TokenPair, error) {
	return s.RegisterWithContext(ctx, risk.RequestContext{}, email, password, verificationCode)
}

func (s *Service) RegisterWithContext(ctx context.Context, request risk.RequestContext, email, password, verificationCode string) (TokenPair, error) {
	return s.RegisterWithReferralCode(ctx, request, email, password, verificationCode, "")
}

func (s *Service) RegisterWithReferralCode(ctx context.Context, request risk.RequestContext, email, password, verificationCode, referralCode string) (TokenPair, error) {
	email, err := normalizeEmail(email)
	if err != nil {
		return TokenPair{}, err
	}
	// 邮箱是唯一登录标识，优先返回重复邮箱，避免风控 429 遮蔽真实原因。
	if err := s.ensureEmailAvailable(ctx, email); err != nil {
		return TokenPair{}, err
	}
	if err := validatePassword(password); err != nil {
		return TokenPair{}, err
	}
	if s.risk != nil {
		if _, err := s.risk.BeforeRegister(ctx, request, email); err != nil {
			return TokenPair{}, mapRiskError(err)
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.config.BcryptCost)
	if err != nil {
		return TokenPair{}, fmt.Errorf("hash password: %w", err)
	}
	now := s.now().UTC()
	var verifiedAt *time.Time
	if s.config.RequireEmailVerification {
		if strings.TrimSpace(verificationCode) == "" {
			return TokenPair{}, ErrVerificationRequired
		}
		codeHash := s.challengeHash("register", email, strings.TrimSpace(verificationCode))
		if err := s.verification.ConsumeEmailVerification(ctx, email, codeHash, now, s.config.VerificationLockout); err != nil {
			return TokenPair{}, err
		}
		stamp := now
		verifiedAt = &stamp
	}
	userID, err := randomHex(16)
	if err != nil {
		return TokenPair{}, err
	}
	statusEventID, err := randomHex(16)
	if err != nil {
		return TokenPair{}, err
	}
	// 用户注册不再预配用户级 NewAPI Token；实际上游凭据由每把 API Key 的异步流程独立创建。
	user := User{ID: userID, Email: email, PasswordHash: string(hash), Role: "user", Status: "active", ProvisioningStatus: "ready", TokenVersion: 1, CreatedAt: now, EmailVerifiedAt: verifiedAt}
	statusEvent := OutboxEvent{ID: statusEventID, AggregateID: user.ID, EventType: "user.status.changed", Payload: map[string]any{"user_id": user.ID, "status": user.Status, "provisioning_status": user.ProvisioningStatus, "version": uint64(1)}, CreatedAt: now}
	if err := s.users.CreateWithOutbox(ctx, user, statusEvent); err != nil {
		return TokenPair{}, err
	}
	if s.referral != nil {
		// 推荐关系只做尽力而为，不能因为邀请系统暂时异常就阻断注册主流程。
		if tracker, ok := s.referral.(ReferralFingerprintTracker); ok {
			ipHashBytes := sha256.Sum256([]byte(strings.TrimSpace(request.IP)))
			deviceHashBytes := sha256.Sum256([]byte(strings.TrimSpace(request.DeviceID)))
			_ = tracker.TrackRegistrationWithFingerprint(ctx, user.ID, referralCode, hex.EncodeToString(ipHashBytes[:]), hex.EncodeToString(deviceHashBytes[:]), now)
		} else {
			_ = s.referral.TrackRegistration(ctx, user.ID, referralCode, now)
		}
	}
	pair, err := s.issuePair(ctx, user, "")
	if err != nil {
		return TokenPair{}, err
	}
	if s.risk != nil {
		// The user is already committed. Risk-counter unavailability must not turn a successful
		// registration into an apparent failure that the client cannot safely retry.
		_ = s.risk.RecordRegistration(ctx, request, email, user.ID)
	}
	return pair, nil
}

func (s *Service) SendRegistrationCode(ctx context.Context, email string) error {
	return s.SendRegistrationCodeWithContext(ctx, risk.RequestContext{}, email)
}

func (s *Service) SendRegistrationCodeWithContext(ctx context.Context, request risk.RequestContext, email string) error {
	started := time.Now()
	defer s.equalizeEnumeration(ctx, started)
	if s.verification == nil || s.mailer == nil || len(s.config.VerificationSecret) < 32 {
		return ErrEmailNotConfigured
	}
	normalized, err := normalizeEmail(email)
	if err != nil {
		return err
	}
	// 获取验证码时也明确返回重复邮箱；风控只评估真正的新注册请求。
	if err := s.ensureEmailAvailable(ctx, normalized); err != nil {
		return err
	}
	if s.risk != nil {
		if _, err := s.risk.BeforeRegister(ctx, request, normalized); err != nil {
			return mapRiskError(err)
		}
	}
	code, err := randomDigits(6)
	if err != nil {
		return fmt.Errorf("generate verification code: %w", err)
	}
	now := s.now().UTC()
	challenge := EmailVerificationChallenge{Email: normalized, CodeHash: s.challengeHash("register", normalized, code), AttemptsRemaining: s.config.VerificationAttempts, ExpiresAt: now.Add(s.config.VerificationCodeTTL)}
	if err := s.verification.SaveEmailVerification(ctx, challenge, s.config.VerificationCooldown); err != nil {
		return err
	}
	mailCtx := withRequestID(ctx, request.RequestID)
	if err := s.mailer.SendVerificationCode(mailCtx, normalized, code, s.config.VerificationCodeTTL); err != nil {
		_ = s.verification.DeleteEmailVerification(ctx, normalized)
		return fmt.Errorf("send verification email: %w", err)
	}
	return nil
}

func (s *Service) RequestPasswordReset(ctx context.Context, email string) error {
	return s.RequestPasswordResetWithContext(ctx, risk.RequestContext{}, email)
}

func (s *Service) RequestPasswordResetWithContext(ctx context.Context, request risk.RequestContext, email string) error {
	started := time.Now()
	defer s.equalizeEnumeration(ctx, started)
	if s.verification == nil || s.mailer == nil || len(s.config.VerificationSecret) < 32 || strings.TrimSpace(s.config.ConsoleBaseURL) == "" {
		return ErrEmailNotConfigured
	}
	normalized, err := normalizeEmail(email)
	if err != nil {
		return nil
	}
	user, err := s.users.ByEmail(ctx, normalized)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	randomPart, err := randomHex(32)
	if err != nil {
		return fmt.Errorf("generate password reset token: %w", err)
	}
	raw := "pr_" + randomPart
	now := s.now().UTC()
	challenge := PasswordResetChallenge{TokenHash: hashToken(raw), UserID: user.ID, Email: user.Email, ExpiresAt: now.Add(s.config.PasswordResetTTL)}
	if err := s.verification.SavePasswordReset(ctx, challenge, s.config.PasswordResetCooldown); err != nil {
		if errors.Is(err, ErrRateLimited) {
			return nil
		}
		return err
	}
	resetURL := s.config.ConsoleBaseURL + "/reset-password?token=" + url.QueryEscape(raw)
	mailCtx := withRequestID(ctx, request.RequestID)
	if err := s.mailer.SendPasswordReset(mailCtx, user.Email, resetURL, s.config.PasswordResetTTL); err != nil {
		_ = s.verification.DeletePasswordReset(ctx, challenge.TokenHash)
		// Keep the public response indistinguishable from unknown-email and cooldown cases.
		return nil
	}
	return nil
}

func (s *Service) ResetPassword(ctx context.Context, rawToken, newPassword string) error {
	if s.verification == nil {
		return ErrEmailNotConfigured
	}
	if !strings.HasPrefix(rawToken, "pr_") || len(rawToken) != 67 {
		return ErrInvalidResetToken
	}
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), s.config.BcryptCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	challenge, err := s.verification.ConsumePasswordReset(ctx, hashToken(rawToken), s.now().UTC())
	if err != nil {
		return err
	}
	if _, err := s.users.UpdatePassword(ctx, challenge.UserID, string(hash), s.now().UTC()); err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	return nil
}

func (s *Service) ChangePassword(ctx context.Context, userID, currentPassword, newPassword string) error {
	userID = strings.TrimSpace(userID)
	if userID == "" || currentPassword == "" || len(currentPassword) > 1024 {
		return ErrInvalidCurrentPassword
	}
	if err := validatePassword(newPassword); err != nil {
		return ErrPasswordPolicy
	}
	user, err := s.users.ByID(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrInvalidToken
		}
		return fmt.Errorf("load user for password change: %w", err)
	}
	if user.Status != "active" {
		return ErrUserInactive
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(currentPassword)); err != nil {
		return ErrInvalidCurrentPassword
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(newPassword)) == nil {
		return ErrPasswordUnchanged
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), s.config.BcryptCost)
	if err != nil {
		return fmt.Errorf("hash new password: %w", err)
	}
	if _, err := s.users.UpdatePassword(ctx, user.ID, string(hash), s.now().UTC()); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrInvalidToken
		}
		return fmt.Errorf("update password: %w", err)
	}
	return nil
}

func (s *Service) Login(ctx context.Context, email, password string) (TokenPair, error) {
	return s.LoginWithContext(ctx, risk.RequestContext{}, email, password)
}

func (s *Service) LoginWithContext(ctx context.Context, request risk.RequestContext, email, password string) (TokenPair, error) {
	normalized, err := normalizeEmail(email)
	if err != nil {
		return TokenPair{}, ErrInvalidCredentials
	}
	if s.risk != nil {
		if err := s.risk.BeforeLogin(ctx, request, normalized); err != nil {
			return TokenPair{}, mapRiskError(err)
		}
	}
	user, lookupErr := s.users.ByEmail(ctx, normalized)
	passwordHash := s.dummyPasswordHash
	if lookupErr == nil {
		passwordHash = []byte(user.PasswordHash)
	} else if !errors.Is(lookupErr, ErrNotFound) {
		return TokenPair{}, fmt.Errorf("lookup login user: %w", lookupErr)
	}
	passwordErr := bcrypt.CompareHashAndPassword(passwordHash, []byte(password))
	if lookupErr != nil || passwordErr != nil {
		if s.risk != nil {
			decision, riskErr := s.risk.RecordLoginFailure(ctx, request, normalized)
			if riskErr != nil {
				return TokenPair{}, fmt.Errorf("record login risk event: %w", riskErr)
			}
			if decision.Action == risk.ActionBlock || decision.Action == risk.ActionSuspend {
				return TokenPair{}, ErrLoginFrozen
			}
			if decision.Action == risk.ActionCaptcha && decision.Enforced {
				return TokenPair{}, ErrCaptchaRequired
			}
		}
		return TokenPair{}, ErrInvalidCredentials
	}
	if user.Status != "active" {
		return TokenPair{}, ErrUserInactive
	}
	if s.risk != nil {
		if err := s.risk.RecordLoginSuccess(ctx, request, normalized); err != nil {
			return TokenPair{}, fmt.Errorf("clear login risk counters: %w", err)
		}
	}
	return s.issuePair(ctx, user, "")
}

func (s *Service) Refresh(ctx context.Context, raw string) (TokenPair, error) {
	if !strings.HasPrefix(raw, "rt_") || len(raw) > 256 {
		return TokenPair{}, ErrInvalidToken
	}
	oldHash := hashToken(raw)
	current, err := s.sessions.ByHash(ctx, oldHash)
	if err != nil {
		return TokenPair{}, ErrInvalidToken
	}
	user, err := s.users.ByID(ctx, current.UserID)
	if err != nil || user.Status != "active" || user.TokenVersion != current.TokenVersion {
		return TokenPair{}, ErrInvalidToken
	}
	return s.issueRotatedPair(ctx, user, current.FamilyID, oldHash)
}

func (s *Service) Logout(ctx context.Context, raw string) {
	if strings.HasPrefix(raw, "rt_") {
		_ = s.sessions.Revoke(ctx, hashToken(raw), s.now().UTC())
	}
}

func (s *Service) Authenticate(ctx context.Context, raw string) (User, error) {
	parsed, err := jwt.ParseWithClaims(raw, &claims{}, func(token *jwt.Token) (any, error) {
		if token.Method.Alg() != jwt.SigningMethodHS256.Alg() {
			return nil, ErrInvalidToken
		}
		return s.config.Secret, nil
	}, jwt.WithIssuer(s.config.Issuer), jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))
	if err != nil || !parsed.Valid {
		return User{}, ErrInvalidToken
	}
	value, ok := parsed.Claims.(*claims)
	if !ok || value.Subject == "" {
		return User{}, ErrInvalidToken
	}
	user, err := s.users.ByID(ctx, value.Subject)
	if err != nil || user.Status != "active" || user.TokenVersion != value.TokenVersion {
		return User{}, ErrInvalidToken
	}
	return user, nil
}

func (s *Service) issuePair(ctx context.Context, user User, familyID string) (TokenPair, error) {
	refresh, session, err := s.newRefreshSession(user, familyID)
	if err != nil {
		return TokenPair{}, err
	}
	if err := s.sessions.Save(ctx, session); err != nil {
		return TokenPair{}, err
	}
	return s.finishPair(user, refresh)
}

func (s *Service) issueRotatedPair(ctx context.Context, user User, familyID, oldHash string) (TokenPair, error) {
	refresh, next, err := s.newRefreshSession(user, familyID)
	if err != nil {
		return TokenPair{}, err
	}
	if err := s.sessions.Rotate(ctx, oldHash, next, s.now().UTC()); err != nil {
		return TokenPair{}, err
	}
	return s.finishPair(user, refresh)
}

func (s *Service) finishPair(user User, refresh string) (TokenPair, error) {
	now := s.now().UTC()
	expires := now.Add(s.config.AccessTTL)
	value := claims{Email: user.Email, Role: user.Role, TokenVersion: user.TokenVersion, RegisteredClaims: jwt.RegisteredClaims{Issuer: s.config.Issuer, Subject: user.ID, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(expires)}}
	access, err := jwt.NewWithClaims(jwt.SigningMethodHS256, value).SignedString(s.config.Secret)
	if err != nil {
		return TokenPair{}, err
	}
	return TokenPair{AccessToken: access, RefreshToken: refresh, ExpiresIn: int(s.config.AccessTTL.Seconds()), TokenType: "Bearer", User: user}, nil
}

func (s *Service) newRefreshSession(user User, familyID string) (string, RefreshSession, error) {
	rawPart, err := randomHex(32)
	if err != nil {
		return "", RefreshSession{}, err
	}
	if familyID == "" {
		familyID, err = randomHex(16)
		if err != nil {
			return "", RefreshSession{}, err
		}
	}
	raw := "rt_" + rawPart
	now := s.now().UTC()
	return raw, RefreshSession{TokenHash: hashToken(raw), FamilyID: familyID, UserID: user.ID, TokenVersion: user.TokenVersion, ExpiresAt: now.Add(s.config.RefreshTTL)}, nil
}

func (s *Service) ensureEmailAvailable(ctx context.Context, email string) error {
	if _, err := s.users.ByEmail(ctx, email); err == nil {
		return ErrEmailExists
	} else if errors.Is(err, ErrNotFound) {
		return nil
	} else {
		return fmt.Errorf("lookup registration email: %w", err)
	}
}

func normalizeEmail(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Address != value || len(value) > 254 {
		return "", fmt.Errorf("%w: invalid email", ErrValidation)
	}
	return value, nil
}

// 密码策略统一返回领域错误，由 HTTP 层输出稳定中文契约，避免泄露内部校验文本。
func validatePassword(value string) error {
	if len(value) < 8 || len(value) > 128 {
		return ErrPasswordPolicy
	}
	var letter, digit bool
	for _, r := range value {
		letter = letter || unicode.IsLetter(r)
		digit = digit || unicode.IsDigit(r)
	}
	if !letter || !digit {
		return ErrPasswordPolicy
	}
	return nil
}
func randomDigits(size int) (string, error) {
	value := make([]byte, size)
	for i := range value {
		n, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			return "", err
		}
		value[i] = byte('0' + n.Int64())
	}
	return string(value), nil
}

func (s *Service) challengeHash(purpose, subject, raw string) string {
	mac := hmac.New(sha256.New, s.config.VerificationSecret)
	_, _ = mac.Write([]byte(purpose))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(subject))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(raw))
	return hex.EncodeToString(mac.Sum(nil))
}

func randomHex(size int) (string, error) {
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}
func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func mapRiskError(err error) error {
	switch {
	case errors.Is(err, risk.ErrDisposableEmail):
		return ErrEmailDomainNotAllowed
	case errors.Is(err, risk.ErrBlocked):
		return ErrRiskBlocked
	case errors.Is(err, risk.ErrReviewRequired):
		return ErrRiskReviewRequired
	case errors.Is(err, risk.ErrCaptchaRequired):
		return ErrCaptchaRequired
	case errors.Is(err, risk.ErrLoginFrozen):
		return ErrLoginFrozen
	default:
		return err
	}
}

func (s *Service) equalizeEnumeration(ctx context.Context, started time.Time) {
	delay := s.config.EnumerationMinDelay
	if s.config.EnumerationJitter > 0 {
		max := big.NewInt(int64(s.config.EnumerationJitter) + 1)
		if value, err := rand.Int(rand.Reader, max); err == nil {
			delay += time.Duration(value.Int64())
		}
	}
	remaining := delay - time.Since(started)
	if remaining <= 0 {
		return
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
