package auth

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
)

type competingWeChatIdentity struct {
	*MemoryIdentityRepository
	winner string
}

func (r competingWeChatIdentity) Bind(ctx context.Context, provider, subject, _ string, at time.Time) error {
	if err := r.MemoryIdentityRepository.Bind(ctx, provider, subject, r.winner, at); err != nil {
		return err
	}
	return ErrIdentityConflict
}

func TestWeChatFirstLoginStatusAndConflictRecovery(t *testing.T) {
	for _, race := range []string{"none", "duplicate email", "identity conflict"} {
		t.Run(race, func(t *testing.T) {
			ctx := context.Background()
			store := NewMemoryStore()
			if race == "duplicate email" {
				winner := User{ID: "email-winner", Email: "wechat_subject@identity.una.local", Role: "user", Status: "active", ProvisioningStatus: "ready", TokenVersion: 1, CreatedAt: time.Now().UTC()}
				event := OutboxEvent{ID: "winner-event", AggregateID: winner.ID, EventType: usercache.EventTypeStatusChanged, Payload: usercache.Snapshot{UserID: winner.ID, Status: "active", ProvisioningStatus: "ready", Version: 1}}
				if err := store.CreateWithOutbox(ctx, winner, event); err != nil {
					t.Fatal(err)
				}
			}
			var identities ExternalIdentityRepository = NewMemoryIdentityRepository()
			if race == "identity conflict" {
				winner := User{ID: "winner", Email: "winner@example.invalid", Role: "user", Status: "active", ProvisioningStatus: "ready", TokenVersion: 5, CreatedAt: time.Now().UTC()}
				if err := store.CreateWithOutbox(ctx, winner); err != nil {
					t.Fatal(err)
				}
				identities = competingWeChatIdentity{NewMemoryIdentityRepository(), winner.ID}
			}
			states := NewMemoryWeChatStateRepository()
			service, err := NewService(store, store, Config{Secret: []byte("0123456789abcdef0123456789abcdef"), BcryptCost: 4, WeChat: testWeChatClient{profile: WeChatProfile{UnionID: "subject"}}, ExternalIdentities: identities, WeChatState: states, WeChatLoginEnabled: true})
			if err != nil {
				t.Fatal(err)
			}
			for _, state := range []string{"first", "repeat"} {
				if err := states.SaveWeChatState(ctx, state, "/console", time.Now().Add(time.Minute)); err != nil {
					t.Fatal(err)
				}
				pair, path, err := service.WeChatLogin(ctx, state, "code")
				if err != nil || path != "/console" {
					t.Fatalf("login: path=%q err=%v", path, err)
				}
				bound, err := identities.ByProviderSubject(ctx, "wechat", "subject")
				if err != nil || pair.User.ID != bound || race == "identity conflict" && pair.User.ID != "winner" || race == "duplicate email" && pair.User.ID != "email-winner" {
					t.Fatalf("token must belong to bound user: id=%s bound=%s err=%v", pair.User.ID, bound, err)
				}
			}
			if len(store.outbox) != 1 {
				t.Fatalf("first login must emit exactly one status event: %d", len(store.outbox))
			}
			event := store.outbox[0]
			payload, err := json.Marshal(event.Payload)
			if err != nil {
				t.Fatal(err)
			}
			var snapshot usercache.Snapshot
			if err = json.Unmarshal(payload, &snapshot); err != nil {
				t.Fatal(err)
			}
			if event.ID == "" || event.EventType != usercache.EventTypeStatusChanged || snapshot.UserID != event.AggregateID || snapshot.Status != "active" || snapshot.ProvisioningStatus != "ready" || usercache.Validate(snapshot) != nil {
				t.Fatalf("incomplete initial event: event=%+v snapshot=%+v", event, snapshot)
			}
		})
	}
}
