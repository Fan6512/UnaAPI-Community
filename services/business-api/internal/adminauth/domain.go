package adminauth

import (
	"context"
	"errors"
	"time"
)

var (
	ErrInvalidCredentials       = errors.New("invalid admin credentials")
	ErrForbidden                = errors.New("admin role required")
	ErrChallengeInvalid         = errors.New("admin challenge is invalid or expired")
	ErrChallengeConflict        = errors.New("admin challenge stage conflict")
	ErrMFANotConfigured         = errors.New("admin mfa is not configured")
	ErrMFAConflict              = errors.New("admin mfa version conflict")
	ErrMFAInvalid               = errors.New("admin mfa code is invalid")
	ErrMFAReplay                = errors.New("admin mfa code was already accepted")
	ErrRecoveryCodeUsed         = errors.New("admin recovery code is invalid or used")
	ErrRefreshInvalid           = errors.New("admin refresh token is invalid")
	ErrRefreshReused            = errors.New("admin refresh token was reused")
	ErrPasswordPolicy           = errors.New("admin password policy violation")
	ErrAdminAlreadyBootstrapped = errors.New("active administrator already exists")
	ErrAdminRecoveryNotFound    = errors.New("admin recovery target not found")
	ErrAdminRecoveryForbidden   = errors.New("admin recovery target is not active admin")
	ErrAdminRecoveryConflict    = errors.New("admin recovery target version conflict")
)

type MFAStatus string

const (
	MFAStatusPending  MFAStatus = "pending"
	MFAStatusActive   MFAStatus = "active"
	MFAStatusDisabled MFAStatus = "disabled"
)

type ChallengeStage string

const (
	ChallengePasswordChange  ChallengeStage = "password_change"
	ChallengeMFAEnrollment   ChallengeStage = "mfa_enrollment"
	ChallengeMFAVerification ChallengeStage = "mfa_verification"
)

type Assurance string

const (
	AssuranceMFA    Assurance = "mfa"
	AssuranceStepUp Assurance = "step_up"
)

// Account 是管理认证所需的最小用户投影，不承载用户端会话。
type Account struct {
	ID                 string
	Email              string
	PasswordHash       string
	Role               string
	Status             string
	TokenVersion       int64
	MustChangePassword bool
}

type MFACredential struct {
	UserID               string
	Status               MFAStatus
	SecretEnvelope       []byte
	SecretKEKVersion     string
	SecretFingerprint    string
	LastAcceptedTimestep *int64
	RecoveryGeneration   uint32
	Version              uint64
	EnabledAt            *time.Time
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

type RecoveryCode struct {
	ID         string
	UserID     string
	Generation uint32
	CodeHash   string
	UsedAt     *time.Time
	CreatedAt  time.Time
}

// Challenge 是密码验证后、完整管理会话前的短期一次性状态。
type Challenge struct {
	TokenHash string
	UserID    string
	Stage     ChallengeStage
	ExpiresAt time.Time
	CreatedAt time.Time
}

// RefreshSession 与用户端 refresh family 完全隔离。
type RefreshSession struct {
	TokenHash       string
	FamilyID        string
	UserID          string
	TokenVersion    int64
	Role            string
	AuthenticatedAt time.Time
	ExpiresAt       time.Time
	RevokedAt       *time.Time
}

type Principal struct {
	UserID          string    `json:"user_id"`
	Email           string    `json:"email"`
	Role            string    `json:"role"`
	Assurance       Assurance `json:"assurance"`
	AuthenticatedAt time.Time `json:"authenticated_at"`
}

type TokenPair struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresIn    int       `json:"expires_in"`
	TokenType    string    `json:"token_type"`
	Principal    Principal `json:"principal"`
}

type LoginChallenge struct {
	ChallengeToken string         `json:"challenge_token"`
	Stage          ChallengeStage `json:"stage"`
	ExpiresIn      int            `json:"expires_in"`
}

type Enrollment struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
}

// RecoverAdminCommand 是受限离线恢复的持久化契约；调用方必须传入已规范化的邮箱和 bcrypt 哈希。
type RecoverAdminCommand struct {
	Email        string
	PasswordHash string
	At           time.Time
}

type RecoveryOutcome string

const RecoveryOutcomeRecovered RecoveryOutcome = "recovered"

// RecoveryResult 仅返回不含认证材料的账户标识和处理结果。
type RecoveryResult struct {
	AccountID string
	Outcome   RecoveryOutcome
}

type RecoveryRepository interface {
	RecoverAdmin(ctx context.Context, command RecoverAdminCommand) (RecoveryResult, error)
}

type AccountRepository interface {
	ByEmail(ctx context.Context, email string) (Account, error)
	ByID(ctx context.Context, userID string) (Account, error)
	UpdateInitialPassword(ctx context.Context, userID, passwordHash string, at time.Time) (Account, error)
}

type Repository interface {
	ByUserID(ctx context.Context, userID string) (MFACredential, error)
	SaveEnrollment(ctx context.Context, credential MFACredential, codes []RecoveryCode) error
	Activate(ctx context.Context, userID string, expectedVersion uint64, acceptedTimestep int64, enabledAt time.Time) (MFACredential, error)
	AcceptTimestep(ctx context.Context, userID string, expectedVersion uint64, timestep int64, at time.Time) (MFACredential, error)
	ConsumeRecoveryCode(ctx context.Context, userID string, generation uint32, codeHash string, at time.Time) error
	ReplaceRecoveryCodes(ctx context.Context, userID string, expectedVersion uint64, generation uint32, codes []RecoveryCode, at time.Time) (MFACredential, error)
	Disable(ctx context.Context, userID string, expectedVersion uint64, at time.Time) (MFACredential, error)
}

type StateRepository interface {
	SaveChallenge(ctx context.Context, challenge Challenge) error
	ByChallengeHash(ctx context.Context, tokenHash string) (Challenge, error)
	ConsumeChallenge(ctx context.Context, tokenHash string) error
	SaveSession(ctx context.Context, session RefreshSession) error
	ByRefreshHash(ctx context.Context, tokenHash string) (RefreshSession, error)
	RotateSession(ctx context.Context, oldHash string, next RefreshSession, at time.Time) error
	RevokeSession(ctx context.Context, tokenHash string, at time.Time) error
}
