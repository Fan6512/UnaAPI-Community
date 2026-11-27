package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenAuthStoresAllowsExplicitDevelopmentMemory(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("AUTH_STORE", "memory")
	stores, err := openAuthStores()
	if err != nil {
		t.Fatal(err)
	}
	if stores.users == nil || stores.sessions == nil || stores.verification == nil || stores.riskRules == nil || stores.riskCounters == nil || stores.riskEvents == nil || stores.apiKeys == nil || stores.apiKeyDelivery == nil {
		t.Fatal("memory stores were not initialized")
	}
	if err := stores.close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenAuthStoresRejectsProductionMemory(t *testing.T) {
	t.Setenv("APP_ENV", " Production ")
	t.Setenv("AUTH_STORE", "memory")
	if _, err := openAuthStores(); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("expected production memory rejection, got %v", err)
	}
}

func TestOpenAuthStoresDefaultsToPersistentAndFailsLoudlyWithoutConfig(t *testing.T) {
	t.Setenv("APP_ENV", "")
	t.Setenv("AUTH_STORE", "")
	t.Setenv("MYSQL_DSN", "")
	t.Setenv("REDIS_URL", "")
	t.Setenv("API_KEY_DELIVERY_REDIS_URL", "")
	t.Setenv("API_KEY_DELIVERY_KEK_FILE", "")
	if _, err := openAuthStores(); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("expected persistent default to fail loudly without configuration, got %v", err)
	}
}

func TestPersistentStoresRequireBothEndpoints(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("AUTH_STORE", "mysql-redis")
	t.Setenv("MYSQL_DSN", "")
	t.Setenv("REDIS_URL", "")
	t.Setenv("API_KEY_DELIVERY_REDIS_URL", "")
	t.Setenv("API_KEY_DELIVERY_KEK_FILE", "")
	if _, err := openAuthStores(); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("expected endpoint validation, got %v", err)
	}
}

func TestPersistentStoreConfigRequiresIsolatedDeliveryRedis(t *testing.T) {
	t.Setenv("MYSQL_DSN", "user:password@tcp(127.0.0.1:3306)/unaapi")
	t.Setenv("REDIS_URL", "redis://auth@127.0.0.1:6379/0")
	t.Setenv("API_KEY_DELIVERY_REDIS_URL", "")
	t.Setenv("API_KEY_DELIVERY_KEK_FILE", "")
	if _, err := readPersistentStoreConfig(); err == nil || !strings.Contains(err.Error(), "API_KEY_DELIVERY") {
		t.Fatalf("expected delivery config failure, got %v", err)
	}

	t.Setenv("API_KEY_DELIVERY_REDIS_URL", "redis://auth@127.0.0.1:6379/0")
	t.Setenv("API_KEY_DELIVERY_KEK_FILE", "keyring.json")
	if _, err := readPersistentStoreConfig(); err == nil || !strings.Contains(err.Error(), "distinct") {
		t.Fatalf("expected shared Redis rejection, got %v", err)
	}
}

func TestPersistentStoresRejectInvalidDeliveryKeyringBeforeConnecting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keyring.json")
	if err := os.WriteFile(path, []byte(`{"current_version":"k1","keys":{"k1":"short"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APP_ENV", "development")
	t.Setenv("AUTH_STORE", "mysql-redis")
	t.Setenv("MYSQL_DSN", "user:password@tcp(127.0.0.1:1)/unaapi")
	t.Setenv("REDIS_URL", "redis://127.0.0.1:2/0")
	t.Setenv("API_KEY_DELIVERY_REDIS_URL", "redis://delivery@127.0.0.1:3/1")
	t.Setenv("API_KEY_DELIVERY_KEK_FILE", path)
	if _, err := openAuthStores(); err == nil || !strings.Contains(err.Error(), "keyring") {
		t.Fatalf("expected keyring failure before network access, got %v", err)
	}
}
