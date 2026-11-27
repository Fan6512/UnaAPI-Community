package gatewaygate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

const (
	testUserID   = "0123456789abcdef0123456789abcdef"
	testAPIKeyID = "abcdef0123456789abcdef0123456789"
)

type fixture struct {
	server      *miniredis.Miniredis
	client      *redis.Client
	script      *redis.Script
	ctx         context.Context
	currentKey  string
	previousKey string
	readyKey    string
	epochKey    string
	readyValue  string
	userID      string
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test source path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(repositoryRoot(t), "deploy", "openresty", "scripts", "gate.lua"))
	if err != nil {
		t.Fatal(err)
	}
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	f := &fixture{
		server:      server,
		client:      client,
		script:      redis.NewScript(string(body)),
		ctx:         context.Background(),
		currentKey:  "una:{apikey}:lookup:v2:current",
		previousKey: "una:{apikey}:lookup:v1:previous",
		readyKey:    "una:gateway_cache:ready",
		epochKey:    "una:gateway_cache:epoch",
		readyValue:  "ready",
		userID:      testUserID,
	}
	if err := f.client.Set(f.ctx, f.readyKey, f.readyValue, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := f.client.Set(f.ctx, f.epochKey, "1", 0).Err(); err != nil {
		t.Fatal(err)
	}
	f.seedCurrent(t, "active")
	f.seedUser(t, "active", "ready", "1")
	f.seedWallet(t, "1.0000", "0.0000", "1", testUserID)
	return f
}

func (f *fixture) lookup(status string) string {
	return f.lookupWithIDs(testAPIKeyID, f.userID, status)
}

func (f *fixture) lookupWithIDs(apiKeyID, userID, status string) string {
	value, _ := json.Marshal(map[string]string{
		"api_key_id": apiKeyID,
		"user_id":    userID,
		"status":     status,
	})
	return string(value)
}

func (f *fixture) seedCurrent(t *testing.T, status string) {
	t.Helper()
	if err := f.client.Set(f.ctx, f.currentKey, f.lookup(status), 0).Err(); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) seedUser(t *testing.T, status, provisioningStatus, version string) {
	t.Helper()
	if err := f.client.HSet(f.ctx, "una:user_status:"+f.userID, map[string]any{
		"user_id":             f.userID,
		"status":              status,
		"provisioning_status": provisioningStatus,
		"version":             version,
	}).Err(); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) seedWallet(t *testing.T, balance, freezeBalance, version, walletID string) {
	t.Helper()
	if err := f.client.HSet(f.ctx, "una:wallet_balance:"+f.userID, map[string]any{
		"user_id":        f.userID,
		"wallet_id":      walletID,
		"balance":        balance,
		"freeze_balance": freezeBalance,
		"version":        version,
	}).Err(); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) runRaw() ([]any, error) {
	return f.script.Run(
		f.ctx,
		f.client,
		[]string{f.currentKey, f.previousKey, f.readyKey, f.epochKey},
		"una:user_status:",
		"una:wallet_balance:",
		"v2",
		"v1",
		"una:hmac_migrations",
		"una:hmac_migration_marker:",
		604800,
		strings.Repeat("a", 64),
		f.readyValue,
	).Slice()
}

func (f *fixture) run(t *testing.T) []any {
	t.Helper()
	value, err := f.runRaw()
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func resultCode(value []any) string {
	if len(value) == 0 {
		return ""
	}
	code, _ := value[0].(string)
	return code
}

func requireCode(t *testing.T, want string, got []any) {
	t.Helper()
	if actual := resultCode(got); actual != want {
		t.Fatalf("expected %s, got %s (%#v)", want, actual, got)
	}
}

func TestGateFailsClosedUntilCachePublicationReady(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*testing.T, *fixture)
	}{
		{"missing_ready", func(t *testing.T, f *fixture) {
			if err := f.client.Del(f.ctx, f.readyKey).Err(); err != nil {
				t.Fatal(err)
			}
		}},
		{"wrong_ready_value", func(t *testing.T, f *fixture) {
			if err := f.client.Set(f.ctx, f.readyKey, "stale", 0).Err(); err != nil {
				t.Fatal(err)
			}
		}},
		{"invalid_epoch", func(t *testing.T, f *fixture) {
			if err := f.client.Set(f.ctx, f.epochKey, "0", 0).Err(); err != nil {
				t.Fatal(err)
			}
		}},
		{"wrong_ready_type", func(t *testing.T, f *fixture) {
			if err := f.client.Del(f.ctx, f.readyKey).Err(); err != nil {
				t.Fatal(err)
			}
			if err := f.client.HSet(f.ctx, f.readyKey, "value", f.readyValue).Err(); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			test.mutate(t, f)
			requireCode(t, "CACHE_NOT_READY", f.run(t))
		})
	}
}

