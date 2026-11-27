package adminauth

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

func testService(t *testing.T, mustChange bool) (*Service, *MemoryStore, time.Time) {
	t.Helper()
	now := time.Date(2026, 7, 20, 15, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	hash, err := bcrypt.GenerateFromPassword([]byte("InitialPass123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	store.AddAccount(Account{ID: "admin-1", Email: "admin@una.test", PasswordHash: string(hash), Role: "admin", Status: "active", TokenVersion: 1, MustChangePassword: mustChange})
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{3}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	service, err := NewService(store, store, store, Config{JWTSecret: bytes.Repeat([]byte{4}, 32), ChallengeHMAC: bytes.Repeat([]byte{5}, 32), RecoveryHMAC: bytes.Repeat([]byte{6}, 32), Keyring: ring, BcryptCost: bcrypt.MinCost, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return service, store, now
}

func TestEnrollmentRequiresPasswordChangeAndBlocksTOTPReplay(t *testing.T) {
	service, _, now := testService(t, true)
	challenge, err := service.Login(context.Background(), "admin@una.test", "InitialPass123")
	if err != nil || challenge.Stage != ChallengePasswordChange {
		t.Fatalf("login: %#v %v", challenge, err)
	}
	challenge, err = service.ChangeInitialPassword(context.Background(), challenge.ChallengeToken, "ChangedPass456")
	if err != nil || challenge.Stage != ChallengeMFAEnrollment {
		t.Fatalf("password: %#v %v", challenge, err)
	}
	enrollment, err := service.BeginEnrollment(context.Background(), challenge.ChallengeToken)
	if err != nil || enrollment.Secret == "" || enrollment.URI == "" {
		t.Fatalf("enrollment: %#v %v", enrollment, err)
	}
	code, err := totp.GenerateCode(enrollment.Secret, now)
	if err != nil {
		t.Fatal(err)
	}
	pair, recovery, err := service.ConfirmEnrollment(context.Background(), challenge.ChallengeToken, code)
	if err != nil || pair.AccessToken == "" || len(recovery) != 10 {
		t.Fatalf("confirm: %#v %d %v", pair, len(recovery), err)
	}
	principal, err := service.Authenticate(context.Background(), pair.AccessToken)
	if err != nil || principal.Role != "admin" || principal.Assurance != AssuranceMFA {
		t.Fatalf("principal: %#v %v", principal, err)
	}
	next, err := service.Login(context.Background(), "admin@una.test", "ChangedPass456")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.VerifyMFA(context.Background(), next.ChallengeToken, code, false); !errors.Is(err, ErrMFAReplay) {
		t.Fatalf("replay: %v", err)
	}
}

func TestRecoveryCodeIsOneTimeAndRefreshRotates(t *testing.T) {
	service, _, now := testService(t, false)
	login, err := service.Login(context.Background(), "admin@una.test", "InitialPass123")
	if err != nil {
		t.Fatal(err)
	}
	enrollment, err := service.BeginEnrollment(context.Background(), login.ChallengeToken)
	if err != nil {
		t.Fatal(err)
	}
	code, _ := totp.GenerateCode(enrollment.Secret, now)
	pair, recovery, err := service.ConfirmEnrollment(context.Background(), login.ChallengeToken, code)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := service.Refresh(context.Background(), pair.RefreshToken)
	if err != nil || rotated.RefreshToken == pair.RefreshToken {
		t.Fatalf("refresh: %#v %v", rotated, err)
	}
	if _, err := service.Refresh(context.Background(), pair.RefreshToken); !errors.Is(err, ErrRefreshInvalid) && !errors.Is(err, ErrRefreshReused) {
		t.Fatalf("reuse: %v", err)
	}
	login, _ = service.Login(context.Background(), "admin@una.test", "InitialPass123")
	if _, err := service.VerifyMFA(context.Background(), login.ChallengeToken, recovery[0], true); err != nil {
		t.Fatal(err)
	}
	login, _ = service.Login(context.Background(), "admin@una.test", "InitialPass123")
	if _, err := service.VerifyMFA(context.Background(), login.ChallengeToken, recovery[0], true); !errors.Is(err, ErrRecoveryCodeUsed) {
		t.Fatalf("recovery reuse: %v", err)
	}
}

func TestUserRoleCannotCreateAdminChallenge(t *testing.T) {
	service, store, _ := testService(t, false)
	account := store.Accounts["admin-1"]
	account.Role = "user"
	store.Accounts[account.ID] = account
	if _, err := service.Login(context.Background(), account.Email, "InitialPass123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("user role: %v", err)
	}
}

func TestChallengeCannotBeReplayedAfterSuccessfulStep(t *testing.T) {
	ctx := context.Background()
	service, _, now := testService(t, true)
	passwordChallenge, err := service.Login(ctx, "admin@una.test", "InitialPass123")
	if err != nil {
		t.Fatal(err)
	}
	enrollmentChallenge, err := service.ChangeInitialPassword(ctx, passwordChallenge.ChallengeToken, "ChangedPass456")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.ChangeInitialPassword(ctx, passwordChallenge.ChallengeToken, "AnotherPass789"); !errors.Is(err, ErrChallengeInvalid) {
		t.Fatalf("password challenge replay: %v", err)
	}
	enrollment, err := service.BeginEnrollment(ctx, enrollmentChallenge.ChallengeToken)
	if err != nil {
		t.Fatal(err)
	}
	code, err := totp.GenerateCode(enrollment.Secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.ConfirmEnrollment(ctx, enrollmentChallenge.ChallengeToken, code); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.ConfirmEnrollment(ctx, enrollmentChallenge.ChallengeToken, code); !errors.Is(err, ErrChallengeInvalid) {
		t.Fatalf("enrollment challenge replay: %v", err)
	}
}

func TestRoleMatrix(t *testing.T) {
	tests := []struct {
		name    string
		role    string
		minimum string
		allowed bool
	}{
		{name: "operator reads operator resource", role: "operator", minimum: "operator", allowed: true},
		{name: "operator cannot use admin resource", role: "operator", minimum: "admin", allowed: false},
		{name: "admin uses operator resource", role: "admin", minimum: "operator", allowed: true},
		{name: "admin uses admin resource", role: "admin", minimum: "admin", allowed: true},
		{name: "user is rejected", role: "user", minimum: "operator", allowed: false},
		{name: "unknown minimum is rejected", role: "admin", minimum: "owner", allowed: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := IsRoleAllowed(test.role, test.minimum); got != test.allowed {
				t.Fatalf("IsRoleAllowed(%q, %q)=%v, want %v", test.role, test.minimum, got, test.allowed)
			}
		})
	}
}

func TestAccessAndRefreshFailClosedAfterAccountSecurityChange(t *testing.T) {
	ctx := context.Background()
	service, store, now := testService(t, false)
	login, err := service.Login(ctx, "admin@una.test", "InitialPass123")
	if err != nil {
		t.Fatal(err)
	}
	enrollment, err := service.BeginEnrollment(ctx, login.ChallengeToken)
	if err != nil {
		t.Fatal(err)
	}
	code, err := totp.GenerateCode(enrollment.Secret, now)
	if err != nil {
		t.Fatal(err)
	}
	pair, _, err := service.ConfirmEnrollment(ctx, login.ChallengeToken, code)
	if err != nil {
		t.Fatal(err)
	}

	account := store.Accounts["admin-1"]
	account.Status = "disabled"
	store.Accounts[account.ID] = account
	if _, err := service.Authenticate(ctx, pair.AccessToken); !errors.Is(err, ErrRefreshInvalid) {
		t.Fatalf("disabled account access: %v", err)
	}
	if _, err := service.Refresh(ctx, pair.RefreshToken); !errors.Is(err, ErrRefreshInvalid) {
		t.Fatalf("disabled account refresh: %v", err)
	}

	account.Status = "active"
	account.TokenVersion++
	store.Accounts[account.ID] = account
	if _, err := service.Authenticate(ctx, pair.AccessToken); !errors.Is(err, ErrRefreshInvalid) {
		t.Fatalf("stale token version access: %v", err)
	}
	if _, err := service.Refresh(ctx, pair.RefreshToken); !errors.Is(err, ErrRefreshInvalid) {
		t.Fatalf("stale token version refresh: %v", err)
	}
}

func TestLoginFailsClosedWhenMFARepositoryIsUnavailable(t *testing.T) {
	service, store, _ := testService(t, false)
	sentinel := errors.New("mfa repository unavailable")
	service.mfa = failingMFARepository{Repository: store, err: sentinel}
	if _, err := service.Login(context.Background(), "admin@una.test", "InitialPass123"); !errors.Is(err, sentinel) {
		t.Fatalf("MFA repository failure: %v", err)
	}
}

type failingMFARepository struct {
	Repository
	err error
}

func (r failingMFARepository) ByUserID(context.Context, string) (MFACredential, error) {
	return MFACredential{}, r.err
}

func TestPendingMFAEnrollmentReturnsEnrollmentChallenge(t *testing.T) {
	service, _, _ := testService(t, false)
	first, err := service.Login(context.Background(), "admin@una.test", "InitialPass123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.BeginEnrollment(context.Background(), first.ChallengeToken); err != nil {
		t.Fatal(err)
	}
	second, err := service.Login(context.Background(), "admin@una.test", "InitialPass123")
	if err != nil || second.Stage != ChallengeMFAEnrollment {
		t.Fatalf("pending enrollment login: challenge=%#v err=%v", second, err)
	}
}

func TestConsumedChallengeIsRestoredWhenPasswordUpdateFails(t *testing.T) {
	service, store, _ := testService(t, true)
	challenge, err := service.Login(context.Background(), "admin@una.test", "InitialPass123")
	if err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("password repository unavailable")
	service.accounts = failingAccountRepository{AccountRepository: store, err: sentinel}
	if _, err := service.ChangeInitialPassword(context.Background(), challenge.ChallengeToken, "ChangedPass456"); !errors.Is(err, sentinel) {
		t.Fatalf("password update failure: %v", err)
	}
	service.accounts = store
	if _, err := service.ChangeInitialPassword(context.Background(), challenge.ChallengeToken, "ChangedPass456"); err != nil {
		t.Fatalf("restored challenge: %v", err)
	}
}

type failingAccountRepository struct {
	AccountRepository
	err error
}

func (r failingAccountRepository) UpdateInitialPassword(context.Context, string, string, time.Time) (Account, error) {
	return Account{}, r.err
}

func TestStepUpFreshnessMatrix(t *testing.T) {
	now := time.Date(2026, 7, 20, 15, 0, 0, 0, time.UTC)
	ttl := 5 * time.Minute
	tests := []struct {
		name      string
		principal Principal
		checkAt   time.Time
		required  bool
	}{
		{name: "MFA assurance always requires step-up", principal: Principal{Assurance: AssuranceMFA, AuthenticatedAt: now}, checkAt: now, required: true},
		{name: "fresh step-up is accepted", principal: Principal{Assurance: AssuranceStepUp, AuthenticatedAt: now}, checkAt: now.Add(4 * time.Minute), required: false},
		{name: "step-up at TTL boundary is accepted", principal: Principal{Assurance: AssuranceStepUp, AuthenticatedAt: now}, checkAt: now.Add(ttl), required: false},
		{name: "expired step-up is rejected", principal: Principal{Assurance: AssuranceStepUp, AuthenticatedAt: now}, checkAt: now.Add(ttl + time.Second), required: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := RequiresFreshStepUp(test.principal, test.checkAt, ttl); got != test.required {
				t.Fatalf("RequiresFreshStepUp()=%v, want %v", got, test.required)
			}
		})
	}
}

func TestStepUpTokenUsesCurrentAuthenticationTime(t *testing.T) {
	ctx := context.Background()
	service, _, now := testService(t, false)
	login, err := service.Login(ctx, "admin@una.test", "InitialPass123")
	if err != nil {
		t.Fatal(err)
	}
	enrollment, err := service.BeginEnrollment(ctx, login.ChallengeToken)
	if err != nil {
		t.Fatal(err)
	}
	code, err := totp.GenerateCode(enrollment.Secret, now)
	if err != nil {
		t.Fatal(err)
	}
	pair, _, err := service.ConfirmEnrollment(ctx, login.ChallengeToken, code)
	if err != nil {
		t.Fatal(err)
	}

	stepUpAt := now.Add(30 * time.Second)
	service.config.Now = func() time.Time { return stepUpAt }
	stepUpCode, err := totp.GenerateCode(enrollment.Secret, stepUpAt)
	if err != nil {
		t.Fatal(err)
	}
	accessToken, err := service.StepUp(ctx, pair.AccessToken, stepUpCode)
	if err != nil {
		t.Fatal(err)
	}
	principal, err := service.Authenticate(ctx, accessToken)
	if err != nil {
		t.Fatal(err)
	}
	if principal.Assurance != AssuranceStepUp || !principal.AuthenticatedAt.Equal(stepUpAt) {
		t.Fatalf("step-up principal: %#v", principal)
	}
}
