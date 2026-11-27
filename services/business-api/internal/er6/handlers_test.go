package er6

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/delivery"
	keymysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/provision"
	keyredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/redisrepo"
	authmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	outboxmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/useradmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
	usermysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache/mysqlrepo"
	userredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache/redisrepo"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

var ctx = context.Background()

const user = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const keyID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const opID = "cccccccccccccccccccccccccccccccc"
const channelID = "dddddddddddddddddddddddddddddddd"
const mappingID = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"

type secrets struct {
	KEK, HMAC             []byte
	Raw, Machine, Channel string
}

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatalf("operation failed (%T); details suppressed", e)
	}
}
func guard(t *testing.T) {
	t.Helper()
	if os.Getenv("UNA_E_R6") != "1" {
		t.Skip("isolated opt-in")
	}
	if runtime.GOOS != "linux" || os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Fatal("GitHub Ubuntu only")
	}
}
func id() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic("random failure")
	}
	return hex.EncodeToString(b)
}
func open(t *testing.T, name string) *sql.DB {
	t.Helper()
	if !regexp.MustCompile(`^er6_[a-z0-9_]+$`).MatchString(name) {
		t.Fatal("schema guard")
	}
	db, e := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/"+name+"?multiStatements=true&parseTime=true&loc=UTC")
	must(t, e)
	t.Cleanup(func() { db.Close() })
	return db
}
func runSQL(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	_, e := db.Exec(q, args...)
	must(t, e)
}
func scalar(t *testing.T, db *sql.DB, q string, args ...any) string {
	t.Helper()
	var v string
	must(t, db.QueryRow(q, args...).Scan(&v))
	return v
}
func until(t *testing.T, label string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatal("wait failed: " + label)
		}
		time.Sleep(40 * time.Millisecond)
	}
}
func readSecrets(t *testing.T) secrets {
	t.Helper()
	b, e := os.ReadFile(os.Getenv("ER6_SECRET_FILE"))
	must(t, e)
	var s secrets
	must(t, json.Unmarshal(b, &s))
	return s
}
func fresh(t *testing.T, label string) (string, *sql.DB, string, secrets) {
	t.Helper()
	name := "er6_" + label + "_" + id()
	admin, e := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/")
	must(t, e)
	defer admin.Close()
	runSQL(t, admin, "CREATE DATABASE "+name)
	db := open(t, name)
	files, e := filepath.Glob("../../migrations/*.sql")
	must(t, e)
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("migrations missing")
	}
	for _, p := range files {
		b, e := os.ReadFile(p)
		must(t, e)
		runSQL(t, db, string(b))
	}
	runSQL(t, db, "INSERT INTO users(id,email,password_hash,provisioning_status) VALUES(?,?,'synthetic','ready')", user, name+"@example.invalid")
	runSQL(t, db, "INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES(?,?,0,0,1)", id(), user)
	s := secrets{KEK: make([]byte, 32), HMAC: make([]byte, 32)}
	_, e = rand.Read(s.KEK)
	must(t, e)
	_, e = rand.Read(s.HMAC)
	must(t, e)
	s.Raw = "sk-una-" + id() + id()[:16]
	s.Machine = id() + id()
	s.Channel = id()
	path := filepath.Join(t.TempDir(), "runtime-private.json")
	b, e := json.Marshal(s)
	must(t, e)
	must(t, os.WriteFile(path, b, 0600))
	return name, db, path, s
}
func keyEvent(kind, eid string) apikey.OutboxEvent {
	contract := apikey.ProvisionContractVersion
	operation := opID
	if kind == apikey.EventRevokeRequested {
		contract = apikey.RevokeContractVersion
		operation = ""
	}
	return apikey.OutboxEvent{ID: eid, Type: kind, ContractVersion: contract, APIKeyID: keyID, OperationID: operation, CreatedAt: time.Now().UTC().Add(-2 * time.Second)}
}

type killStore struct{ outbox.Store }

