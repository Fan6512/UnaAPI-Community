package referral

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Service struct {
	repo         Repository
	now          func() time.Time
	retryCount   int
	codeByteSize int
}

func NewService(repo Repository) (*Service, error) {
	if repo == nil {
		return nil, errors.New("referral repository is required")
	}
	return &Service{repo: repo, now: time.Now, retryCount: 5, codeByteSize: 8}, nil
}

func (s *Service) TrackRegistration(ctx context.Context, userID, referralCode string, at time.Time) error {
	// 注册先落自己的 referral profile，再尝试绑定邀请关系，避免邀请链依赖注册后续补查询。
	if _, err := s.ensureProfile(ctx, userID, at); err != nil {
		return err
	}
	referralCode = strings.ToLower(strings.TrimSpace(referralCode))
	if referralCode == "" {
		return nil
	}
	inviter, err := s.repo.ProfileByCode(ctx, referralCode)
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrReferralCodeNotFound) {
			return ErrReferralCodeNotFound
		}
		return err
	}
	if inviter.UserID == userID {
		return ErrSelfInvite
	}
	if _, err := s.repo.LinkByInvitedUser(ctx, userID); err == nil {
		return ErrAlreadyBound
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	linkID, err := randomHex(16)
	if err != nil {
		return fmt.Errorf("generate referral link id: %w", err)
	}
	link := Link{
		ID:                   linkID,
		InvitedUserID:        userID,
		InviterUserID:        inviter.UserID,
		InviterRoleSnapshot:  inviter.Role,
		ReferralCodeSnapshot: inviter.ReferralCode,
		Source:               LinkSourceRegister,
		Status:               LinkStatusActive,
		BoundAt:              at.UTC(),
		UpdatedAt:            at.UTC(),
	}
	if _, err := s.repo.BindLink(ctx, link); err != nil {
		if errors.Is(err, ErrAlreadyBound) {
			return ErrAlreadyBound
		}
		return err
	}
	return nil
}

func (s *Service) TrackRegistrationWithFingerprint(ctx context.Context, userID, referralCode, ipHash, deviceHash string, at time.Time) error {
	if err := s.TrackRegistration(ctx, userID, referralCode, at); err != nil {
		return err
	}
	if repo, ok := s.repo.(RegistrationFingerprintRepository); ok {
		return repo.SetRegistrationFingerprints(ctx, strings.TrimSpace(userID), strings.TrimSpace(ipHash), strings.TrimSpace(deviceHash))
	}
	return nil
}

func (s *Service) GetOverview(ctx context.Context, userID string) (Overview, error) {
	now := s.now().UTC()
	profile, err := s.ensureProfile(ctx, userID, now)
	if err != nil {
		return Overview{}, err
	}
	count, err := s.repo.CountInvitees(ctx, userID)
	if err != nil {
		return Overview{}, err
	}
	commission, err := s.repo.CommissionAccountByUserID(ctx, userID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Overview{}, err
	}
	rule, err := s.repo.ActiveRule(ctx, now)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Overview{}, err
	}
	var currentRule *Rule
	if err == nil {
		currentRule = &rule
	}
	return Overview{Profile: profile, InviteCount: count, CommissionAccount: commission, CurrentRule: currentRule}, nil
}

func (s *Service) MarkAgent(ctx context.Context, targetUserID, actorUserID, reason string, at time.Time) (Profile, error) {
	targetUserID = strings.TrimSpace(targetUserID)
	actorUserID = strings.TrimSpace(actorUserID)
	if targetUserID == "" || actorUserID == "" {
		return Profile{}, ErrInvalidArgument
	}
	if reason = strings.TrimSpace(reason); reason == "" {
		reason = "管理员手动标记代理"
	}
	if _, err := s.ensureProfile(ctx, targetUserID, at); err != nil {
		return Profile{}, err
	}
	return s.repo.MarkAgent(ctx, targetUserID, actorUserID, reason, at.UTC())
}

func (s *Service) AdminProfiles(ctx context.Context, filter ProfileFilter) ([]Profile, error) {
	page, err := normalizeLedgerPage(filter.LedgerPage)
	if err != nil {
		return nil, err
	}
	filter.LedgerPage = page
	if filter.Role != "" && filter.Role != string(RoleUser) && filter.Role != string(RoleAgent) {
		return nil, ErrInvalidArgument
	}
	if filter.AgentStatus != "" {
		switch AgentStatus(filter.AgentStatus) {
		case AgentStatusNone, AgentStatusActive, AgentStatusPaused, AgentStatusRevoked:
		default:
			return nil, ErrInvalidArgument
		}
	}
	return s.repo.ListProfilesAdmin(ctx, filter)
}
func (s *Service) AdminAuditLogs(ctx context.Context, filter AuditLogFilter) ([]AdminAuditLog, error) {
	page, err := normalizeLedgerPage(filter.LedgerPage)
	if err != nil {
		return nil, err
	}
	filter.LedgerPage = page
	return s.repo.ListAuditLogsAdmin(ctx, filter)
}
func (s *Service) PauseAgent(ctx context.Context, userID, actorID, reason string, at time.Time) (Profile, error) {
	if strings.TrimSpace(reason) == "" {
		return Profile{}, ErrInvalidArgument
	}
	return s.repo.PauseAgent(ctx, strings.TrimSpace(userID), strings.TrimSpace(actorID), strings.TrimSpace(reason), at.UTC())
}
func (s *Service) ResumeAgent(ctx context.Context, userID, actorID, reason string, at time.Time) (Profile, error) {
	if strings.TrimSpace(reason) == "" {
		return Profile{}, ErrInvalidArgument
	}
	return s.repo.ResumeAgent(ctx, strings.TrimSpace(userID), strings.TrimSpace(actorID), strings.TrimSpace(reason), at.UTC())
}

func (s *Service) ensureProfile(ctx context.Context, userID string, at time.Time) (Profile, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return Profile{}, ErrInvalidArgument
	}
	var lastErr error
	for attempt := 0; attempt < s.retryCount; attempt++ {
		// 邀请码是独立唯一键，生成后如果撞库就换一个重试，不把碰撞暴露给上层。
		code, err := s.generateCode()
		if err != nil {
			return Profile{}, err
		}
		profile, err := s.repo.EnsureProfile(ctx, Profile{
			UserID:       userID,
			ReferralCode: code,
			Role:         RoleUser,
			AgentStatus:  AgentStatusNone,
			CreatedAt:    at.UTC(),
			UpdatedAt:    at.UTC(),
		})
		if err == nil {
			return profile, nil
		}
		if errors.Is(err, ErrReferralCodeExists) {
			lastErr = err
			continue
		}
		return Profile{}, err
	}
	if lastErr != nil {
		return Profile{}, lastErr
	}
	return Profile{}, ErrReferralCodeExists
}

func (s *Service) generateCode() (string, error) {
	size := s.codeByteSize
	if size <= 0 {
		size = 8
	}
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func randomHex(size int) (string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
