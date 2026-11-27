package referral

import (
	"context"
	"errors"
	"testing"
	"time"
)

func newReferralTestService(t *testing.T) (*Service, *MemoryStore) {
	t.Helper()
	store := NewMemoryStore()
	service, err := NewService(store)
	if err != nil {
		t.Fatal(err)
	}
	return service, store
}

func TestTrackRegistrationCreatesProfileAndBind(t *testing.T) {
	service, store := newReferralTestService(t)
	ctx := context.Background()
	base := time.Date(2026, 8, 5, 10, 11, 12, 0, time.UTC)
	service.now = func() time.Time { return base }
	inviter, err := service.GetOverview(ctx, "inviter-id")
	if err != nil {
		t.Fatal(err)
	}
	if err = service.TrackRegistration(ctx, "invitee-id", inviter.Profile.ReferralCode, base); err != nil {
		t.Fatal(err)
	}
	if store.inviteCnt["inviter-id"] != 1 {
		t.Fatalf("unexpected invite count: %d", store.inviteCnt["inviter-id"])
	}
	link, err := store.LinkByInvitedUser(ctx, "invitee-id")
	if err != nil || link.InviterUserID != "inviter-id" || link.Status != LinkStatusActive {
		t.Fatalf("unexpected link: %+v err=%v", link, err)
	}
}

func TestTrackRegistrationRejectsSelfInviteAndDuplicateBinding(t *testing.T) {
	service, _ := newReferralTestService(t)
	ctx := context.Background()
	base := time.Date(2026, 8, 5, 10, 11, 12, 0, time.UTC)
	self, _ := service.GetOverview(ctx, "self-id")
	if err := service.TrackRegistration(ctx, "self-id", self.Profile.ReferralCode, base); !errors.Is(err, ErrSelfInvite) {
		t.Fatalf("self invite error=%v", err)
	}
	inviter, _ := service.GetOverview(ctx, "inviter-id")
	if err := service.TrackRegistration(ctx, "bound-id", inviter.Profile.ReferralCode, base); err != nil {
		t.Fatal(err)
	}
	if err := service.TrackRegistration(ctx, "bound-id", inviter.Profile.ReferralCode, base); !errors.Is(err, ErrAlreadyBound) {
		t.Fatalf("duplicate bind error=%v", err)
	}
}

func TestMarkAgentPromotesProfileAndStoresAudit(t *testing.T) {
	service, store := newReferralTestService(t)
	ctx := context.Background()
	base := time.Date(2026, 8, 5, 10, 11, 12, 0, time.UTC)
	if _, err := service.GetOverview(ctx, "target-id"); err != nil {
		t.Fatal(err)
	}
	updated, err := service.MarkAgent(ctx, "target-id", "admin-id", "", base)
	if err != nil || updated.Role != RoleAgent || updated.AgentStatus != AgentStatusActive || len(store.audits) != 1 {
		t.Fatalf("profile=%+v audits=%v err=%v", updated, store.audits, err)
	}
}

func TestEvaluateRiskSignalsCoversInitialRules(t *testing.T) {
	got := EvaluateRiskSignals(RiskSignalInput{PayeeAccountHash: "p", KnownPayeeAccountHashes: []string{"p"}, RegistrationIPHash: "ip", KnownRegistrationIPs: []string{"ip"}, RegistrationDeviceHash: "d", KnownRegistrationDevices: []string{"d"}, WithdrawalCount: 5, SplitCount: 3, RefundWithinSeconds: 60, NoRealConsumption: true})
	for _, want := range []string{"same_payee_account", "same_registration_ip", "same_registration_device", "high_frequency_withdrawal", "split_withdrawal", "rapid_refund", "no_real_consumption"} {
		found := false
		for _, value := range got {
			if value == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing risk signal %q in %v", want, got)
		}
	}
}

func TestGetOverviewKeepsHistoricalCommissionReadOnly(t *testing.T) {
	service, store := newReferralTestService(t)
	store.commission["inviter-id"] = CommissionAccount{UserID: "inviter-id", AvailableAmount: 123}
	overview, err := service.GetOverview(context.Background(), "inviter-id")
	if err != nil || overview.CurrentRule == nil || overview.CommissionAccount.AvailableAmount != 123 {
		t.Fatalf("overview=%+v err=%v", overview, err)
	}
}
