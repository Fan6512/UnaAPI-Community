package channeladmin

import (
	"context"
	"errors"
	"testing"
)

type adoptionCapture struct {
	*Memory
	calls    int
	mutation ChannelMutation
}

func (r *adoptionCapture) ApplyChannelMutation(_ context.Context, m ChannelMutation) (Channel, error) {
	r.calls++
	r.mutation = m
	return Channel{ID: m.Channel.ID}, nil
}

func TestLegacyAdoptionAdminBoundary(t *testing.T) {
	r := &adoptionCapture{Memory: NewMemory()}
	s, _ := NewService(r, testKeyring(t, "v1"), ConnectionTester{})
	input := LegacyAdoption{MappingID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ExpectedMappingVersion: 1, RemoteChannelID: 99}
	for _, actor := range []Actor{{}, {UserID: testActorID, Role: "admin", Assurance: "mfa"}, {UserID: testActorID, Role: "viewer", Assurance: "step_up"}} {
		if _, err := s.AdoptLegacy(context.Background(), actor, testActorID, 1, input, "接管历史渠道", "adoption-key-1"); !errors.Is(err, ErrForbidden) {
			t.Fatalf("missing step-up accepted: %v", err)
		}
	}
	for _, bad := range []LegacyAdoption{{MappingID: input.MappingID, ExpectedMappingVersion: 1}, {MappingID: input.MappingID, RemoteChannelID: 99}, {MappingID: "invalid", ExpectedMappingVersion: 1, RemoteChannelID: 99}} {
		if _, err := s.AdoptLegacy(context.Background(), testActor(), testActorID, 1, bad, "接管历史渠道", "adoption-key-1"); !errors.Is(err, ErrValidation) {
			t.Fatalf("invalid adoption accepted: %v", err)
		}
	}
	if r.calls != 0 {
		t.Fatal("invalid requests reached repository")
	}
	if _, err := s.AdoptLegacy(context.Background(), testActor(), testActorID, 1, input, "接管历史渠道", "adoption-key-1"); err != nil {
		t.Fatal(err)
	}
	if r.calls != 1 || r.mutation.Kind != "adopt" || r.mutation.Adoption == nil || r.mutation.RequestHash == "" || r.mutation.AdoptionKeyring.CurrentVersion() != "v1" {
		t.Fatal("lost identity, keyring or receipt contract")
	}
	if _, err := NewMemory().ApplyChannelMutation(context.Background(), r.mutation); !errors.Is(err, ErrAdoptionBlocked) {
		t.Fatal("memory cannot establish remote identity")
	}
}
