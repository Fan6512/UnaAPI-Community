package delivery

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

var testRawKey = []byte("sk-una-" + strings.Repeat("A", 48))

type testDelivery struct {
	mini   *miniredis.Miniredis
	client *redis.Client
	store  *Store
	now    *time.Time
}

func newTestDelivery(t *testing.T, versions map[string][]byte, current string, logger Logger) testDelivery {
	t.Helper()
	now := time.Date(2026, 7, 14, 2, 0, 0, 0, time.UTC)
	mini := miniredis.RunT(t)
	mini.SetTime(now)
	client := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	keyring, err := NewKeyring(current, versions)
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(client, keyring, Config{Logger: logger, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return testDelivery{mini: mini, client: client, store: store, now: &now}
}

func (d testDelivery) advance(duration time.Duration) {
	*d.now = d.now.Add(duration)
	d.mini.FastForward(duration)
}

func testVersions() map[string][]byte {
	return map[string][]byte{
		"k1": bytes.Repeat([]byte{0x11}, 32),
		"k2": bytes.Repeat([]byte{0x22}, 32),
	}
}

func testPut(now time.Time, keyID string) PutCommand {
	return PutCommand{
		APIKeyID: keyID, UserID: "user-a", OperationID: "operation-1",
		RawKey: append([]byte(nil), testRawKey...), ExpiresAt: now.Add(15 * time.Minute),
	}
}

func testAPIKey(t *testing.T, command PutCommand) apikey.APIKey {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword(command.RawKey, bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	expiresAt := command.ExpiresAt
	return apikey.APIKey{
		ID: command.APIKeyID, UserID: command.UserID, ProvisionOperationID: command.OperationID,
		Status: apikey.StatusActive, DeliveryStatus: apikey.DeliveryReady,
		DeliveryExpiresAt: &expiresAt, KeyHashSecure: string(hash),
	}
}

func TestLoadKeyringFileIsStrictAndRequiresAES256(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keyring.json")
	payload := `{"current_version":"k2","keys":{"k1":"` + base64.StdEncoding.EncodeToString(testVersions()["k1"]) + `","k2":"` + base64.StdEncoding.EncodeToString(testVersions()["k2"]) + `"}}`
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	keyring, err := LoadKeyringFile(path, true)
	if err != nil || keyring.CurrentVersion() != "k2" {
		t.Fatalf("load keyring: %v version=%q", err, keyring.CurrentVersion())
	}

	for name, invalid := range map[string]string{
		"unknown field":   `{"current_version":"k1","keys":{"k1":"` + base64.StdEncoding.EncodeToString(testVersions()["k1"]) + `"},"extra":true}`,
		"short key":       `{"current_version":"k1","keys":{"k1":"` + base64.StdEncoding.EncodeToString([]byte("short")) + `"}}`,
		"missing current": `{"current_version":"k2","keys":{"k1":"` + base64.StdEncoding.EncodeToString(testVersions()["k1"]) + `"}}`,
		"trailing json":   payload + `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			invalidPath := filepath.Join(t.TempDir(), "keyring.json")
			if err := os.WriteFile(invalidPath, []byte(invalid), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadKeyringFile(invalidPath, false); !errors.Is(err, ErrInvalidKeyring) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	if runtime.GOOS != "windows" {
		publicPath := filepath.Join(t.TempDir(), "public-keyring.json")
		if err := os.WriteFile(publicPath, []byte(payload), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadKeyringFile(publicPath, true); !errors.Is(err, ErrInsecureKeyringFile) {
			t.Fatalf("want private-permission failure, got %v", err)
		}
	}
}

func TestPutIfAbsentEncryptsWithAbsoluteTTLAndUniqueNonce(t *testing.T) {
	delivery := newTestDelivery(t, testVersions(), "k1", nil)
	first := testPut(*delivery.now, "key-1")
	if err := delivery.store.PutIfAbsent(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	payload, err := delivery.client.Get(context.Background(), delivery.store.redisKey(first.APIKeyID)).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	var firstEnvelope envelope
	if err := json.Unmarshal(payload, &firstEnvelope); err != nil {
		t.Fatal(err)
	}
	if firstEnvelope.ContractVersion != ContractVersion || firstEnvelope.KEKVersion != "k1" || len(firstEnvelope.Nonce) != 12 {
		t.Fatalf("unexpected envelope metadata: %+v", firstEnvelope)
	}
	if bytes.Contains(payload, first.RawKey) || bytes.Contains(firstEnvelope.Ciphertext, first.RawKey) {
		t.Fatal("Redis envelope contains plaintext key")
	}
	ttl := delivery.mini.TTL(delivery.store.redisKey(first.APIKeyID))
	if ttl <= 14*time.Minute+58*time.Second || ttl > 15*time.Minute {
		t.Fatalf("unexpected absolute TTL: %v", ttl)
	}

	second := testPut(*delivery.now, "key-2")
	if err := delivery.store.PutIfAbsent(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	secondPayload, _ := delivery.client.Get(context.Background(), delivery.store.redisKey(second.APIKeyID)).Bytes()
	var secondEnvelope envelope
	if err := json.Unmarshal(secondPayload, &secondEnvelope); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(firstEnvelope.Nonce, secondEnvelope.Nonce) {
		t.Fatal("AES-GCM nonce was reused")
	}
}

func TestPutIfAbsentReplayDoesNotOverwriteOrExtendTTL(t *testing.T) {
	delivery := newTestDelivery(t, testVersions(), "k1", nil)
	command := testPut(*delivery.now, "key-1")
	if err := delivery.store.PutIfAbsent(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	key := delivery.store.redisKey(command.APIKeyID)
	before, _ := delivery.client.Get(context.Background(), key).Bytes()
	delivery.advance(2 * time.Minute)
	if err := delivery.store.PutIfAbsent(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	after, _ := delivery.client.Get(context.Background(), key).Bytes()
	if !bytes.Equal(before, after) {
		t.Fatal("idempotent replay overwrote the envelope")
	}
	if ttl := delivery.mini.TTL(key); ttl <= 12*time.Minute+58*time.Second || ttl > 13*time.Minute {
		t.Fatalf("replay extended or corrupted TTL: %v", ttl)
	}

	changedRaw := command
	changedRaw.RawKey = []byte("sk-una-" + strings.Repeat("B", 48))
	if err := delivery.store.PutIfAbsent(context.Background(), changedRaw); !errors.Is(err, ErrDeliveryMismatch) {
		t.Fatalf("changed raw key error: %v", err)
	}
	changedOperation := command
	changedOperation.OperationID = "operation-2"
	if err := delivery.store.PutIfAbsent(context.Background(), changedOperation); !errors.Is(err, ErrDeliveryMismatch) {
		t.Fatalf("changed operation error: %v", err)
	}
	changedExpiry := command
	changedExpiry.ExpiresAt = changedExpiry.ExpiresAt.Add(time.Minute)
	if err := delivery.store.PutIfAbsent(context.Background(), changedExpiry); !errors.Is(err, ErrDeliveryMismatch) {
		t.Fatalf("changed expiry error: %v", err)
	}
	finalPayload, _ := delivery.client.Get(context.Background(), key).Bytes()
	if !bytes.Equal(before, finalPayload) {
		t.Fatal("mismatch replay overwrote the envelope")
	}
}

func TestPutOrReplayReturnsOriginalExpiryWithoutExtendingTTL(t *testing.T) {
	delivery := newTestDelivery(t, testVersions(), "k1", nil)
	command := testPut(*delivery.now, "key-1")
	actual, err := delivery.store.PutOrReplay(context.Background(), command)
	if err != nil || !actual.Equal(command.ExpiresAt) {
		t.Fatalf("first write expiry=%s err=%v", actual, err)
	}
	key := delivery.store.redisKey(command.APIKeyID)
	before, _ := delivery.client.Get(context.Background(), key).Bytes()
	delivery.advance(2 * time.Minute)
	retry := command
	retry.ExpiresAt = delivery.now.Add(15 * time.Minute)
	actual, err = delivery.store.PutOrReplay(context.Background(), retry)
	if err != nil {
		t.Fatal(err)
	}
	if !actual.Equal(command.ExpiresAt) {
		t.Fatalf("replay expiry=%s, want original %s", actual, command.ExpiresAt)
	}
	after, _ := delivery.client.Get(context.Background(), key).Bytes()
	if !bytes.Equal(before, after) {
		t.Fatal("provision replay overwrote the envelope")
	}
	if ttl := delivery.mini.TTL(key); ttl <= 12*time.Minute+58*time.Second || ttl > 13*time.Minute {
		t.Fatalf("provision replay extended or corrupted TTL: %v", ttl)
	}
}

func TestPutIfAbsentRejectsExpiredOrInvalidSecret(t *testing.T) {
	delivery := newTestDelivery(t, testVersions(), "k1", nil)
	expired := testPut(*delivery.now, "key-1")
	expired.ExpiresAt = delivery.now.Add(-time.Second)
	if err := delivery.store.PutIfAbsent(context.Background(), expired); !errors.Is(err, apikey.ErrSecretExpired) {
		t.Fatalf("expired result: %v", err)
	}
	invalid := testPut(*delivery.now, "key-2")
	invalid.RawKey = []byte("not-an-una-key")
	if err := delivery.store.PutIfAbsent(context.Background(), invalid); !errors.Is(err, ErrInvalidDelivery) {
		t.Fatalf("invalid secret result: %v", err)
	}
}

func TestConsumeClaimsBeforeDecryptAndDeletesOnlyAfterSuccess(t *testing.T) {
	delivery := newTestDelivery(t, testVersions(), "k1", nil)
	command := testPut(*delivery.now, "key-1")
	if err := delivery.store.PutIfAbsent(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	key := testAPIKey(t, command)
	claimed := false
	secret, err := delivery.store.Consume(context.Background(), key, func() (bool, error) {
		claimed = true
		if !delivery.mini.Exists(delivery.store.redisKey(key.ID)) {
			t.Fatal("delivery deleted before MySQL claim")
		}
		return true, nil
	})
	if err != nil || !claimed || !bytes.Equal(secret, command.RawKey) {
		t.Fatalf("consume failed: claimed=%v err=%v", claimed, err)
	}
	if delivery.mini.Exists(delivery.store.redisKey(key.ID)) {
		t.Fatal("delivery remained after successful consume")
	}
}

func TestConsumeMissingAndCASLoserDoNotRevealOrDelete(t *testing.T) {
	delivery := newTestDelivery(t, testVersions(), "k1", nil)
	command := testPut(*delivery.now, "key-1")
	key := testAPIKey(t, command)
	claimed := false
	if secret, err := delivery.store.Consume(context.Background(), key, func() (bool, error) {
		claimed = true
		return true, nil
	}); !errors.Is(err, apikey.ErrDeliveryNotFound) || secret != nil || claimed {
		t.Fatalf("missing result: claimed=%v secret=%q err=%v", claimed, secret, err)
	}

	if err := delivery.store.PutIfAbsent(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	if secret, err := delivery.store.Consume(context.Background(), key, func() (bool, error) { return false, nil }); !errors.Is(err, apikey.ErrConflict) || secret != nil {
		t.Fatalf("CAS loser result: secret=%q err=%v", secret, err)
	}
	if !delivery.mini.Exists(delivery.store.redisKey(key.ID)) {
		t.Fatal("CAS loser deleted delivery")
	}
}

func TestConsumeFailsClosedAfterClaimForTamperAADAndUnknownKEK(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*envelope, *apikey.APIKey)
		want   error
	}{
		{name: "ciphertext tamper", mutate: func(value *envelope, _ *apikey.APIKey) { value.Ciphertext[0] ^= 0xff }, want: ErrCorruptDelivery},
		{name: "user AAD mismatch", mutate: func(_ *envelope, key *apikey.APIKey) { key.UserID = "user-b" }, want: ErrCorruptDelivery},
		{name: "wrong operation", mutate: func(value *envelope, _ *apikey.APIKey) { value.OperationID = "operation-2" }, want: ErrDeliveryMismatch},
		{name: "wrong expiry", mutate: func(value *envelope, _ *apikey.APIKey) { value.ExpiresAtUnixMS++ }, want: ErrDeliveryMismatch},
		{name: "unknown KEK", mutate: func(value *envelope, _ *apikey.APIKey) { value.KEKVersion = "removed" }, want: ErrUnknownKEK},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			delivery := newTestDelivery(t, testVersions(), "k1", nil)
			command := testPut(*delivery.now, "key-1")
			if err := delivery.store.PutIfAbsent(context.Background(), command); err != nil {
				t.Fatal(err)
			}
			key := testAPIKey(t, command)
			redisKey := delivery.store.redisKey(command.APIKeyID)
			payload, _ := delivery.client.Get(context.Background(), redisKey).Bytes()
			var value envelope
			if err := json.Unmarshal(payload, &value); err != nil {
				t.Fatal(err)
			}
			test.mutate(&value, &key)
			if test.name != "user AAD mismatch" {
				mutated, _ := json.Marshal(value)
				if err := delivery.client.Set(context.Background(), redisKey, mutated, 10*time.Minute).Err(); err != nil {
					t.Fatal(err)
				}
			}
			claimed := false
			secret, err := delivery.store.Consume(context.Background(), key, func() (bool, error) {
				claimed = true
				return true, nil
			})
			if !claimed || secret != nil || !errors.Is(err, test.want) {
				t.Fatalf("claimed=%v secret=%q err=%v", claimed, secret, err)
			}
			if !delivery.mini.Exists(redisKey) {
				t.Fatal("failed post-CAS verification unexpectedly deleted delivery")
			}
		})
	}
}

func TestConsumeVerifiesSecureHashAfterClaim(t *testing.T) {
	delivery := newTestDelivery(t, testVersions(), "k1", nil)
	command := testPut(*delivery.now, "key-1")
	if err := delivery.store.PutIfAbsent(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	key := testAPIKey(t, command)
	wrongHash, err := bcrypt.GenerateFromPassword([]byte("different"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	key.KeyHashSecure = string(wrongHash)
	claimed := false
	secret, err := delivery.store.Consume(context.Background(), key, func() (bool, error) {
		claimed = true
		return true, nil
	})
	if !claimed || secret != nil || !errors.Is(err, ErrDeliveryMismatch) {
		t.Fatalf("claimed=%v secret=%q err=%v", claimed, secret, err)
	}
}

func TestRotationReadsPreviousKEKWithoutRewriting(t *testing.T) {
	initial := newTestDelivery(t, testVersions(), "k1", nil)
	command := testPut(*initial.now, "key-1")
	if err := initial.store.PutIfAbsent(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	before, _ := initial.client.Get(context.Background(), initial.store.redisKey(command.APIKeyID)).Bytes()
	rotatedRing, err := NewKeyring("k2", testVersions())
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := NewStore(initial.client, rotatedRing, Config{Now: func() time.Time { return *initial.now }})
	if err != nil {
		t.Fatal(err)
	}
	if err := rotated.PutIfAbsent(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	after, _ := initial.client.Get(context.Background(), rotated.redisKey(command.APIKeyID)).Bytes()
	if !bytes.Equal(before, after) {
		t.Fatal("KEK rotation rewrote existing delivery")
	}
}

type deleteFailClient struct{ redis.UniversalClient }

func (c deleteFailClient) Del(context.Context, ...string) *redis.IntCmd {
	return redis.NewIntResult(0, errors.New("delete unavailable"))
}

func TestDeleteFailureReturnsSecretWithoutReopeningAndLogsNoMaterial(t *testing.T) {
	var logs bytes.Buffer
	delivery := newTestDelivery(t, testVersions(), "k1", log.New(&logs, "", 0))
	command := testPut(*delivery.now, "key-1")
	if err := delivery.store.PutIfAbsent(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(deleteFailClient{delivery.client}, delivery.store.keyring, Config{Logger: log.New(&logs, "", 0), Now: func() time.Time { return *delivery.now }})
	if err != nil {
		t.Fatal(err)
	}
	secret, err := store.Consume(context.Background(), testAPIKey(t, command), func() (bool, error) { return true, nil })
	if err != nil || !bytes.Equal(secret, command.RawKey) {
		t.Fatalf("delete failure changed consume result: secret=%q err=%v", secret, err)
	}
	text := logs.String()
	if !strings.Contains(text, "api_key_delivery_delete_failed") || !strings.Contains(text, command.APIKeyID) {
		t.Fatalf("missing stable delete warning: %q", text)
	}
	payload, _ := delivery.client.Get(context.Background(), delivery.store.redisKey(command.APIKeyID)).Bytes()
	if strings.Contains(text, string(command.RawKey)) || strings.Contains(text, string(payload)) {
		t.Fatalf("delete warning leaked delivery material: %q", text)
	}
}

func TestErrorsNeverContainSecretOrEnvelope(t *testing.T) {
	delivery := newTestDelivery(t, testVersions(), "k1", nil)
	command := testPut(*delivery.now, "key-1")
	if err := delivery.store.PutIfAbsent(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	payload, _ := delivery.client.Get(context.Background(), delivery.store.redisKey(command.APIKeyID)).Bytes()
	mismatch := command
	mismatch.RawKey = []byte("sk-una-" + strings.Repeat("B", 48))
	err := delivery.store.PutIfAbsent(context.Background(), mismatch)
	if !errors.Is(err, ErrDeliveryMismatch) {
		t.Fatalf("unexpected mismatch error: %v", err)
	}
	text := err.Error()
	if strings.Contains(text, string(command.RawKey)) || strings.Contains(text, string(mismatch.RawKey)) || strings.Contains(text, string(payload)) {
		t.Fatalf("error leaked delivery material: %q", text)
	}
}
