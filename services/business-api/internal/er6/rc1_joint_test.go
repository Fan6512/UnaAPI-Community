package er6

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/delivery"
	keymysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/provision"
	keyredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/redisrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	outboxmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

type rc1Transport func(*http.Request) (*http.Response, error)

func (f rc1Transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func rc1ErrorCode(message string) string {
	for _, known := range []error{newapi.ErrInvalidRequest, newapi.ErrUnauthorized, newapi.ErrConflict, newapi.ErrRecoveryExpired, newapi.ErrNotFound, newapi.ErrRateLimited, newapi.ErrUnavailable, newapi.ErrInvalidResponse, delivery.ErrInvalidKeyring, delivery.ErrCorruptDelivery, delivery.ErrDeliveryMismatch, delivery.ErrInvalidDelivery, delivery.ErrUnknownKEK, apikey.ErrConflict} {
		if strings.Contains(message, known.Error()) {
			return known.Error()
		}
	}
	if message == "" {
		return "none"
	}
	return "unclassified-redacted"
}

// Uses the actual seven-patch executable, not the E-R6 Fake NewAPI HTTP handler.
func rc1Fork(t *testing.T, machine string) string { base, _ := rc1ForkDB(t, machine); return base }

func rc1ForkDB(t *testing.T, machine string) (string, *sql.DB) {
	base, db, _ := rc1ForkControlled(t, machine)
	return base, db
}

func rc1ForkControlled(t *testing.T, machine string) (string, *sql.DB, func()) {
	t.Helper()
	binary, err := filepath.Abs(os.Getenv("RC1_NEWAPI_BINARY"))
	must(t, err)
	if os.Getenv("RC1_NEWAPI_BINARY") == "" {
		t.Fatal("RC1_NEWAPI_BINARY required")
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	port := probe.Addr().(*net.TCPAddr).Port
	must(t, probe.Close())
	dir := t.TempDir()
	var remote *sql.DB
	dsn := ""
	if os.Getenv("CM_CONTRACT_R4") == "1" {
		database := "er6_cm_remote_" + id()
		root, e := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/?multiStatements=true&parseTime=true")
		must(t, e)
		t.Cleanup(func() { root.Close() })
		runSQL(t, root, "CREATE DATABASE "+database)
		remote = open(t, database)
		t.Cleanup(func() { remote.Close(); runSQL(t, root, "DROP DATABASE "+database) })
		dsn = "root@tcp(127.0.0.1:33414)/" + database + "?charset=utf8mb4&parseTime=True&loc=Local"
	}
	cmd := exec.Command(binary)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PORT="+fmt.Sprint(port), "SQL_DSN="+dsn, "REDIS_CONN_STRING=",
		"SQLITE_PATH="+filepath.Join(dir, "newapi.db"), "SESSION_SECRET="+id()+id(),
		"UNA_INTERNAL_PROVISION_TOKEN="+machine, "UNA_TOKEN_RECOVERY_KEK_B64="+base64.StdEncoding.EncodeToString([]byte(id())),
		"UNA_TOKEN_RECOVERY_KEK_VERSION=rc1", "MEMORY_CACHE_ENABLED=false", "GIN_MODE=release", "RELAY_TIMEOUT=2")
	// Fork logs may contain provider data; never upload raw process output.
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	must(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(60 * time.Second)
	for {
		res, e := client.Get(base + "/api/status")
		if e == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("real NewAPI startup failed; output suppressed")
		}
		time.Sleep(100 * time.Millisecond)
	}
	password := id() + id()
	status, body, _ := rc1Request(t, base+"/api/setup", map[string]any{"username": "rc1admin", "password": password, "confirmPassword": password, "SelfUseModeEnabled": true, "DemoSiteEnabled": false}, "")
	var setup struct {
		Success bool `json:"success"`
	}
	must(t, json.Unmarshal(body, &setup))
	if status != 200 || !setup.Success {
		t.Fatal("disposable NewAPI setup failed")
	}
	restart := func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		next := exec.Command(binary)
		next.Dir = cmd.Dir
		next.Env = cmd.Env
		next.Stdout, next.Stderr = io.Discard, io.Discard
		must(t, next.Start())
		cmd = next
		until(t, "same database fork restart", func() bool {
			r, e := client.Get(base + "/api/status")
			if e != nil {
				return false
			}
			defer r.Body.Close()
			return r.StatusCode == 200
		})
	}
	return base, remote, restart
}