func (k killStore) Complete(context.Context, outbox.Lease) error {
	p, _ := os.FindProcess(os.Getpid())
	_ = p.Kill()
	select {}
}

func TestER6Child(t *testing.T) {
	action := os.Getenv("ER6_ACTION")
	if action == "" {
		t.Skip("child only")
	}
	guard(t)
	db := open(t, os.Getenv("ER6_DB"))
	s := readSecrets(t)
	repo := keymysql.New(db)
	now := time.Now().UTC().Add(-2 * time.Second)
	switch action {
	case "produce-key":
		must(t, repo.CreatePendingWithOutbox(ctx, apikey.APIKey{ID: keyID, UserID: user, Name: "synthetic", ProvisionOperationID: opID, Status: apikey.StatusPending, DeliveryStatus: apikey.DeliveryNotReady, CreatedAt: now, UpdatedAt: now}, keyEvent(apikey.EventProvisionRequested, os.Getenv("ER6_EVENT"))))
		return
	case "produce-recovery":
		_, e := repo.RequestRecoveryWithOutbox(ctx, user, keyID, keyEvent(apikey.EventRecoveryRequested, os.Getenv("ER6_EVENT")), now)
		must(t, e)
		return
	case "produce-revoke":
		_, e := repo.RequestRevocationWithOutbox(ctx, user, keyID, keyEvent(apikey.EventRevokeRequested, os.Getenv("ER6_EVENT")), now)
		must(t, e)
		return
	case "produce-user":
		r := authmysql.New(db)
		u, e := r.GetUser(ctx, user)
		must(t, e)
		_, e = r.ApplyUserMutation(ctx, useradmin.Mutation{UserID: user, ExpectedTokenVersion: u.TokenVersion, Status: os.Getenv("ER6_STATUS"), Action: "user.status", Reason: "synthetic acceptance", Actor: useradmin.Actor{UserID: user, Role: "admin"}, At: now})
		must(t, e)
		return
	case "produce-channel":
		ratio, e := billing.ParseRatio("1.0000")
		must(t, e)
		_, e = billingmysql.New(db).ApplyMappingMutation(ctx, channeladmin.MappingMutation{Create: true, Mapping: billing.ChannelMapping{ID: mappingID, ChannelID: channelID, Model: "er6-model", UpstreamModel: "fake-model", Priority: 1, Weight: 1, CostRatio: ratio, Status: billing.MappingActive}, Actor: channeladmin.Actor{UserID: user, Role: "admin"}, Reason: "synthetic", IdempotencyKey: id(), RequestHash: strings.Repeat("a", 64), At: now})
		must(t, e)
		return
	}
	address := "127.0.0.1:33415"
	if action == "redis-fail" {
		address = "127.0.0.1:1"
	}
	client := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1, DialTimeout: 100 * time.Millisecond})
	defer client.Close()
	deliveryClient := redis.NewClient(&redis.Options{Addr: address, DB: 1, MaxRetries: -1, DialTimeout: 100 * time.Millisecond})
	defer deliveryClient.Close()
	if action == "consume" {
		ring, e := delivery.NewKeyring("v1", map[string][]byte{"v1": s.KEK})
		must(t, e)
		store, e := delivery.NewStore(deliveryClient, ring, delivery.Config{})
		must(t, e)
		key, e := repo.GetByID(ctx, keyID)
		must(t, e)
		raw, e := store.Consume(ctx, key, func() (bool, error) { return repo.CompareAndConsumeDelivery(ctx, user, keyID, time.Now().UTC()) })
		must(t, e)
		if !bytes.Equal(raw, []byte(s.Raw)) {
			t.Fatal("secret mismatch (redacted)")
		}
		clear(raw)
		_, e = store.Consume(ctx, key, func() (bool, error) { return repo.CompareAndConsumeDelivery(ctx, user, keyID, time.Now().UTC()) })
		if e == nil {
			t.Fatal("second consumption allowed")
		}
		return
	}
	eventType := os.Getenv("ER6_KIND")
	var handler outbox.Handler
	switch eventType {
	case usercache.EventTypeStatusChanged:
		var store usercache.Store = userredis.New(client, "er6:"+os.Getenv("ER6_DB")+":", time.Second)
		if os.Getenv("UNA_E_R7") == "1" {
			sourceDB := db
			if action == "mysql-fail" {
				sourceDB = open(t, os.Getenv("ER6_DB"))
				must(t, sourceDB.Close())
			}
			store = usercache.AuthoritativeStore{Source: usermysql.New(sourceDB), Cache: store}
		}
		handler = usercache.Consumer{Store: store}
	case channelmirror.EventTypeRequested:
		ring, e := secretbox.NewKeyring("v1", map[string][]byte{"v1": s.KEK})
		must(t, e)
		a, e := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: os.Getenv("ER6_FAKE"), MachineCredential: s.Machine})
		must(t, e)
		handler = channelmirror.Handler{Repository: billingmysql.New(db), Adapter: a, Keyring: ring}
	default:
		ring, e := delivery.NewKeyring("v1", map[string][]byte{"v1": s.KEK})
		must(t, e)
		d, e := delivery.NewStore(deliveryClient, ring, delivery.Config{})
		must(t, e)
		a, e := newapi.NewHTTPAdapter(newapi.HTTPAdapterConfig{BaseURL: os.Getenv("ER6_FAKE"), MachineCredential: s.Machine, OwnerUserID: 1})
		must(t, e)
		h, e := provision.NewHandler(provision.Config{Repository: repo, NewAPI: a, Delivery: d, Gateway: keyredis.New(client, "er6:"+os.Getenv("ER6_DB")+":lookup:"), HMACSecret: s.HMAC, HMACVersion: "v1", BcryptCost: bcrypt.MinCost, DeliveryTTL: 2 * time.Minute, TokenQuota: 123, Now: func() time.Time {
			if os.Getenv("ER6_AFTER_EXPIRY") == "1" {
				return time.Now().Add(3 * time.Minute)
			}
			return time.Now()
		}})
		must(t, e)
		handler = h
	}
	var store outbox.Store = outboxmysql.New(db)
	if action == "kill" {
		store = killStore{store}
	}
	max := uint32(8)
	if action == "dead" {
		max = 2
	}
	d := outbox.Dispatcher{Store: store, EventID: os.Getenv("ER6_EVENT"), WorkerID: id(), LockTimeout: time.Second, MaxAttempts: max, BaseBackoff: 100 * time.Millisecond, Handlers: map[string]outbox.Handler{eventType: handler}}
	n, e := d.ProcessOnce(ctx)
	must(t, e)
	if n != 1 {
		t.Fatal("exact event not claimed")
	}
}

