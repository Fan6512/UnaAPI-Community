package redisrepo

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestLookupStoresOnlyVersionedHashAndSafeMetadata(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	repo := New(client, "una:{apikey}:lookup:")
	raw := "sk-una-super-secret-key"
	hash := apikey.LookupHash([]byte("0123456789abcdef0123456789abcdef"), raw)
	entry := apikey.LookupEntry{APIKeyID: "key-1", UserID: "user-1", Status: apikey.StatusActive}
	if err := repo.Put(context.Background(), "v1", hash, entry); err != nil {
		t.Fatal(err)
	}
	keys := server.Keys()
	if len(keys) != 1 || !strings.Contains(keys[0], "v1:"+hash) || strings.Contains(keys[0], raw) {
		t.Fatalf("unsafe redis key: %+v", keys)
	}
	value, err := server.Get(keys[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(value, raw) || strings.Contains(value, hash) {
		t.Fatalf("unsafe redis value: %s", value)
	}
	entry.Status = apikey.StatusRevoked
	if err := repo.Revoke(context.Background(), "v1", hash, entry); err != nil {
		t.Fatal(err)
	}
	value, _ = server.Get(keys[0])
	if !strings.Contains(value, "revoked") {
		t.Fatalf("revocation tombstone missing: %s", value)
	}
}

func TestActivePutNeverOverwritesRevokedTombstone(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	repo := New(client, "una:{apikey}:lookup:")
	entry := apikey.LookupEntry{APIKeyID: "key-1", UserID: "user-1", Status: apikey.StatusActive}
	if err := repo.Revoke(context.Background(), "v1", "hash-1", entry); err != nil {
		t.Fatal(err)
	}
	if err := repo.Put(context.Background(), "v1", "hash-1", entry); !errors.Is(err, ErrRevokedTombstone) {
		t.Fatalf("active overwrite error=%v", err)
	}
	value, err := server.Get(repo.key("v1", "hash-1"))
	if err != nil || !strings.Contains(value, `"status":"revoked"`) {
		t.Fatalf("tombstone value=%q err=%v", value, err)
	}
}

func TestActivePutFailsClosedOnMalformedExistingLookup(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	repo := New(client, "una:{apikey}:lookup:")
	if err := client.Set(context.Background(), repo.key("v1", "hash-1"), "not-json", 0).Err(); err != nil {
		t.Fatal(err)
	}
	entry := apikey.LookupEntry{APIKeyID: "key-1", UserID: "user-1", Status: apikey.StatusActive}
	if err := repo.Put(context.Background(), "v1", "hash-1", entry); !errors.Is(err, ErrInvalidLookup) {
		t.Fatalf("malformed lookup error=%v", err)
	}
}

func TestActivePutRejectsDifferentLookupOwner(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	repo := New(client, "una:{apikey}:lookup:")
	first := apikey.LookupEntry{APIKeyID: "key-1", UserID: "user-1", Status: apikey.StatusActive}
	if err := repo.Put(context.Background(), "v1", "hash-1", first); err != nil {
		t.Fatal(err)
	}
	second := apikey.LookupEntry{APIKeyID: "key-2", UserID: "user-2", Status: apikey.StatusActive}
	if err := repo.Put(context.Background(), "v1", "hash-1", second); !errors.Is(err, ErrInvalidLookup) {
		t.Fatalf("different owner error=%v", err)
	}
	value, err := server.Get(repo.key("v1", "hash-1"))
	if err != nil || !strings.Contains(value, `"api_key_id":"key-1"`) {
		t.Fatalf("lookup value=%q err=%v", value, err)
	}
}
