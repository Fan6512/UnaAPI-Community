package main

import "testing"

func TestProductionLegacyChannelSourceIsExplicitAndPinned(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("MYSQL_DSN", "synthetic:synthetic@tcp(127.0.0.1:3306)/unaapi")
	t.Setenv("REDIS_URL", "redis://127.0.0.1:6379/0")
	t.Setenv("API_KEY_DELIVERY_REDIS_URL", "redis://127.0.0.1:6380/0")
	t.Setenv("API_KEY_DELIVERY_KEK_FILE", "synthetic-unread-keyring")
	for _, schema := range []string{"", "new_api"} {
		t.Setenv("CHANNEL_ADOPTION_NEWAPI_SCHEMA", schema)
		c, err := readPersistentStoreConfig()
		if err != nil || c.legacyChannelSchema != schema {
			t.Fatal("valid opt-in rejected", err)
		}
	}
	t.Setenv("CHANNEL_ADOPTION_NEWAPI_SCHEMA", "stale_clone")
	if _, err := readPersistentStoreConfig(); err == nil {
		t.Fatal("production archive/clone source accepted")
	}
}