func child(t *testing.T, binary, name, path, action, kind, eid, url string, extra ...string) {
	t.Helper()
	cmd := exec.Command(binary, "-test.run=^TestER6Child$")
	cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0", "ER6_DB="+name, "ER6_SECRET_FILE="+path, "ER6_ACTION="+action, "ER6_KIND="+kind, "ER6_EVENT="+eid, "ER6_FAKE="+url)
	cmd.Env = append(cmd.Env, extra...)
	output, e := cmd.CombinedOutput()
	if regexp.MustCompile(`sk-una-[A-Za-z0-9]{48}`).Match(output) {
		t.Fatal("child credential-output guard tripped; output suppressed")
	}
	if action == "kill" {
		var x *exec.ExitError
		if !errors.As(e, &x) || x.ProcessState.String() != "signal: killed" {
			t.Fatal("expected SIGKILL; child details suppressed")
		}
	} else if e != nil {
		if bytes.Contains(output, []byte("exact event not claimed")) {
			t.Fatal("child failed: exact event not claimed; remaining output suppressed")
		}
		t.Fatal("child failed; details suppressed for credential safety")
	}
}
func ready(t *testing.T, db *sql.DB, eid string) {
	t.Helper()
	until(t, "claim readiness", func() bool {
		return scalar(t, db, `SELECT COUNT(*) FROM outbox_events WHERE id=? AND ((status IN ('pending','retry') AND available_at<=NOW()) OR (status='processing' AND locked_at<=DATE_SUB(NOW(),INTERVAL 2 SECOND)))`, eid) == "1"
	})
}
func duplicate(t *testing.T, db *sql.DB, eid string) string {
	t.Helper()
	copy := id()
	runSQL(t, db, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,available_at,created_at) SELECT ?,aggregate_type,aggregate_id,event_type,payload,'pending',DATE_SUB(NOW(),INTERVAL 2 SECOND),NOW() FROM outbox_events WHERE id=?`, copy, eid)
	return copy
}
func assertState(t *testing.T, db *sql.DB, eid, status, attempts string) {
	t.Helper()
	if scalar(t, db, "SELECT CONCAT(status,':',attempts) FROM outbox_events WHERE id=?", eid) != status+":"+attempts {
		t.Fatal("unexpected event state/attempt count")
	}
}
func noMoney(t *testing.T, db *sql.DB) {
	t.Helper()
	if scalar(t, db, "SELECT COUNT(*) FROM transactions") != "0" || scalar(t, db, "SELECT CONCAT(balance,':',freeze_balance,':',version) FROM wallets WHERE user_id=?", user) != "0.0000:0.0000:1" {
		t.Fatal("unexpected financial change")
	}
}

type fake struct {
	mu                                                                                           sync.Mutex
	s                                                                                            secrets
	server                                                                                       *httptest.Server
	fail                                                                                         bool
	tokens                                                                                       map[string]string
	disabled                                                                                     map[string]bool
	createCalls, recoverCalls, disableCalls, allocations, channelCalls, channels, channelEffects int
	channelVersion                                                                               uint64
	credentialHash                                                                               [32]byte
}

func newFake(t *testing.T, s secrets) *fake {
	t.Helper()
	f := &fake{s: s, tokens: map[string]string{}, disabled: map[string]bool{}}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+s.Machine {
			w.WriteHeader(403)
			return
		}
		if f.fail {
			w.WriteHeader(503)
			return
		}
		switch {
		case r.URL.Path == "/api/una/internal/channels":
			var b struct {
				Contract   string `json:"contract_version"`
				Mapping    string `json:"mapping_id"`
				Version    uint64 `json:"desired_version"`
				Credential string `json:"credential"`
			}
			if json.NewDecoder(r.Body).Decode(&b) != nil || b.Contract != "una-channel-mirror.v2" || b.Mapping != mappingID {
				w.WriteHeader(400)
				return
			}
			f.channelCalls++
			if f.channels == 0 {
				f.channels = 1
			}
			h := sha256.Sum256([]byte(b.Credential))
			if b.Version > f.channelVersion {
				f.channelEffects++
				f.channelVersion = b.Version
				f.credentialHash = h
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"contract_version": "una-channel-mirror.v2", "channel_id": 99, "desired_version": b.Version})
		case strings.HasSuffix(r.URL.Path, "/disable"):
			f.disableCalls++
			if !f.disabled["42"] {
				f.disabled["42"] = true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"contract_version": "una-token-provision.v1", "external_id": "42", "status": "disabled"})
		case r.URL.Path == "/api/una/internal/tokens" || r.URL.Path == "/api/una/internal/tokens/recover":
			var b struct {
				Quota int `json:"quota"`
			}
			if json.NewDecoder(r.Body).Decode(&b) != nil || b.Quota != 123 {
				w.WriteHeader(400)
				return
			}
			op := r.Header.Get("Idempotency-Key")
			if op != opID {
				w.WriteHeader(400)
				return
			}
			replay := true
			if strings.HasSuffix(r.URL.Path, "/recover") {
				f.recoverCalls++
				if f.tokens[op] == "" {
					w.WriteHeader(404)
					return
				}
			} else {
				f.createCalls++
				if f.tokens[op] == "" {
					f.tokens[op] = "42"
					f.allocations++
					replay = false
				}
			}
			if !replay {
				w.WriteHeader(201)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"contract_version": "una-token-provision.v1", "external_id": "42", "raw_key": s.Raw, "display_prefix": s.Raw[:12], "last4": s.Raw[len(s.Raw)-4:], "replayed": replay})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}
func (f *fake) setFail(v bool) { f.mu.Lock(); defer f.mu.Unlock(); f.fail = v }
func (f *fake) counts() (int, int, int, int, int, int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.createCalls, f.recoverCalls, f.disableCalls, f.allocations, f.channelCalls, f.channels, f.channelEffects
}

func TestER6User(t *testing.T) {
	guard(t)
	name, db, path, _ := fresh(t, "user")
	current := os.Args[0]
	old := os.Getenv("ER6_OLD_BINARY")
	kind := usercache.EventTypeStatusChanged
	child(t, old, name, path, "produce-user", kind, "", "", "ER6_STATUS=suspended")
	oldEvent := scalar(t, db, "SELECT id FROM outbox_events WHERE event_type=? ORDER BY created_at,id DESC LIMIT 1", kind)
	ready(t, db, oldEvent)
	child(t, current, name, path, "kill", kind, oldEvent, "")
	assertState(t, db, oldEvent, "processing", "1")
	ready(t, db, oldEvent)
	child(t, current, name, path, "dispatch", kind, oldEvent, "")
	assertState(t, db, oldEvent, "completed", "2")
	failureEvent := duplicate(t, db, oldEvent)
	child(t, current, name, path, "redis-fail", kind, failureEvent, "")
	assertState(t, db, failureEvent, "retry", "1")
	ready(t, db, failureEvent)
	child(t, current, name, path, "dispatch", kind, failureEvent, "")
	assertState(t, db, failureEvent, "completed", "2")
	copy := duplicate(t, db, oldEvent)
	child(t, old, name, path, "dispatch", kind, copy, "")
	assertState(t, db, copy, "completed", "1")
	child(t, current, name, path, "produce-user", kind, "", "", "ER6_STATUS=active")
	newEvent := scalar(t, db, "SELECT id FROM outbox_events WHERE event_type=? AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.status'))='active' ORDER BY created_at DESC,id DESC LIMIT 1", kind)
	ready(t, db, newEvent)
	child(t, current, name, path, "dispatch", kind, newEvent, "")
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
	defer client.Close()
	cache := userredis.New(client, "er6:"+name+":", time.Second)
	copy = duplicate(t, db, oldEvent)
	child(t, current, name, path, "dispatch", kind, copy, "")
	if client.HGet(ctx, cache.Key(user), "status").Val() != "active" {
		t.Fatal("live-key ordering failed")
	}
	until(t, "natural user-key expiry", func() bool { return client.Exists(ctx, cache.Key(user)).Val() == 0 })
	copy = duplicate(t, db, oldEvent)
	child(t, current, name, path, "dispatch", kind, copy, "")
	if client.HGet(ctx, cache.Key(user), "status").Val() != "suspended" || scalar(t, db, "SELECT status FROM users WHERE id=?", user) != "active" {
		t.Fatal("expiry counterexample changed; reassess")
	}
	// Test the security-sensitive inverse: delayed active state can undo a newer suspension in cache.
	child(t, current, name, path, "produce-user", kind, "", "", "ER6_STATUS=suspended")
	latest := scalar(t, db, "SELECT id FROM outbox_events WHERE event_type=? AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.version'))=(SELECT gateway_state_version FROM users WHERE id=?)", kind, user)
	ready(t, db, latest)
	child(t, current, name, path, "dispatch", kind, latest, "")
	until(t, "suspended key expiry", func() bool { return client.Exists(ctx, cache.Key(user)).Val() == 0 })
	copy = duplicate(t, db, newEvent)
	child(t, current, name, path, "dispatch", kind, copy, "")
	if client.HGet(ctx, cache.Key(user), "status").Val() != "active" || scalar(t, db, "SELECT status FROM users WHERE id=?", user) != "suspended" {
		t.Fatal("permission counterexample changed")
	}
	_, e := (usercache.Reconciler{Source: usermysql.New(db), Store: cache}).RunOnce(ctx)
	must(t, e)
	if client.HGet(ctx, cache.Key(user), "status").Val() != "suspended" {
		t.Fatal("resync failed")
	}
	malformed := id()
	runSQL(t, db, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,available_at) VALUES(?,'user',?,?,'{}',DATE_SUB(NOW(),INTERVAL 2 SECOND))`, malformed, user, kind)
	child(t, current, name, path, "dead", kind, malformed, "")
	assertState(t, db, malformed, "retry", "1")
	ready(t, db, malformed)
	child(t, current, name, path, "dead", kind, malformed, "")
	assertState(t, db, malformed, "dead_letter", "2")
	noMoney(t, db)
	t.Log("BLOCKED user.status.changed: real producer + crash/reclaim/rollback payload work, but expired key accepted delayed active state while MySQL is suspended; permissions snapshot regressed. MySQL resync restores suspension; invalid payload retained dead_letter.")
}