func TestGateAllowsOnlyCompleteActivePositiveState(t *testing.T) {
	f := newFixture(t)
	requireCode(t, "ALLOW", f.run(t))

	if err := f.client.Del(f.ctx, f.currentKey).Err(); err != nil {
		t.Fatal(err)
	}
	requireCode(t, "INVALID_KEY", f.run(t))
}

func TestGateMapsRevokedInactiveAndNonPositiveBalanceStates(t *testing.T) {
	t.Run("revoked", func(t *testing.T) {
		f := newFixture(t)
		f.seedCurrent(t, "revoked")
		requireCode(t, "KEY_REVOKED", f.run(t))
	})

	for _, status := range []string{"suspended", "closed"} {
		status := status
		t.Run("user_"+status, func(t *testing.T) {
			f := newFixture(t)
			f.seedUser(t, status, "ready", "1")
			requireCode(t, "USER_INACTIVE", f.run(t))
		})
	}

	for _, amount := range []string{"0.0000", "-0.0000", "-0.0001", "-5.0000"} {
		amount := amount
		t.Run("balance_"+strings.NewReplacer(".", "_", "-", "negative_").Replace(amount), func(t *testing.T) {
			f := newFixture(t)
			f.seedWallet(t, amount, "0.0000", "1", testUserID)
			requireCode(t, "INSUFFICIENT_BALANCE", f.run(t))
		})
	}
}

func TestGateFailsClosedForMalformedCache(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*testing.T, *fixture)
	}{
		{"missing_user", func(t *testing.T, f *fixture) { f.client.Del(f.ctx, "una:user_status:"+f.userID) }},
		{"missing_wallet_field", func(t *testing.T, f *fixture) { f.client.HDel(f.ctx, "una:wallet_balance:"+f.userID, "version") }},
		{"malformed_balance", func(t *testing.T, f *fixture) { f.seedWallet(t, "01.0000", "0.0000", "1", testUserID) }},
		{"malformed_freeze_balance", func(t *testing.T, f *fixture) { f.seedWallet(t, "1.0000", "NaN", "1", testUserID) }},
		{"malformed_user_version", func(t *testing.T, f *fixture) { f.seedUser(t, "active", "ready", "01") }},
		{"malformed_wallet_version", func(t *testing.T, f *fixture) { f.seedWallet(t, "1.0000", "0.0000", "0", testUserID) }},
		{"invalid_lookup_status", func(t *testing.T, f *fixture) { f.seedCurrent(t, "paused") }},
		{"invalid_user_status", func(t *testing.T, f *fixture) { f.seedUser(t, "banned", "ready", "1") }},
		{"invalid_provisioning_status", func(t *testing.T, f *fixture) { f.seedUser(t, "active", "unknown", "1") }},
		{"invalid_wallet_id", func(t *testing.T, f *fixture) { f.seedWallet(t, "1.0000", "0.0000", "1", "wallet-1") }},
		{"malformed_lookup_json", func(t *testing.T, f *fixture) { f.client.Set(f.ctx, f.currentKey, "not-json", 0) }},
		{"lookup_user_id_contains_crlf", func(t *testing.T, f *fixture) {
			f.client.Set(f.ctx, f.currentKey, f.lookupWithIDs(testAPIKeyID, f.userID+"\r\n", "active"), 0)
		}},
		{"lookup_api_key_id_not_hex", func(t *testing.T, f *fixture) {
			f.client.Set(f.ctx, f.currentKey, f.lookupWithIDs("not-an-id", f.userID, "active"), 0)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			tt.mutate(t, f)
			requireCode(t, "CACHE_INCOMPLETE", f.run(t))
		})
	}
}

