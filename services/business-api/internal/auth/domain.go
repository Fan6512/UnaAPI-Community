package auth

import (
	"context"
	"errors"
	"time"
)

var (
	ErrEmailExists              = errors.New("email already exists")
	ErrInvalidCredentials       = errors.New("invalid email or password")
	ErrUserInactive             = errors.New("user is inactive")
	ErrInvalidToken             = errors.New("invalid token")
	ErrRefreshReused            = errors.New("refresh token reused")
	ErrValidation               = errors.New("validation failed")
	ErrNotFound                 = errors.New("not found")
	ErrVerificationRequired     = errors.New("email verification required")
	ErrInvalidVerifyCode        = errors.New("invalid or expired verification code")
	ErrVerifyCodeLocked         = errors.New("verification code attempts exceeded")
	ErrRateLimited              = errors.New("rate limited")
	ErrInvalidResetToken        = errors.New("invalid or expired password reset token")
	ErrEmailNotConfigured       = errors.New("email delivery is not configured")
	ErrEmailDeliveryUnavailable = errors.New("email delivery is temporarily unavailable")
	ErrRiskBlocked              = errors.New("request blocked by risk policy")
	ErrRiskReviewRequired       = errors.New("manual review required")
	ErrCaptchaRequired          = errors.New("captcha required")
	ErrLoginFrozen              = errors.New("login temporarily frozen")
	ErrEmailDomainNotAllowed    = errors.New("email domain is not allowed")
	ErrInvalidCurrentPassword   = errors.New("invalid current password")
	ErrPasswordUnchanged        = errors.New("new password matches current password")
	ErrPasswordPolicy           = errors.New("password policy violation")
	ErrIdentityConflict         = errors.New("external identity already belongs to another user")
	ErrOAuthState               = errors.New("invalid or expired oauth state")
	ErrOAuthUnavailable         = errors.New("oauth provider unavailable")
	ErrWeChatUnionIDRequired    = errors.New("wechat unionid is required")
)

type User struct {
	ID                 string     `json:"id"`
	Email              string     `json:"email"`
	PasswordHash       string     `json:"-"`
	Role               string     `json:"role"`
	Status             string     `json:"status"`
	ProvisioningStatus string     `json:"provisioning_status"`
	TokenVersion       int64      `json:"-"`
	CreatedAt          time.Time  `json:"created_at"`
	EmailVerifiedAt    *time.Time `json:"email_verified_at,omitempty"`
}

type RefreshSession struct {
	TokenHash    string
	FamilyID     string
	UserID       string
	TokenVersion int64
	ExpiresAt    time.Time
	RevokedAt    *time.Time
}

type EmailVerificationChallenge struct {
	Email             string
	CodeHash          string
	AttemptsRemaining int
	ExpiresAt         time.Time
}

type PasswordResetChallenge struct {
	TokenHash string
	UserID    string
	Email     string
	ExpiresAt time.Time
}

type OutboxEvent struct {
	ID          string
	AggregateID string
	EventType   string
	Payload     any
	CreatedAt   time.Time
}

type UserRepository interface {
	CreateWithOutbox(ctx context.Context, user User, events ...OutboxEvent) error
	ByEmail(ctx context.Context, email string) (User, error)
	ByID(ctx context.Context, id string) (User, error)
	UpdatePassword(ctx context.Context, userID, passwordHash string, at time.Time) (User, error)
}

// ExternalIdentityRepository 只保存 provider 身份到 Una 用户的唯一映射，不保存 OAuth access token。
type ExternalIdentityRepository interface {
	ByProviderSubject(ctx context.Context, provider, subject string) (string, error)
	Bind(ctx context.Context, provider, subject, userID string, at time.Time) error
}

type WeChatProfile struct {
	UnionID  string
	OpenID   string
	Nickname string
}
type WeChatClient interface {
	ExchangeCode(ctx context.Context, code string) (WeChatProfile, error)
}

// WeChatStateRepository persists short-lived OAuth state and atomically consumes it once.
type WeChatStateRepository interface {
	SaveWeChatState(ctx context.Context, state, returnPath string, expiresAt time.Time) error
	ConsumeWeChatState(ctx context.Context, state string, now time.Time) (string, error)
}

type SessionRepository interface {
	Save(ctx context.Context, session RefreshSession) error
	ByHash(ctx context.Context, hash string) (RefreshSession, error)
	Rotate(ctx context.Context, oldHash string, next RefreshSession, at time.Time) error
	Revoke(ctx context.Context, hash string, at time.Time) error
	RevokeFamily(ctx context.Context, familyID string, at time.Time) error
}

type VerificationRepository interface {
	SaveEmailVerification(ctx context.Context, challenge EmailVerificationChallenge, cooldown time.Duration) error
	ConsumeEmailVerification(ctx context.Context, email, codeHash string, at time.Time, lockout time.Duration) error
	DeleteEmailVerification(ctx context.Context, email string) error
	SavePasswordReset(ctx context.Context, challenge PasswordResetChallenge, cooldown time.Duration) error
	ConsumePasswordReset(ctx context.Context, tokenHash string, at time.Time) (PasswordResetChallenge, error)
	DeletePasswordReset(ctx context.Context, tokenHash string) error
}

type Mailer interface {
	SendVerificationCode(ctx context.Context, email, code string, expiresIn time.Duration) error
	SendPasswordReset(ctx context.Context, email, resetURL string, expiresIn time.Duration) error
}

// ReferralTracker 只负责注册后的邀请关系落库，不参与登录和钱包流程。
type ReferralTracker interface {
	TrackRegistration(ctx context.Context, userID, referralCode string, at time.Time) error
}
type ReferralFingerprintTracker interface {
	TrackRegistrationWithFingerprint(ctx context.Context, userID, referralCode, ipHash, deviceHash string, at time.Time) error
}