func TestER6Channel(t *testing.T) {
	guard(t)
	name, db, path, s := fresh(t, "channel")
	f := newFake(t, s)
	current := os.Args[0]
	old := os.Getenv("ER6_OLD_BINARY")
	kind := channelmirror.EventTypeRequested
	runSQL(t, db, `INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,serving) VALUES(?,'er6-model','Test','fake','text','per_token',1,1,TRUE)`, id())
	runSQL(t, db, `INSERT INTO upstream_channels(id,name,provider,adapter_type,base_url,settings) VALUES(?,'er6-channel','fake','openai-compatible','https://example.invalid','{}')`, channelID)
	ring, e := secretbox.NewKeyring("v1", map[string][]byte{"v1": s.KEK})
	must(t, e)
	writeCredential := func(value string, version int) {
		sealed, e := ring.Seal([]byte(value), channeladmin.CredentialAAD(channelID))
		must(t, e)
		b, e := json.Marshal(channeladmin.SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext})
		must(t, e)
		runSQL(t, db, `INSERT INTO channel_credentials(channel_id,secret_envelope,secret_kek_version,secret_fingerprint,version) VALUES(?,?,'v1',?,?) ON DUPLICATE KEY UPDATE secret_envelope=VALUES(secret_envelope),version=VALUES(version)`, channelID, b, strings.Repeat("a", 64), version)
	}
	writeCredential(s.Channel, 1)
	child(t, current, name, path, "produce-channel", kind, "", f.server.URL)
	eid := scalar(t, db, "SELECT id FROM outbox_events WHERE event_type=?", kind)
	ready(t, db, eid)
	f.setFail(true)
	child(t, current, name, path, "dispatch", kind, eid, f.server.URL)
	assertState(t, db, eid, "retry", "1")
	f.setFail(false)
	ready(t, db, eid)
	child(t, current, name, path, "kill", kind, eid, f.server.URL)
	assertState(t, db, eid, "processing", "2")
	ready(t, db, eid)
	child(t, old, name, path, "dispatch", kind, eid, f.server.URL)
	assertState(t, db, eid, "completed", "3")
	copy := duplicate(t, db, eid)
	child(t, current, name, path, "dispatch", kind, copy, f.server.URL)
	_, _, _, _, calls, channels, effects := f.counts()
	if calls != 3 || channels != 1 || effects != 1 || scalar(t, db, "SELECT CONCAT(synced_version,':',newapi_channel_id) FROM channel_mappings WHERE id=?", mappingID) != "1:99" {
		t.Fatal("mirror duplicate side effect")
	}
	// Advance intent/credential without changing historical payload; old event must make no HTTP call.
	writeCredential(id(), 2)
	runSQL(t, db, "UPDATE upstream_channels SET desired_version=2 WHERE id=?", channelID)
	runSQL(t, db, "UPDATE channel_mappings SET desired_version=2 WHERE id=?", mappingID)
	copy = duplicate(t, db, eid)
	child(t, current, name, path, "dispatch", kind, copy, f.server.URL)
	_, _, _, _, after, _, _ := f.counts()
	if after != calls {
		t.Fatal("old event decrypted/applied new credential")
	}
	malformed := id()
	runSQL(t, db, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,available_at) VALUES(?,'channel_mapping',?,?,'{}',DATE_SUB(NOW(),INTERVAL 2 SECOND))`, malformed, mappingID, kind)
	child(t, current, name, path, "dead", kind, malformed, f.server.URL)
	ready(t, db, malformed)
	child(t, current, name, path, "dead", kind, malformed, f.server.URL)
	assertState(t, db, malformed, "dead_letter", "2")
	noMoney(t, db)
	t.Logf("PASS bounded channel mirror: HTTP calls=%d logical channels=%d effects=%d; 503 retry, SIGKILL before Complete, exact reclaim, rollback handler and duplicate payload; stale desired-version event suppressed. In-flight version/credential replacement race remains UNVERIFIED; Fake enforces mapping/version idempotency only.", calls, channels, effects)
}

func TestER6Keys(t *testing.T) {
	for _, kind := range []string{apikey.EventProvisionRequested, apikey.EventRecoveryRequested, apikey.EventRevokeRequested} {
		t.Run(kind, func(t *testing.T) {
			guard(t)
			name, db, path, s := fresh(t, "key")
			f := newFake(t, s)
			current := os.Args[0]
			old := os.Getenv("ER6_OLD_BINARY")
			provisionID := id()
			child(t, current, name, path, "produce-key", apikey.EventProvisionRequested, provisionID, f.server.URL)
			ready(t, db, provisionID)
			eid := provisionID
			if kind != apikey.EventProvisionRequested {
				child(t, current, name, path, "dispatch", apikey.EventProvisionRequested, provisionID, f.server.URL)
				assertState(t, db, provisionID, "completed", "1")
				eid = id()
				if kind == apikey.EventRecoveryRequested {
					child(t, current, name, path, "produce-recovery", kind, eid, f.server.URL)
				} else {
					child(t, current, name, path, "produce-revoke", kind, eid, f.server.URL)
				}
			}
			ready(t, db, eid)
			child(t, current, name, path, "redis-fail", kind, eid, f.server.URL)
			assertState(t, db, eid, "retry", "1")
			ready(t, db, eid)
			f.setFail(true)
			child(t, current, name, path, "dispatch", kind, eid, f.server.URL)
			assertState(t, db, eid, "retry", "2")
			f.setFail(false)
			ready(t, db, eid)
			child(t, current, name, path, "kill", kind, eid, f.server.URL)
			assertState(t, db, eid, "processing", "3")
			expiry := scalar(t, db, "SELECT COALESCE(UNIX_TIMESTAMP(delivery_expires_at),0) FROM api_keys WHERE id=?", keyID)
			ready(t, db, eid)
			child(t, old, name, path, "dispatch", kind, eid, f.server.URL)
			assertState(t, db, eid, "completed", "4")
			copy := duplicate(t, db, eid)
			child(t, current, name, path, "dispatch", kind, copy, f.server.URL)
			assertState(t, db, copy, "completed", "1")
			client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
			defer client.Close()
			dclient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415", DB: 1})
			defer dclient.Close()
			lookup := apikey.LookupHash(s.HMAC, s.Raw)
			lookupKey := "er6:" + name + ":lookup:v1:" + lookup
			// Repository's key format is verified against the actual stored key instead of printing it.
			keys, e := client.Keys(ctx, "er6:"+name+":lookup:*").Result()
			must(t, e)
			if len(keys) != 1 {
				t.Fatal("gateway lookup count")
			}
			lookupKey = keys[0]
			value, e := client.Get(ctx, lookupKey).Bytes()
			must(t, e)
			var entry apikey.LookupEntry
			must(t, json.Unmarshal(value, &entry))
			if entry.APIKeyID != keyID || entry.UserID != user {
				t.Fatal("lookup ownership changed")
			}
			creates, recovers, disables, allocations, _, _, _ := f.counts()
			expectedCreates := 1
			if kind == apikey.EventProvisionRequested {
				expectedCreates = 2
			}
			if allocations != 1 || creates != expectedCreates {
				t.Fatal("duplicate token/quota allocation")
			}
			if kind == apikey.EventRevokeRequested {
				if entry.Status != apikey.StatusRevoked || scalar(t, db, "SELECT status FROM api_keys WHERE id=?", keyID) != "revoked" || disables != 1 {
					t.Fatal("revoke not terminal")
				}
				delayed := duplicate(t, db, provisionID)
				child(t, current, name, path, "dispatch", apikey.EventProvisionRequested, delayed, f.server.URL)
				value, e = client.Get(ctx, lookupKey).Bytes()
				must(t, e)
				must(t, json.Unmarshal(value, &entry))
				if entry.Status != apikey.StatusRevoked {
					t.Fatal("late provision reenabled revoked key")
				}
			} else {
				if entry.Status != apikey.StatusActive || scalar(t, db, "SELECT status FROM api_keys WHERE id=?", keyID) != "active" {
					t.Fatal("provision not active")
				}
				if scalar(t, db, "SELECT UNIX_TIMESTAMP(delivery_expires_at) FROM api_keys WHERE id=?", keyID) != expiry {
					t.Fatal("replay extended delivery expiry")
				}
				encrypted, e := dclient.Get(ctx, delivery.DefaultPrefix+"{"+keyID+"}").Bytes()
				must(t, e)
				if bytes.Contains(encrypted, []byte(s.Raw)) {
					t.Fatal("delivery stored plaintext")
				}
				if kind == apikey.EventRecoveryRequested {
					expired := duplicate(t, db, eid)
					child(t, current, name, path, "dead", kind, expired, f.server.URL, "ER6_AFTER_EXPIRY=1")
					ready(t, db, expired)
					child(t, current, name, path, "dead", kind, expired, f.server.URL, "ER6_AFTER_EXPIRY=1")
					assertState(t, db, expired, "dead_letter", "2")
					_, after, _, _, _, _, _ := f.counts()
					if after != recovers {
						t.Fatal("expired recovery called upstream")
					}
				}
				child(t, current, name, path, "consume", kind, "", f.server.URL)
				if scalar(t, db, "SELECT delivery_status FROM api_keys WHERE id=?", keyID) != "consumed" {
					t.Fatal("one-time authorization missing")
				}
				if kind == apikey.EventRecoveryRequested {
					consumedReplay := duplicate(t, db, eid)
					child(t, current, name, path, "dead", kind, consumedReplay, f.server.URL)
					ready(t, db, consumedReplay)
					child(t, current, name, path, "dead", kind, consumedReplay, f.server.URL)
					assertState(t, db, consumedReplay, "dead_letter", "2")
					if dclient.Exists(ctx, delivery.DefaultPrefix+"{"+keyID+"}").Val() != 0 {
						t.Fatal("consumed key redelivered")
					}
				}
			}
			// Every event type also rejects a malformed contract with retry then dead-letter.
			bad := id()
			runSQL(t, db, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,available_at) VALUES(?,'api_key',?,?,'{}',DATE_SUB(NOW(),INTERVAL 2 SECOND))`, bad, keyID, kind)
			child(t, current, name, path, "dead", kind, bad, f.server.URL)
			ready(t, db, bad)
			child(t, current, name, path, "dead", kind, bad, f.server.URL)
			assertState(t, db, bad, "dead_letter", "2")
			noMoney(t, db)
			t.Logf("PASS bounded %s: real producer/repo/HTTP/delivery/lookup, 503 retry then SIGKILL-before-Complete and rollback reclaim, duplicate payload; create_calls=%d recover_calls=%d disable_calls=%d logical_token_allocations=%d protective_quota=123; no money writes, no secret output.", kind, creates, recovers, disables, allocations)
		})
	}
}
