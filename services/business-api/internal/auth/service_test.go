package auth

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"
)

type testWeChatClient struct{ profile WeChatProfile }

func (c testWeChatClient) ExchangeCode(context.Context, string) (WeChatProfile, error) {
	return c.profile, nil
}

func TestWeChatLoginRejectsMissingUnionID(t *testing.T) {
	store := NewMemoryStore()
	state := NewMemoryWeChatStateRepository()
	service, err := NewService(store, store, Config{
		Issuer: "test", Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: time.Minute, RefreshTTL: time.Hour, BcryptCost: 4,
		WeChat: testWeChatClient{profile: WeChatProfile{OpenID: "openid-only"}}, ExternalIdentities: NewMemoryIdentityRepository(), WeChatState: state, WeChatLoginEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := state.SaveWeChatState(context.Background(), "state", "/console", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	_, _, err = service.WeChatLogin(context.Background(), "state", "code")
	if !errors.Is(err, ErrWeChatUnionIDRequired) {
		t.Fatalf("expected unionid requirement, got %v", err)
	}
}

func newTestService(t *testing.T) *Service {
	t.Helper()
	store := NewMemoryStore()
	service, err := NewService(store, store, Config{Issuer: "test", Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: time.Minute, RefreshTTL: time.Hour, BcryptCost: 4})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestRegisterLoginAndRefreshRotation(t *testing.T) {
	service := newTestService(t)
	ctx := context.Background()
	registered, err := service.Register(ctx, "Developer@Example.com", "secure123", "")
	if err != nil {
		t.Fatal(err)
	}
	if registered.User.Email != "developer@example.com" || registered.User.ProvisioningStatus != "ready" {
		t.Fatalf("unexpected user: %+v", registered.User)
	}
	loggedIn, err := service.Login(ctx, "developer@example.com", "secure123")
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := service.Refresh(ctx, loggedIn.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if rotated.RefreshToken == loggedIn.RefreshToken {
		t.Fatal("refresh token was not rotated")
	}
	_, err = service.Refresh(ctx, loggedIn.RefreshToken)
	if !errors.Is(err, ErrRefreshReused) {
		t.Fatalf("expected reuse detection, got %v", err)
	}
}

func TestRegisterEmitsOnlyReadyUserStatusEvent(t *testing.T) {
	store := NewMemoryStore()
	service, err := NewService(store, store, Config{Issuer: "test", Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: time.Minute, RefreshTTL: time.Hour, BcryptCost: 4})
	if err != nil {
		t.Fatal(err)
	}
	registered, err := service.Register(context.Background(), "ready@example.com", "secure123", "")
	if err != nil {
		t.Fatal(err)
	}
	if registered.User.ProvisioningStatus != "ready" {
		t.Fatalf("unexpected provisioning status: %s", registered.User.ProvisioningStatus)
	}
	if len(store.outbox) != 1 {
		t.Fatalf("registration emitted %d outbox events, want 1", len(store.outbox))
	}
	event := store.outbox[0]
	if event.EventType != "user.status.changed" {
		t.Fatalf("unexpected registration event: %s", event.EventType)
	}
	payload, ok := event.Payload.(map[string]any)
	if !ok || payload["provisioning_status"] != "ready" {
		t.Fatalf("unexpected status event payload: %#v", event.Payload)
	}
}

func TestRejectsWeakPasswordAndDuplicateEmail(t *testing.T) {
	service := newTestService(t)
	ctx := context.Background()
	if _, err := service.Register(ctx, "a@example.com", "password", ""); !errors.Is(err, ErrPasswordPolicy) {
		t.Fatalf("expected weak password rejection, got %v", err)
	}
	if _, err := service.Register(ctx, "a@example.com", "password1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Register(ctx, "A@example.com", "weak", ""); !errors.Is(err, ErrEmailExists) {
		t.Fatalf("expected duplicate email to take priority over password policy, got %v", err)
	}
}
func TestAuthenticateAndLogout(t *testing.T) {
	service := newTestService(t)
	ctx := context.Background()
	pair, err := service.Register(ctx, "auth@example.com", "secure123", "")
	if err != nil {
		t.Fatal(err)
	}

	user, err := service.Authenticate(ctx, pair.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if user.ID != pair.User.ID {
		t.Fatalf("authenticated wrong user: %s", user.ID)
	}

	service.Logout(ctx, pair.RefreshToken)
	if _, err := service.Refresh(ctx, pair.RefreshToken); !errors.Is(err, ErrRefreshReused) {
		t.Fatalf("expected revoked token reuse detection, got %v", err)
	}
}

func TestRefreshExpiryAndFamilyRevocation(t *testing.T) {
	service := newTestService(t)
	ctx := context.Background()
	base := time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return base }

	pair, err := service.Register(ctx, "expiry@example.com", "secure123", "")
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := service.Refresh(ctx, pair.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Refresh(ctx, pair.RefreshToken); !errors.Is(err, ErrRefreshReused) {
		t.Fatalf("expected old token reuse detection, got %v", err)
	}
	if _, err := service.Refresh(ctx, rotated.RefreshToken); !errors.Is(err, ErrRefreshReused) {
		t.Fatalf("expected the whole refresh family to be revoked, got %v", err)
	}

	service = newTestService(t)
	service.now = func() time.Time { return base }
	pair, err = service.Register(ctx, "expired@example.com", "secure123", "")
	if err != nil {
		t.Fatal(err)
	}
	service.now = func() time.Time { return base.Add(2 * time.Hour) }
	if _, err := service.Refresh(ctx, pair.RefreshToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected expired refresh token rejection, got %v", err)
	}
}

func TestNewServiceRejectsShortSecret(t *testing.T) {
	store := NewMemoryStore()
	if _, err := NewService(store, store, Config{Secret: []byte("too-short")}); err == nil {
		t.Fatal("expected short JWT secret rejection")
	}
}

func TestNewServiceRejectsInvalidTokenTTLsAndBcryptCost(t *testing.T) {
	store := NewMemoryStore()
	base := Config{Secret: []byte("0123456789abcdef0123456789abcdef")}
	negativeTTL := base
	negativeTTL.AccessTTL = -time.Second
	if _, err := NewService(store, store, negativeTTL); err == nil {
		t.Fatal("expected negative access TTL rejection")
	}
	invalidCost := base
	invalidCost.BcryptCost = 99
	if _, err := NewService(store, store, invalidCost); err == nil {
		t.Fatal("expected invalid bcrypt cost rejection")
	}
}

type captureMailer struct {
	verificationEmail string
	verificationCode  string
	resetEmail        string
	resetURL          string
	verificationSends int
	resetSends        int
	failVerification  bool
	failReset         bool
}

func (m *captureMailer) SendVerificationCode(_ context.Context, email, code string, _ time.Duration) error {
	m.verificationSends++
	if m.failVerification {
		return errors.New("mail unavailable")
	}
	m.verificationEmail, m.verificationCode = email, code
	return nil
}
func (m *captureMailer) SendPasswordReset(_ context.Context, email, resetURL string, _ time.Duration) error {
	m.resetSends++
	if m.failReset {
		return errors.New("mail unavailable")
	}
	m.resetEmail, m.resetURL = email, resetURL
	return nil
}

func newEmailTestService(t *testing.T, requireVerification bool) (*Service, *MemoryStore, *captureMailer) {
	t.Helper()
	store := NewMemoryStore()
	mailer := &captureMailer{}
	service, err := NewService(store, store, Config{
		Issuer: "test", Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: time.Minute,
		RefreshTTL: time.Hour, BcryptCost: 4, RequireEmailVerification: requireVerification,
		VerificationSecret: []byte("abcdef0123456789abcdef0123456789"), VerificationCodeTTL: 5 * time.Minute,
		VerificationCooldown: time.Minute, VerificationAttempts: 5, PasswordResetTTL: 30 * time.Minute,
		PasswordResetCooldown: time.Minute, ConsoleBaseURL: "https://console.unaapi.example/base", Verification: store, Mailer: mailer,
	})
	if err != nil {
		t.Fatal(err)
	}
	return service, store, mailer
}

func TestRegistrationEmailVerification(t *testing.T) {
	service, _, mailer := newEmailTestService(t, true)
	ctx := context.Background()
	if _, err := service.Register(ctx, "verified@example.com", "secure123", ""); !errors.Is(err, ErrVerificationRequired) {
		t.Fatalf("expected verification requirement, got %v", err)
	}
	if err := service.SendRegistrationCode(ctx, "Verified@Example.com"); err != nil {
		t.Fatal(err)
	}
	if mailer.verificationEmail != "verified@example.com" || len(mailer.verificationCode) != 6 {
		t.Fatalf("unexpected verification delivery: email=%q code-length=%d", mailer.verificationEmail, len(mailer.verificationCode))
	}
	pair, err := service.Register(ctx, "verified@example.com", "secure123", mailer.verificationCode)
	if err != nil {
		t.Fatal(err)
	}
	if pair.User.EmailVerifiedAt == nil {
		t.Fatal("registered user was not marked email-verified")
	}
	if err := service.SendRegistrationCode(ctx, "verified@example.com"); !errors.Is(err, ErrEmailExists) {
		t.Fatalf("existing email should be rejected before sending another code, got %v", err)
	}
	if _, err := service.Register(ctx, "verified@example.com", "secure123", mailer.verificationCode); !errors.Is(err, ErrEmailExists) {
		t.Fatalf("duplicate email should take priority after one-time code consumption, got %v", err)
	}
}

func TestVerificationAttemptsAndExpiry(t *testing.T) {
	store := NewMemoryStore()
	now := time.Now().UTC()
	challenge := EmailVerificationChallenge{Email: "attempt@example.com", CodeHash: "right", AttemptsRemaining: 2, ExpiresAt: now.Add(time.Minute)}
	if err := store.SaveEmailVerification(context.Background(), challenge, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.ConsumeEmailVerification(context.Background(), challenge.Email, "wrong", now, 10*time.Minute); !errors.Is(err, ErrInvalidVerifyCode) {
		t.Fatalf("first wrong code: %v", err)
	}
	if err := store.ConsumeEmailVerification(context.Background(), challenge.Email, "wrong", now, 10*time.Minute); !errors.Is(err, ErrVerifyCodeLocked) {
		t.Fatalf("second wrong code: %v", err)
	}
	if err := store.ConsumeEmailVerification(context.Background(), challenge.Email, "right", now, 10*time.Minute); !errors.Is(err, ErrVerifyCodeLocked) {
		t.Fatalf("lockout was not enforced: %v", err)
	}

	expired := EmailVerificationChallenge{Email: "expired-code@example.com", CodeHash: "right", AttemptsRemaining: 5, ExpiresAt: now.Add(-time.Second)}
	store.emailChallenges[expired.Email] = expired
	if err := store.ConsumeEmailVerification(context.Background(), expired.Email, "right", now, 10*time.Minute); !errors.Is(err, ErrInvalidVerifyCode) {
		t.Fatalf("expired code accepted: %v", err)
	}
}

func TestPasswordResetIsOneTimeAndInvalidatesSessions(t *testing.T) {
	service, _, mailer := newEmailTestService(t, false)
	ctx := context.Background()
	pair, err := service.Register(ctx, "reset@example.com", "secure123", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.RequestPasswordReset(ctx, "missing@example.com"); err != nil {
		t.Fatal(err)
	}
	if mailer.resetSends != 0 {
		t.Fatal("unknown email caused a reset delivery")
	}
	if err := service.RequestPasswordReset(ctx, "RESET@example.com"); err != nil {
		t.Fatal(err)
	}
	if mailer.resetEmail != "reset@example.com" {
		t.Fatalf("unexpected reset recipient %q", mailer.resetEmail)
	}
	parsed, err := url.Parse(mailer.resetURL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "https" || parsed.Host != "console.unaapi.example" || parsed.Path != "/base/reset-password" {
		t.Fatalf("unexpected reset URL %q", mailer.resetURL)
	}
	token := parsed.Query().Get("token")
	if len(token) != 67 {
		t.Fatalf("unexpected reset token length %d", len(token))
	}
	if err := service.ResetPassword(ctx, token, "newsecure456"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, pair.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("old access token survived reset: %v", err)
	}
	if _, err := service.Refresh(ctx, pair.RefreshToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("old refresh token survived reset: %v", err)
	}
	if _, err := service.Login(ctx, "reset@example.com", "secure123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password survived reset: %v", err)
	}
	if _, err := service.Login(ctx, "reset@example.com", "newsecure456"); err != nil {
		t.Fatalf("new password login failed: %v", err)
	}
	if err := service.ResetPassword(ctx, token, "another789"); !errors.Is(err, ErrInvalidResetToken) {
		t.Fatalf("reset token was reusable: %v", err)
	}
}

func TestMailFailureCleanupAndResetEnumerationSafety(t *testing.T) {
	service, _, mailer := newEmailTestService(t, false)
	ctx := context.Background()
	mailer.failVerification = true
	if err := service.SendRegistrationCode(ctx, "retry@example.com"); err == nil {
		t.Fatal("expected verification delivery failure")
	}
	mailer.failVerification = false
	if err := service.SendRegistrationCode(ctx, "retry@example.com"); err != nil {
		t.Fatalf("challenge cleanup did not permit retry: %v", err)
	}

	if _, err := service.Register(ctx, "reset-failure@example.com", "secure123", ""); err != nil {
		t.Fatal(err)
	}
	mailer.failReset = true
	if err := service.RequestPasswordReset(ctx, "reset-failure@example.com"); err != nil {
		t.Fatalf("delivery failure leaked through reset response: %v", err)
	}
	mailer.failReset = false
	if err := service.RequestPasswordReset(ctx, "reset-failure@example.com"); err != nil {
		t.Fatal(err)
	}
	if mailer.resetURL == "" {
		t.Fatal("reset retry was not delivered")
	}
}

func TestEmailConfigurationValidation(t *testing.T) {
	store := NewMemoryStore()
	mailer := &captureMailer{}
	base := Config{Secret: []byte("0123456789abcdef0123456789abcdef"), Verification: store, Mailer: mailer, ConsoleBaseURL: "https://console.example"}
	if _, err := NewService(store, store, base); err == nil {
		t.Fatal("expected short AUTH_CODE_SECRET rejection")
	}
	base.VerificationSecret = []byte("abcdef0123456789abcdef0123456789")
	base.ConsoleBaseURL = "javascript:alert(1)"
	if _, err := NewService(store, store, base); err == nil {
		t.Fatal("expected unsafe console URL rejection")
	}
}

func TestVerificationLockoutBlocksNewChallengeUntilExpiry(t *testing.T) {
	store := NewMemoryStore()
	now := time.Now().UTC()
	challenge := EmailVerificationChallenge{Email: "locked@example.com", CodeHash: "right", AttemptsRemaining: 1, ExpiresAt: now.Add(time.Minute)}
	if err := store.SaveEmailVerification(context.Background(), challenge, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := store.ConsumeEmailVerification(context.Background(), challenge.Email, "wrong", now, 10*time.Minute); !errors.Is(err, ErrVerifyCodeLocked) {
		t.Fatalf("lockout not created: %v", err)
	}
	if err := store.SaveEmailVerification(context.Background(), challenge, time.Second); !errors.Is(err, ErrVerifyCodeLocked) {
		t.Fatalf("new challenge bypassed lockout: %v", err)
	}
	store.emailLockouts[challenge.Email] = now.Add(-time.Second)
	delete(store.emailCooldowns, challenge.Email)
	if err := store.SaveEmailVerification(context.Background(), challenge, time.Second); err != nil {
		t.Fatalf("expired lockout persisted: %v", err)
	}
}

type failingUserRepository struct{ *MemoryStore }

func (f failingUserRepository) ByEmail(context.Context, string) (User, error) {
	return User{}, errors.New("database unavailable")
}

func TestLoginDoesNotTreatRepositoryFailureAsUnknownUser(t *testing.T) {
	store := NewMemoryStore()
	service, err := NewService(failingUserRepository{store}, store, Config{Secret: []byte("0123456789abcdef0123456789abcdef"), BcryptCost: 4})
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Login(context.Background(), "person@example.com", "secure123")
	if err == nil || errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("repository failure was hidden as invalid credentials: %v", err)
	}
}

func TestChangePasswordInvalidatesExistingTokensAndReplacesCredential(t *testing.T) {
	service := newTestService(t)
	ctx := context.Background()
	pair, err := service.Register(ctx, "change@example.com", "secure123", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ChangePassword(ctx, pair.User.ID, "secure123", "strong456"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, pair.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("old access token remained valid: %v", err)
	}
	if _, err := service.Refresh(ctx, pair.RefreshToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("old refresh token remained valid: %v", err)
	}
	if _, err := service.Login(ctx, pair.User.Email, "secure123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password remained valid: %v", err)
	}
	if _, err := service.Login(ctx, pair.User.Email, "strong456"); err != nil {
		t.Fatalf("new password could not log in: %v", err)
	}
}

func TestChangePasswordRejectsInvalidCurrentPasswordWithoutMutation(t *testing.T) {
	store := NewMemoryStore()
	service, err := NewService(store, store, Config{Issuer: "test", Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: time.Minute, RefreshTTL: time.Hour, BcryptCost: 4})
	if err != nil {
		t.Fatal(err)
	}
	pair, err := service.Register(context.Background(), "unchanged@example.com", "secure123", "")
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.ByID(context.Background(), pair.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ChangePassword(context.Background(), pair.User.ID, "wrong123", "strong456"); !errors.Is(err, ErrInvalidCurrentPassword) {
		t.Fatalf("expected invalid current password, got %v", err)
	}
	after, err := store.ByID(context.Background(), pair.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	if before.PasswordHash != after.PasswordHash || before.TokenVersion != after.TokenVersion {
		t.Fatalf("failed change mutated user: before=%+v after=%+v", before, after)
	}
	if _, err := service.Authenticate(context.Background(), pair.AccessToken); err != nil {
		t.Fatalf("access token was invalidated by rejected change: %v", err)
	}
}

func TestChangePasswordRejectsSameWeakAndUnknownUser(t *testing.T) {
	service := newTestService(t)
	pair, err := service.Register(context.Background(), "rules@example.com", "secure123", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ChangePassword(context.Background(), pair.User.ID, "secure123", "secure123"); !errors.Is(err, ErrPasswordUnchanged) {
		t.Fatalf("expected unchanged password rejection, got %v", err)
	}
	if err := service.ChangePassword(context.Background(), pair.User.ID, "secure123", "password"); !errors.Is(err, ErrPasswordPolicy) {
		t.Fatalf("expected weak password rejection, got %v", err)
	}
	if err := service.ChangePassword(context.Background(), "missing-user", "secure123", "strong456"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected safe missing-user error, got %v", err)
	}
}
