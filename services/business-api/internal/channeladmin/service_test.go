package channeladmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

const testActorID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func testActor() Actor {
	return Actor{UserID: testActorID, Role: "admin", Assurance: "step_up", RequestID: "req", IP: "127.0.0.1"}
}
func testChannelInput() ChannelInput {
	return ChannelInput{Name: "CMCC Primary", Provider: "cmcc", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), DefaultPriority: 10, DefaultWeight: 2, Status: "active"}
}
func testKeyring(t *testing.T, current string) secretbox.Keyring {
	t.Helper()
	ring, err := secretbox.NewKeyring(current, map[string][]byte{"v1": bytes.Repeat([]byte{1}, 32), "v2": bytes.Repeat([]byte{2}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	return ring
}

func TestImageConfirmationRequiresAdminStepUp(t *testing.T) {
	s := &Service{}
	for _, actor := range []Actor{
		{UserID: testActorID, Role: "viewer", Assurance: "step_up"},
		{UserID: testActorID, Role: "admin", Assurance: "basic"},
	} {
		if _, err := s.ConfirmImage(context.Background(), actor, testActorID, ImageConfirmation{Reason: "review contract"}, "stable-command"); !errors.Is(err, ErrForbidden) {
			t.Fatalf("accepted actor %+v: %v", actor, err)
		}
	}
	if _, err := s.ConfirmImage(context.Background(), testActor(), testActorID, ImageConfirmation{Reason: "review contract"}, ""); !errors.Is(err, ErrValidation) {
		t.Fatalf("accepted request with no idempotency key: %v", err)
	}
}

func TestServiceCredentialLifecycleIsRedactedAndIdempotent(t *testing.T) {
	repo := NewMemory()
	service, err := NewService(repo, testKeyring(t, "v1"), ConnectionTester{Policy: TargetPolicy{AllowedHosts: []string{"api.example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	created, err := service.Create(context.Background(), testActor(), testChannelInput(), "secret-one", "创建渠道", "idem-create-0001")
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(created)
	if bytes.Contains(encoded, []byte("secret-one")) || bytes.Contains(encoded, []byte("ciphertext")) || created.Credential == nil || created.Credential.SecretKEKVersion != "v1" {
		t.Fatalf("credential leaked or metadata missing: %s", encoded)
	}
	replayed, err := service.Create(context.Background(), testActor(), testChannelInput(), "secret-one", "创建渠道", "idem-create-0001")
	if err != nil || replayed.ID != created.ID {
		t.Fatalf("replay: %+v %v", replayed, err)
	}
	if _, err = service.Create(context.Background(), testActor(), testChannelInput(), "secret-two", "创建渠道", "idem-create-0001"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected idempotency conflict, got %v", err)
	}
	oldEnvelope, _, err := repo.GetCredentialEnvelope(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	rotating, _ := NewService(repo, testKeyring(t, "v2"), ConnectionTester{Policy: TargetPolicy{AllowedHosts: []string{"api.example.com"}}})
	rotated, err := rotating.RotateCredential(context.Background(), testActor(), created.ID, 1, "secret-two", "轮换凭据", "idem-rotate-0001")
	if err != nil {
		t.Fatal(err)
	}
	if rotated.Credential == nil || rotated.Credential.Version != 2 || rotated.Credential.SecretKEKVersion != "v2" {
		t.Fatalf("unexpected rotated metadata: %+v", rotated.Credential)
	}
	oldPlaintext, err := testKeyring(t, "v2").Open(secretbox.Sealed{KEKVersion: oldEnvelope.KEKVersion, Nonce: oldEnvelope.Nonce, Ciphertext: oldEnvelope.Ciphertext}, CredentialAAD(created.ID))
	if err != nil || string(oldPlaintext) != "secret-one" {
		t.Fatalf("old KEK unreadable: %v", err)
	}
	clear(oldPlaintext)
	if _, err = rotating.RotateCredential(context.Background(), testActor(), created.ID, 1, "secret-three", "轮换凭据", "idem-rotate-0002"); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected credential version conflict, got %v", err)
	}
}

func TestServiceMappingOptimisticLockAllowsOneWinner(t *testing.T) {
	repo := NewMemory()
	service, _ := NewService(repo, testKeyring(t, "v1"), ConnectionTester{Policy: TargetPolicy{AllowedHosts: []string{"api.example.com"}}})
	channel, err := service.Create(context.Background(), testActor(), testChannelInput(), "secret", "创建渠道", "idem-create-map")
	if err != nil {
		t.Fatal(err)
	}
	input := MappingInput{Model: "deepseek-v3", UpstreamModel: "DeepSeek-V3.1", Priority: 10, Weight: 2, CostRatio: "1.0000", Status: "active", VerificationEvidence: json.RawMessage(`{"verified":true}`)}
	mapping, err := service.CreateMapping(context.Background(), testActor(), channel.ID, input, "创建映射", "idem-map-create")
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := service.CreateMapping(context.Background(), testActor(), channel.ID, input, "创建映射", "idem-map-create")
	if err != nil || replayed.ID != mapping.ID {
		t.Fatalf("mapping replay: %+v %v", replayed, err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	errorsSeen := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			value := input
			value.Weight = int64(index + 3)
			_, updateErr := service.UpdateMapping(context.Background(), testActor(), channel.ID, mapping.ID, 1, value, "并发更新", fmt.Sprintf("idem-map-update-%d", index))
			errorsSeen <- updateErr
		}(i)
	}
	close(start)
	wg.Wait()
	close(errorsSeen)
	succeeded, conflicted := 0, 0
	for updateErr := range errorsSeen {
		if updateErr == nil {
			succeeded++
		} else if errors.Is(updateErr, ErrVersionConflict) {
			conflicted++
		} else {
			t.Fatalf("unexpected error: %v", updateErr)
		}
	}
	if succeeded != 1 || conflicted != 1 {
		t.Fatalf("success=%d conflict=%d", succeeded, conflicted)
	}
}
