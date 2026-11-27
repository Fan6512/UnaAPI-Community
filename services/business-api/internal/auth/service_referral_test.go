package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
)

type recordingReferralTracker struct {
	calls        int
	userID       string
	referralCode string
	at           time.Time
	err          error
}

func (r *recordingReferralTracker) TrackRegistration(_ context.Context, userID, referralCode string, at time.Time) error {
	r.calls++
	r.userID = userID
	r.referralCode = referralCode
	r.at = at
	return r.err
}

func TestRegisterWithReferralCodeInvokesTrackerBestEffort(t *testing.T) {
	store := NewMemoryStore()
	tracker := &recordingReferralTracker{err: errors.New("referral store unavailable")}
	service, err := NewService(store, store, Config{
		Issuer: "test", Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: time.Minute,
		RefreshTTL: time.Hour, BcryptCost: 4, Referral: tracker,
	})
	if err != nil {
		t.Fatal(err)
	}
	pair, err := service.RegisterWithReferralCode(context.Background(), risk.RequestContext{}, "ref@example.com", "secure123", "", "invite-code")
	if err != nil {
		t.Fatalf("registration was blocked by referral tracker failure: %v", err)
	}
	if pair.User.Email != "ref@example.com" {
		t.Fatalf("unexpected user: %+v", pair.User)
	}
	if tracker.calls != 1 || tracker.userID != pair.User.ID || tracker.referralCode != "invite-code" {
		t.Fatalf("unexpected tracker call: %#v", tracker)
	}
}