func TestGateRejectsConflictingCacheIdentity(t *testing.T) {
	t.Run("user_identity", func(t *testing.T) {
		f := newFixture(t)
		if err := f.client.HSet(f.ctx, "una:user_status:"+f.userID, "user_id", strings.Repeat("b", 32)).Err(); err != nil {
			t.Fatal(err)
		}
		requireCode(t, "CONSISTENCY_CONFLICT", f.run(t))
	})

	t.Run("wallet_identity", func(t *testing.T) {
		f := newFixture(t)
		if err := f.client.HSet(f.ctx, "una:wallet_balance:"+f.userID, "user_id", strings.Repeat("b", 32)).Err(); err != nil {
			t.Fatal(err)
		}
		requireCode(t, "CONSISTENCY_CONFLICT", f.run(t))
	})

	t.Run("dual_lookup", func(t *testing.T) {
		f := newFixture(t)
		other := f.lookupWithIDs(strings.Repeat("b", 32), f.userID, "active")
		if err := f.client.Set(f.ctx, f.previousKey, other, 0).Err(); err != nil {
			t.Fatal(err)
		}
		requireCode(t, "CONSISTENCY_CONFLICT", f.run(t))
	})
}

func TestGateOldHMACHitEmitsOneEventWithoutCreatingCurrentLookup(t *testing.T) {
	f := newFixture(t)
	if err := f.client.Del(f.ctx, f.currentKey).Err(); err != nil {
		t.Fatal(err)
	}
	if err := f.client.Set(f.ctx, f.previousKey, f.lookup("active"), 0).Err(); err != nil {
		t.Fatal(err)
	}

	requireCode(t, "ALLOW_OLD_HMAC", f.run(t))
	if exists, err := f.client.Exists(f.ctx, f.currentKey).Result(); err != nil || exists != 0 {
		t.Fatalf("gateway must not create authoritative current lookup: exists=%d err=%v", exists, err)
	}
	entries, err := f.client.XLen(f.ctx, "una:hmac_migrations").Result()
	if err != nil || entries != 1 {
		t.Fatalf("expected one migration event, entries=%d err=%v", entries, err)
	}

	requireCode(t, "ALLOW_OLD_HMAC", f.run(t))
	entries, err = f.client.XLen(f.ctx, "una:hmac_migrations").Result()
	if err != nil || entries != 1 {
		t.Fatalf("migration event must be idempotent, entries=%d err=%v", entries, err)
	}
}

func TestGateMigrationFailsClosedBeforeWritingMarkerWhenStreamTypeIsCorrupt(t *testing.T) {
	f := newFixture(t)
	if err := f.client.Del(f.ctx, f.currentKey).Err(); err != nil {
		t.Fatal(err)
	}
	if err := f.client.Set(f.ctx, f.previousKey, f.lookup("active"), 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := f.client.Set(f.ctx, "una:hmac_migrations", "wrong-type", 0).Err(); err != nil {
		t.Fatal(err)
	}

	result, err := f.runRaw()
	if err != nil {
		t.Fatalf("gate script must map cache corruption to a result code, got redis error: %v", err)
	}
	requireCode(t, "CACHE_INCOMPLETE", result)
	marker := "una:hmac_migration_marker:" + testAPIKeyID + ":v2"
	if exists, err := f.client.Exists(f.ctx, marker).Result(); err != nil || exists != 0 {
		t.Fatalf("corrupt stream must not leave a marker without an event: exists=%d err=%v", exists, err)
	}
}

func TestOpenRestyConfigNormalizesCredentialsAndProtectsLogs(t *testing.T) {
	root := repositoryRoot(t)
	gatewayConfig, err := os.ReadFile(filepath.Join(root, "deploy", "openresty", "conf.d", "unaapi-gateway.conf"))
	if err != nil {
		t.Fatal(err)
	}
	nginxConfig, err := os.ReadFile(filepath.Join(root, "deploy", "openresty", "nginx.conf"))
	if err != nil {
		t.Fatal(err)
	}
	gatewayLua, err := os.ReadFile(filepath.Join(root, "deploy", "openresty", "lua", "una_gateway.lua"))
	if err != nil {
		t.Fatal(err)
	}

	gateway := string(gatewayConfig)
	nginx := string(nginxConfig)
	lua := string(gatewayLua)
	for _, required := range []string{
		"location ^~ /v1/",
		"location ^~ /api/ { return 404; }",
		"location = /api { return 404; }",
		"access_by_lua_file",
	} {
		if !strings.Contains(gateway, required) {
			t.Fatalf("missing gateway rule %q", required)
		}
	}
	for _, required := range []string{
		`ngx.req.set_header("Authorization", "Bearer " .. raw)`,
		`ngx.req.clear_header("x-api-key")`,
		`ngx.req.clear_header("x-goog-api-key")`,
	} {
		if !strings.Contains(lua, required) {
			t.Fatalf("missing upstream credential normalization %q", required)
		}
	}
	for _, forbidden := range []string{
		"$http_authorization",
		"$request_body",
		"$request_uri",
		"$args",
		"$query_string",
	} {
		if strings.Contains(nginx, forbidden) {
			t.Fatalf("unsafe log field %q", forbidden)
		}
	}
}

func TestGatewayHeaderLookupIsCaseInsensitive(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(repositoryRoot(t), "deploy", "openresty", "lua", "una_gateway.lua"))
	if err != nil {
		t.Fatal(err)
	}
	lua := string(body)
	if strings.Contains(lua, "ngx.req.get_headers(0, true)") {
		t.Fatal("gateway must not preserve raw header-name casing before lower-case credential lookup")
	}
	if !strings.Contains(lua, "ngx.req.get_headers(0)") {
		t.Fatal("gateway must use OpenResty's case-insensitive lower-case header lookup")
	}
}
func TestGatewayLuaValidatesMigrationConfiguration(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(repositoryRoot(t), "deploy", "openresty", "lua", "una_gateway.lua"))
	if err != nil {
		t.Fatal(err)
	}
	lua := string(body)
	for _, required := range []string{
		"valid_hmac_version",
		"valid_positive_integer",
		"HMAC_MIGRATION_MARKER_TTL_SECONDS",
	} {
		if !strings.Contains(lua, required) {
			t.Fatalf("missing fail-closed configuration validation %q", required)
		}
	}
	if strings.Contains(lua, `tonumber(os.getenv("HMAC_MIGRATION_MARKER_TTL_SECONDS") or "604800")`) {
		t.Fatal("migration TTL must not silently accept malformed numeric configuration")
	}
}