func rc1Request(t *testing.T, url string, payload any, key string) (int, []byte, http.Header) {
	t.Helper()
	body, err := json.Marshal(payload)
	must(t, err)
	method := http.MethodPost
	if payload == nil {
		method = http.MethodGet
	}
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	must(t, err)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	must(t, err)
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	must(t, err)
	return response.StatusCode, data, response.Header
}

func TestRC1RealForkJoint(t *testing.T) {
	if os.Getenv("UNA_RC1_JOINT") != "1" {
		t.Skip("real fork RC1 opt-in")
	}
	guard(t)
	name, db, path, s := fresh(t, "rc1")
	base := rc1Fork(t, s.Machine)
	var calls atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+s.Channel {
			w.WriteHeader(404)
			return
		}
		var request struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil || request.Model != "deepseek-v4-flash" {
			w.WriteHeader(400)
			return
		}
		calls.Add(1)
		w.Header().Set("X-Oneapi-Request-Id", "upstream-must-not-leak")
		usage := map[string]int{"prompt_tokens": 100, "completion_tokens": 50, "total_tokens": 150}
		if request.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			chunk, _ := json.Marshal(map[string]any{"id": "rc1", "object": "chat.completion.chunk", "model": request.Model, "choices": []any{map[string]any{"index": 0, "delta": map[string]string{"content": "ok"}, "finish_reason": nil}}})
			fmt.Fprintf(w, "data: %s\n\n", chunk)
			chunk, _ = json.Marshal(map[string]any{"id": "rc1", "object": "chat.completion.chunk", "model": request.Model, "choices": []any{map[string]any{"index": 0, "delta": map[string]string{}, "finish_reason": "stop"}}, "usage": usage})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "rc1", "object": "chat.completion", "model": request.Model, "choices": []any{map[string]any{"index": 0, "message": map[string]string{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}}, "usage": usage})
	}))
	defer provider.Close()

	// Real producer -> SQL outbox -> real provision handler -> actual fork -> delivery/lookup.
	eid := id()
	child(t, os.Args[0], name, path, "produce-key", apikey.EventProvisionRequested, eid, base)
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
	defer client.Close()
	// E-R6 intentionally retains its final revoke envelope in DB1 under the shared fixture key ID.
	dclient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415", DB: 2})
	defer dclient.Close()
	deliveryKey := delivery.DefaultPrefix + "{" + keyID + "}"
	regressionDelivery := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415", DB: 1})
	defer regressionDelivery.Close()
	previousEnvelope, previousErr := regressionDelivery.Get(ctx, deliveryKey).Bytes()
	if previousErr != nil && previousErr != redis.Nil {
		must(t, previousErr)
	}
	previousHash := sha256.Sum256(previousEnvelope)
	if dclient.Exists(ctx, deliveryKey).Val() != 0 {
		t.Fatal("RC1 dedicated delivery database already contains fixture state")
	}
	ring, err := delivery.NewKeyring("v1", map[string][]byte{"v1": s.KEK})
	must(t, err)
	deliveryStore, err := delivery.NewStore(dclient, ring, delivery.Config{})
	must(t, err)
	keyRepo := keymysql.New(db)
	lastHTTP := "no HTTP response"
	makeHandler := func(url string) *provision.Handler {
		httpClient := &http.Client{Transport: rc1Transport(func(request *http.Request) (*http.Response, error) {
			response, e := http.DefaultTransport.RoundTrip(request)
			if e != nil {
				lastHTTP = "transport error (redacted)"
				return response, e
			}
			data, e := io.ReadAll(io.LimitReader(response.Body, 16385))
			_ = response.Body.Close()
			response.Body = io.NopCloser(bytes.NewReader(data))
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(data, &fields)
			var contract, external, raw, prefix, suffix, forkError string
			_ = json.Unmarshal(fields["contract_version"], &contract)
			_ = json.Unmarshal(fields["external_id"], &external)
			_ = json.Unmarshal(fields["raw_key"], &raw)
			_ = json.Unmarshal(fields["display_prefix"], &prefix)
			_ = json.Unmarshal(fields["last4"], &suffix)
			_ = json.Unmarshal(fields["error"], &forkError)
			switch forkError {
			case "", "invalid request", "una token provision is not configured", "token provision failed", "idempotency key conflict", "una internal authorization failed":
			default:
				forkError = "unclassified-redacted"
			}
			var replayed bool
			_ = json.Unmarshal(fields["replayed"], &replayed)
			lastHTTP = fmt.Sprintf("status=%d content_type_json=%t fields=%d contract_ok=%t external_id_valid=%t raw_key_len=%d raw_key_valid=%t prefix_ok=%t suffix_ok=%t replayed=%t", response.StatusCode, strings.HasPrefix(response.Header.Get("Content-Type"), "application/json"), len(fields), contract == "una-token-provision.v1", regexp.MustCompile(`^[1-9][0-9]*$`).MatchString(external), len(raw), regexp.MustCompile(`^sk-una-[A-Za-z0-9]{48}$`).MatchString(raw), len(raw) >= 12 && prefix == raw[:12], len(raw) >= 4 && suffix == raw[len(raw)-4:], replayed)
			lastHTTP += " error_code=" + forkError
			return response, e
		})}
		a, e := newapi.NewHTTPAdapter(newapi.HTTPAdapterConfig{BaseURL: url, MachineCredential: s.Machine, OwnerUserID: 1, Client: httpClient})
		must(t, e)
		h, e := provision.NewHandler(provision.Config{Repository: keyRepo, NewAPI: a, Delivery: deliveryStore, Gateway: keyredis.New(client, "er6:"+name+":lookup:"), HMACSecret: s.HMAC, HMACVersion: "v1", BcryptCost: bcrypt.MinCost, DeliveryTTL: 2 * time.Minute, TokenQuota: 100000000})
		must(t, e)
		return h
	}
	assertRC1State := func(event, status, attempts string) {
		t.Helper()
		var actual string
		var lastError sql.NullString
		must(t, db.QueryRow("SELECT CONCAT(status,':',attempts),last_error FROM outbox_events WHERE id=?", event).Scan(&actual, &lastError))
		if actual != status+":"+attempts {
			t.Fatalf("outbox state=%s want=%s:%s last_error_code=%s; fork %s", actual, status, attempts, rc1ErrorCode(lastError.String), lastHTTP)
		}
	}
	dispatch := func(event string, h outbox.Handler) {
		d := outbox.Dispatcher{Store: outboxmysql.New(db), EventID: event, WorkerID: id(), LockTimeout: time.Second, MaxAttempts: 8, BaseBackoff: 100 * time.Millisecond, Handlers: map[string]outbox.Handler{apikey.EventProvisionRequested: h}}
		n, e := d.ProcessOnce(ctx)
		must(t, e)
		if n != 1 {
			t.Fatal("RC1 event not claimed")
		}
	}
	ready(t, db, eid)
	dispatch(eid, makeHandler("http://127.0.0.1:1"))
	assertRC1State(eid, "retry", "1")
	ready(t, db, eid)
	dispatch(eid, makeHandler(base))
	assertRC1State(eid, "completed", "2")
	external := scalar(t, db, "SELECT newapi_token_id FROM api_keys WHERE id=?", keyID)
	expires := scalar(t, db, "SELECT UNIX_TIMESTAMP(delivery_expires_at) FROM api_keys WHERE id=?", keyID)
	copy := duplicate(t, db, eid)
	dispatch(copy, makeHandler(base))
	assertRC1State(copy, "completed", "1")
	if external != scalar(t, db, "SELECT newapi_token_id FROM api_keys WHERE id=?", keyID) || expires != scalar(t, db, "SELECT UNIX_TIMESTAMP(delivery_expires_at) FROM api_keys WHERE id=?", keyID) {
		t.Fatal("replay replaced token or extended delivery")
	}
	key, err := keyRepo.GetByID(ctx, keyID)
	must(t, err)
	actualAdapter, err := newapi.NewHTTPAdapter(newapi.HTTPAdapterConfig{BaseURL: base, MachineCredential: s.Machine, OwnerUserID: 1})
	must(t, err)
	command := newapi.CreateTokenCommand{IdempotencyKey: opID, UnaUserID: user, Name: key.NewAPITokenName, Quota: 100000000}
	replayed, err := actualAdapter.CreateToken(ctx, command)
	must(t, err)
	recovered, err := actualAdapter.RecoverToken(ctx, command)
	must(t, err)
	if replayed.ExternalID != external || recovered.ExternalID != external || replayed.RawKey != recovered.RawKey {
		t.Fatal("actual fork provision replay/recovery changed token")
	}
	raw, err := deliveryStore.Consume(ctx, key, func() (bool, error) { return keyRepo.CompareAndConsumeDelivery(ctx, user, keyID, time.Now().UTC()) })
	must(t, err)
	defer clear(raw)
	if !bytes.Equal(raw, []byte(replayed.RawKey)) {
		t.Fatal("delivery differs from actual fork recovery")
	}
	if _, err = deliveryStore.Consume(ctx, key, func() (bool, error) { return keyRepo.CompareAndConsumeDelivery(ctx, user, keyID, time.Now().UTC()) }); err == nil {
		t.Fatal("key delivered twice")
	}
	lookupKeys, err := client.Keys(ctx, "er6:"+name+":lookup:*").Result()
	must(t, err)
	if len(lookupKeys) != 1 {
		t.Fatal("missing or duplicate Gateway key lookup")
	}
	lookup, err := client.Get(ctx, lookupKeys[0]).Bytes()
	must(t, err)
	var entry apikey.LookupEntry
	must(t, json.Unmarshal(lookup, &entry))
	if entry.APIKeyID != keyID || entry.UserID != user || entry.Status != apikey.StatusActive || bytes.Contains(lookup, raw) {
		t.Fatal("lookup ownership/status or plaintext guard failed")
	}

	// Reuse the real channel mutation and dispatcher; only the model provider is fake.
	runSQL(t, db, `INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,cost_input_price,cost_output_price,cost_cache_hit_ratio,serving) VALUES(?,'er6-model','RC1','fake','text','per_token',1,2,0.5,1,1,TRUE)`, id())
	runSQL(t, db, `INSERT INTO model_capabilities(id,model,max_context) VALUES(?,'er6-model',4096)`, id())
	runSQL(t, db, `INSERT INTO upstream_channels(id,name,provider,adapter_type,base_url,settings) VALUES(?,'rc1-channel','fake','openai-compatible',?,'{"group":"default"}')`, channelID, provider.URL)
	secretRing, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": s.KEK})
	must(t, err)
	sealed, err := secretRing.Seal([]byte(s.Channel), channeladmin.CredentialAAD(channelID))
	must(t, err)
	envelope, err := json.Marshal(channeladmin.SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext})
	must(t, err)
	runSQL(t, db, `INSERT INTO channel_credentials(channel_id,secret_envelope,secret_kek_version,secret_fingerprint,version) VALUES(?,?,'v1',?,1)`, channelID, envelope, strings.Repeat("a", 64))
	ratio, err := billing.ParseRatio("1.0000")
	must(t, err)
	_, err = billingmysql.New(db).ApplyMappingMutation(ctx, channeladmin.MappingMutation{Create: true, Mapping: billing.ChannelMapping{ID: mappingID, ChannelID: channelID, Model: "er6-model", UpstreamModel: "deepseek-v4-flash", Priority: 1, Weight: 1, CostRatio: ratio, Status: billing.MappingActive}, Actor: channeladmin.Actor{UserID: user, Role: "admin"}, Reason: "RC1 synthetic", IdempotencyKey: id(), RequestHash: strings.Repeat("a", 64), At: time.Now().UTC().Add(-2 * time.Second)})
	must(t, err)
	channelEvent := scalar(t, db, "SELECT id FROM outbox_events WHERE event_type=?", channelmirror.EventTypeRequested)
	ready(t, db, channelEvent)
	child(t, os.Args[0], name, path, "kill", channelmirror.EventTypeRequested, channelEvent, base)
	assertState(t, db, channelEvent, "processing", "1")
	ready(t, db, channelEvent)
	child(t, os.Args[0], name, path, "dispatch", channelmirror.EventTypeRequested, channelEvent, base)
	assertState(t, db, channelEvent, "retry", "2")
	if scalar(t, db, "SELECT last_error FROM outbox_events WHERE id=?", channelEvent) != newapi.ErrConflict.Error() {
		t.Fatal("mirror replay did not retain expected idempotency conflict")
	}
	channelExternal := scalar(t, db, "SELECT newapi_channel_id FROM channel_mappings WHERE id=?", mappingID)
	projection, err := billingmysql.New(db).GetMirrorProjection(ctx, mappingID)
	must(t, err)
	probeStatus := 0
	mirrorAdapter, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: base, MachineCredential: s.Machine, Client: &http.Client{Transport: rc1Transport(func(request *http.Request) (*http.Response, error) {
		response, e := http.DefaultTransport.RoundTrip(request)
		if response != nil {
			probeStatus = response.StatusCode
		}
		return response, e
	})}})
	must(t, err)
	// ConfirmMirrorSync adds channel_id after creation; the fork fingerprints that optional field.
	_, err = mirrorAdapter.ApplyChannel(ctx, newapi.ApplyChannelCommand{
		MappingID: projection.Mapping.ID, Model: projection.Mapping.Model,
		DesiredVersion: projection.Mapping.DesiredVersion, ChannelDesiredVersion: projection.Channel.DesiredVersion,
		ChannelID: projection.Mapping.NewAPIChannelID, ChannelName: projection.Channel.Name,
		Provider: projection.Channel.Provider, AdapterType: projection.Channel.AdapterType,
		BaseURL: projection.Channel.BaseURL, Settings: projection.Channel.Settings, Credential: s.Channel,
		UpstreamModel: projection.Mapping.UpstreamModel, Priority: projection.Mapping.Priority,
		Weight: projection.Mapping.Weight, CostRatio: projection.Mapping.CostRatio.String(), Enabled: true,
	})
	if !errors.Is(err, newapi.ErrConflict) || probeStatus != http.StatusConflict {
		t.Fatal("actual fork did not reproduce channel_id replay fingerprint conflict")
	}
	copy = duplicate(t, db, channelEvent)
	child(t, os.Args[0], name, path, "dispatch", channelmirror.EventTypeRequested, copy, base)
	assertState(t, db, copy, "retry", "1")
	if scalar(t, db, "SELECT last_error FROM outbox_events WHERE id=?", copy) != newapi.ErrConflict.Error() {
		t.Fatal("duplicate mirror payload lost conflict")
	}
	if channelExternal != scalar(t, db, "SELECT newapi_channel_id FROM channel_mappings WHERE id=?", mappingID) {
		t.Fatal("mirror replay allocated another channel")
	}
	t.Log("BLOCKED Channel Mirror replay: actual initial handler created/synced channel, SIGKILL before Complete; reclaim retry:2 and duplicate retry:1 retain idempotency conflict; direct real HTTP replay returns 409 when confirmed channel_id changes request fingerprint. No event forced complete; no Business/fork fix authorized. Continuing inference/Billing using that actual created channel.")

	requestIDs := map[string]bool{}
	for _, stream := range []bool{false, true} {
		var status int
		var body []byte
		var headers http.Header
		var errorCode string
		deadline := time.Now().Add(time.Minute)
		for {
			status, body, headers = rc1Request(t, base+"/v1/chat/completions", map[string]any{"model": "er6-model", "stream": stream, "stream_options": map[string]bool{"include_usage": true}, "messages": []any{map[string]string{"role": "user", "content": "RC1"}}}, string(raw))
			var failure struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			_ = json.Unmarshal(body, &failure)
			errorCode = failure.Error.Code
			// The unchanged fork's first CPU sample can reject a request before provider dispatch.
			if status != 503 || errorCode != "system_cpu_overloaded" || time.Now().After(deadline) {
				break
			}
			time.Sleep(time.Second)
		}
		rid := headers.Get("X-Oneapi-Request-Id")
		_, duplicateID := requestIDs[rid]
		if status != 200 || !regexp.MustCompile(`^[0-9]{23}[A-Za-z0-9]{16}$`).MatchString(rid) || duplicateID {
			if !regexp.MustCompile(`^[a-z_]{1,64}$`).MatchString(errorCode) {
				errorCode = "unclassified-redacted"
			}
			t.Fatalf("real relay status=%d error_code=%s or unique local request_id failed", status, errorCode)
		}
		requestIDs[rid] = stream
		if bytes.Contains(body, []byte("upstream-must-not-leak")) {
			t.Fatal("upstream request id leaked")
		}
		if stream && (!bytes.Contains(body, []byte("data: [DONE]")) || !bytes.Contains(body, []byte(`"prompt_tokens":100`))) {
			t.Fatal("SSE usage/final marker missing")
		}
		if !stream && !bytes.Contains(body, []byte(`"completion_tokens":50`)) {
			t.Fatal("nonstream usage missing")
		}
	}
	if calls.Load() != 2 {
		t.Fatal("unexpected provider calls")
	}
	source, err := newapi.NewLogHTTPAdapter(newapi.LogHTTPAdapterConfig{BaseURL: base, MachineCredential: s.Machine})
	must(t, err)
	var page ingest.Page
	until(t, "actual fork consume logs", func() bool {
		var e error
		page, e = source.ListBillingLogs(ctx, ingest.PageRequest{Start: time.Now().Add(-time.Hour), End: time.Now().Add(time.Minute), Limit: 100})
		return e == nil && len(page.Rows) == 2
	})
	// Business currently stores NewAPI log ID; request_id remains a wire-level fork contract.
	status, body, _ := rc1Request(t, fmt.Sprintf("%s/api/una/internal/logs?type=2&start_timestamp=%d&end_timestamp=%d&limit=100", base, time.Now().Add(-time.Hour).Unix(), time.Now().Add(time.Minute).Unix()), nil, s.Machine)
	var wire struct {
		Data []struct {
			ID        string `json:"id"`
			RequestID string `json:"request_id"`
			IsStream  bool   `json:"is_stream"`
		} `json:"data"`
	}
	must(t, json.Unmarshal(body, &wire))
	if status != 200 || len(wire.Data) != 2 {
		t.Fatal("fork wire logs missing")
	}
	logIDs := map[string]bool{}
	for _, row := range wire.Data {
		stream, ok := requestIDs[row.RequestID]
		if !ok || stream != row.IsStream || logIDs[row.ID] {
			t.Fatal("request_id/nonstream/SSE wire linkage failed")
		}
		logIDs[row.ID] = true
	}
	for _, row := range page.Rows {
		if !logIDs[row.ID] || row.TokenID != external || row.ChannelID == nil || fmt.Sprint(*row.ChannelID) != channelExternal || row.PromptTokens == nil || *row.PromptTokens != 100 || row.CompletionTokens == nil || *row.CompletionTokens != 50 {
			t.Fatal("fork logs lost stable log/token/channel/usage linkage")
		}
	}
	wallets, err := wallet.NewService(walletmysql.New(db))
	must(t, err)
	_, err = wallets.CreditIneligible(ctx, wallet.WriteCommand{UserID: user, TransactionNo: "rc1-synthetic-seed", Amount: 10000, FundingSource: wallet.FundingSourceOther})
	must(t, err)
	before, err := wallets.Get(ctx, user)
	must(t, err)
	ingester, err := ingest.NewService(source, ingestmysql.New(db), ingest.Config{Overlap: time.Hour, PageSize: 100, HoldMaxRetry: 3, Now: func() time.Time { return time.Now().Add(time.Second) }})
	must(t, err)
	report, err := ingester.RunOnce(ctx)
	must(t, err)
	if report.Inserted != 2 || report.Held != 0 {
		for _, reason := range []ingest.HoldReason{ingest.HoldUnattributed, ingest.HoldAliasMissing, ingest.HoldChannelMissing, ingest.HoldPricingMissing, ingest.HoldCapabilitiesMissing, ingest.HoldMalformed} {
			t.Logf("ingest hold reason=%s count=%s", reason, scalar(t, db, "SELECT COUNT(*) FROM billing_ingest_hold WHERE reason_code=?", reason))
		}
		t.Fatalf("real logs ingest fetched=%d inserted=%d duplicate=%d held=%d pages=%d; expected two billable rows", report.Fetched, report.Inserted, report.Duplicate, report.Held, report.Pages)
	}
	logs := billingmysql.New(db)
	settlement, err := billing.NewSettlement(logs, wallets)
	must(t, err)
	settled := map[string]bool{}
	// The repository exposes one oldest row per user to serialize wallet settlement.
	for range 2 {
		pending, err := logs.ListUnbilled(ctx, 10)
		must(t, err)
		if len(pending) != 1 || settled[pending[0].ID] {
			t.Fatal("per-user settlement queue did not advance exactly once")
		}
		row := pending[0]
		settled[row.ID] = true
		_, err = settlement.Settle(ctx, row)
		must(t, err)
		_, err = settlement.Settle(ctx, row)
		must(t, err)
	}
	pending, err := logs.ListUnbilled(ctx, 10)
	must(t, err)
	if len(pending) != 0 {
		t.Fatal("settlement queue retained unexpected rows")
	}
	report, err = ingester.RunOnce(ctx)
	must(t, err)
	if report.Inserted != 0 || report.Duplicate != 2 || report.Held != 0 {
		t.Fatal("source replay did not deduplicate")
	}
	after, err := wallets.Get(ctx, user)
	must(t, err)
	if after.Balance != before.Balance-4 || scalar(t, db, "SELECT COUNT(*) FROM transactions WHERE type='consume'") != "2" || scalar(t, db, "SELECT COUNT(*) FROM request_logs WHERE is_billed=1") != "2" {
		t.Fatal("settlement replay duplicated or miscomputed debit")
	}
	for logID := range logIDs {
		if scalar(t, db, "SELECT COUNT(*) FROM request_logs WHERE newapi_log_id=?", logID) != "1" {
			t.Fatal("Billing lost stable fork log ID")
		}
	}
	revokeEvent := id()
	child(t, os.Args[0], name, path, "produce-revoke", apikey.EventRevokeRequested, revokeEvent, base)
	ready(t, db, revokeEvent)
	child(t, os.Args[0], name, path, "dispatch", apikey.EventRevokeRequested, revokeEvent, base)
	assertState(t, db, revokeEvent, "completed", "1")
	status, _, _ = rc1Request(t, base+"/v1/chat/completions", map[string]any{"model": "er6-model", "messages": []any{map[string]string{"role": "user", "content": "revoked"}}}, string(raw))
	if status != 401 || calls.Load() != 2 || scalar(t, db, "SELECT status FROM api_keys WHERE id=?", keyID) != "revoked" {
		t.Fatal("real fork revoked key still usable")
	}
	remainingEnvelope, remainingErr := regressionDelivery.Get(ctx, deliveryKey).Bytes()
	if remainingErr != nil && remainingErr != redis.Nil {
		must(t, remainingErr)
	}
	if previousErr != remainingErr || previousHash != sha256.Sum256(remainingEnvelope) {
		t.Fatal("RC1 modified retained E-R6 delivery state")
	}
	assertState(t, db, channelEvent, "retry", "2")
	assertState(t, db, copy, "retry", "1")
	t.Log("PARTIAL: actual seven-patch NewAPI SQLite + Business MySQL/Redis provision retry/replay/recovery/one-time delivery/revoke; real-created channel -> Fake provider nonstream+SSE -> local request_id -> real logs -> ingest replay -> two single debits. Channel Mirror replay remains BLOCKED HTTP409 with retained retry events; whole RC1 NOT VERIFIED. E-R6 Fake NewAPI regressions remain separate.")
}