func TestPOCComposeBindsGatewayOnlyToLoopback(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(repositoryRoot(t), "deploy", "openresty", "docker-compose.poc.yml"))
	if err != nil {
		t.Fatal(err)
	}
	compose := string(body)
	if !strings.Contains(compose, `"127.0.0.1:18080:8080"`) {
		t.Fatal("PoC gateway port must bind only to server loopback")
	}
	if strings.Contains(compose, `- "18080:8080"`) {
		t.Fatal("PoC gateway port must not bind all server interfaces")
	}
}

func TestPOCImagesCanUseExplicitRegistry(t *testing.T) {
	root := repositoryRoot(t)
	composeBody, err := os.ReadFile(filepath.Join(root, "deploy", "openresty", "docker-compose.poc.yml"))
	if err != nil {
		t.Fatal(err)
	}
	dockerfileBody, err := os.ReadFile(filepath.Join(root, "deploy", "openresty", "Dockerfile.poc"))
	if err != nil {
		t.Fatal(err)
	}
	compose := string(composeBody)
	for _, required := range []string{"REDIS_IMAGE", "NEWAPI_FAKE_IMAGE", "OPENRESTY_IMAGE"} {
		if !strings.Contains(compose, required) {
			t.Fatalf("PoC compose must support explicit %s for restricted registries", required)
		}
	}
	if !strings.Contains(string(dockerfileBody), "ARG OPENRESTY_IMAGE") {
		t.Fatal("PoC Dockerfile must accept an explicit OpenResty image reference")
	}
}

func TestPOCDockerfilePinsLuaRestyOpenSSLSourceRock(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(repositoryRoot(t), "deploy", "openresty", "Dockerfile.poc"))
	if err != nil {
		t.Fatal(err)
	}
	dockerfile := string(body)
	for _, required := range []string{
		"lua-resty-openssl-1.8.0-1.src.rock",
		"68c3359e6aa1706a57007e1da4ba61290374742862952ef3f622ef9bbac70eaf",
		"--deps-mode=none",
	} {
		if !strings.Contains(dockerfile, required) {
			t.Fatalf("PoC Dockerfile must pin verified lua-resty-openssl artifact %q", required)
		}
	}
	if strings.Contains(dockerfile, "luarocks install lua-resty-redis") {
		t.Fatal("OpenResty already provides resty.redis; PoC must not reinstall it through a mutable manifest")
	}
}

func TestFixtureReportsRedisErrors(t *testing.T) {
	f := newFixture(t)
	f.server.Close()
	_, err := f.runRaw()
	if err == nil {
		t.Fatal("expected redis error after server shutdown")
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected context cancellation: %v", err)
	}
}
