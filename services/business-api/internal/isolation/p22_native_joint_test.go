package isolation

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
)

type p22MirrorRoundTripper func(*http.Request) (*http.Response, error)

func (f p22MirrorRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Real native relay and private Mirror/log APIs; provider and all credentials are synthetic.
func TestP22NativeImageRelayMirrorIngestWallet(t *testing.T) {
	p22NativeRelayMirrorIngestWallet(t, false, false, false)
}

func TestP22NativeTextRelayMirrorIngestWallet(t *testing.T) {
	p22NativeRelayMirrorIngestWallet(t, true, false, false)
}

func TestP22NativeDisabledKeyPreservesOtherAccountAndExactCosts(t *testing.T) {
	p22NativeRelayMirrorIngestWallet(t, true, true, false)
}

func TestP22NativeStreamPinsOriginalPriceAcrossBoundaryAndR2R3WithDisabledKey(t *testing.T) {
	p22NativeRelayMirrorIngestWallet(t, true, true, true)
}

func p22NativeRelayMirrorIngestWallet(t *testing.T, text, disabledKey, repriceStream bool) {
	t.Helper()
	if os.Getenv("UNA_AB_ISOLATED") != "1" {
		t.Skip("task-owned Linux native Fork required")
	}
	const forkURL = "http://127.0.0.1:3008"
	const credential = "una-ab-isolated-internal-token-20261021"
	var calls atomic.Int32
	streamStarted, finishStream := make(chan struct{}), make(chan struct{})
	var finishOnce sync.Once
	var streamBoundary time.Time
	var syntheticImages []map[string]string
	for i := 0; i < 3; i++ {
		img := image.NewRGBA(image.Rect(0, 0, 1, 1))
		img.SetRGBA(0, 0, color.RGBA{R: uint8(i + 1), A: 255})
		var encoded bytes.Buffer
		must(t, png.Encode(&encoded, img))
		syntheticImages = append(syntheticImages, map[string]string{"b64_json": base64.StdEncoding.EncodeToString(encoded.Bytes())})
	}
	listener, err := net.Listen("tcp", "127.0.0.1:80")
	must(t, err)
	provider := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"sensenova-u1.5-lite"}]}`)
			return
		}
		path := "/v1/images/generations"
		if text {
			path = "/v1/chat/completions"
		}
		key := r.Header.Get("Authorization")
		if r.URL.Path != path || (key != "Bearer isolated-p22-key" && !(disabledKey && key == "Bearer isolated-p22-backup-key")) {
			t.Errorf("unexpected synthetic provider request %s", r.URL.Path)
			http.Error(w, "fixture", 400)
			return
		}
		calls.Add(1)
		if text {
			var submitted struct {
				Stream bool `json:"stream"`
			}
			if repriceStream {
				if err := json.NewDecoder(r.Body).Decode(&submitted); err != nil {
					t.Error(err)
					http.Error(w, "fixture body", 400)
					return
				}
			}
			if repriceStream && submitted.Stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"id\":\"p22-stream\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"sensenova-u1.5-lite\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"synthetic\"},\"finish_reason\":null}]}\n\n")
				// 原生转发保留最后一事件供 usage 解析；第二条非终态事件释放首条。
				fmt.Fprint(w, "data: {\"id\":\"p22-stream\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"sensenova-u1.5-lite\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\" continued\"},\"finish_reason\":null}]}\n\n")
				w.(http.Flusher).Flush()
				t.Log("synthetic stream two opening events flushed; holding body")
				close(streamStarted)
				<-finishStream
				fmt.Fprint(w, "data: {\"id\":\"p22-stream\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"sensenova-u1.5-lite\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1000000,\"completion_tokens\":1000000,\"total_tokens\":2000000,\"prompt_tokens_details\":{\"cached_tokens\":400000}}}\n\ndata: [DONE]\n\n")
				return
			}
			fmt.Fprint(w, `{"id":"p22-text","object":"chat.completion","created":1,"model":"sensenova-u1.5-lite","choices":[{"index":0,"message":{"role":"assistant","content":"synthetic"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000000,"completion_tokens":1000000,"total_tokens":2000000,"prompt_tokens_details":{"cached_tokens":400000}}}`)
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"created": 1, "data": syntheticImages}); err != nil {
			t.Error(err)
		}
	}))
	provider.Listener = listener
	provider.Start()
	t.Cleanup(provider.Close)
	t.Cleanup(func() { finishOnce.Do(func() { close(finishStream) }) })
	now := time.Now().UTC()
	f := newP22FixtureTarget(t, "0.300000", &billing.SalesPolicy{Timezone: "UTC", Start: now.Add(-time.Minute).Format("15:04"), End: now.Add(time.Hour).Format("15:04"), Multiplier: "0.5000"}, "http://127.0.0.1")
	if text {
		input, output, cost, costCache := "3.000000", "5.000000", "1.000000", "0.5000"
		f.input = billing.AdminPricingInput{Model: f.input.Model + "-text", DisplayName: "隔离文本联合", Provider: "una", Type: billing.TypeText, Unit: billing.PerToken, InputPrice: &input, OutputPrice: &output, CostInputPrice: &cost, CostOutputPrice: &cost, CacheHitRatio: "0.2500", CostCacheHitRatio: &costCache, Status: billing.PricingActive, SalesPolicy: f.input.SalesPolicy}
		if repriceStream {
			streamBoundary = time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
			if time.Until(streamBoundary) < 8*time.Second {
				streamBoundary = streamBoundary.Add(time.Minute)
			}
			f.input.SalesPolicy.End = streamBoundary.Format("15:04")
		}
		f.published, err = f.prices.CreateAndEnable(f.ctx, f.actor, f.input, billing.ManualAdmissionInput{ChannelID: f.channel.ID, UpstreamModel: "sensenova-u1.5-lite", CostRatio: "2.0000", Priority: 100, Weight: 1, MaxContext: 3000000, APIFormat: "openai", VerificationEvidence: json.RawMessage(`{"synthetic":true}`)}, "隔离文本独立成本", "p22-joint-text-create-0001")
		must(t, err)
	}
	_, err = f.prices.SetServing(f.ctx, f.actor, f.input.Model, f.published.Revision, true, "隔离图片正式开放", "p22-joint-serving-0001")
	var convergence *billing.ServingConvergenceError
	if err != nil && !errors.As(err, &convergence) {
		t.Fatal(err)
	}
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	must(t, err)
	adapter, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: forkURL, MachineCredential: credential})
	must(t, err)
	mappings, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
	must(t, err)
	m := mappings[0]
	payload, err := json.Marshal(channelmirror.Requested{MappingID: m.ID, DesiredVersion: m.DesiredVersion})
	must(t, err)
	handler := channelmirror.Handler{Repository: f.repo, Adapter: adapter, Keyring: ring}
	event := outbox.Event{AggregateType: "channel_mapping", AggregateID: m.ID, EventType: channelmirror.EventTypeRequested, Payload: payload}
	must(t, handler.Handle(f.ctx, event))
	must(t, handler.Handle(f.ctx, event))
	if disabledKey {
		tester := p1DiscoveryTester("http://127.0.0.1:80")
		tester.Policy.AllowedHosts = []string{"127.0.0.1"}
		channels, err := channeladmin.NewService(f.repo, ring, tester)
		must(t, err)
		actor := channeladmin.Actor{UserID: f.actor.UserID, Role: "admin", Assurance: "step_up"}
		backup, err := channels.Create(f.ctx, actor, channeladmin.ChannelInput{Name: "p22-independent-backup", Provider: "una", AdapterType: "openai-compatible", BaseURL: "http://127.0.0.1", Settings: json.RawMessage(`{"group":"default"}`), DefaultPriority: 50, DefaultWeight: 1, Status: "active"}, "isolated-p22-backup-key", "隔离独立采购账户", "p22-joint-backup-create-0001")
		must(t, err)
		bm, err := channels.CreateMapping(f.ctx, actor, backup.ID, channeladmin.MappingInput{Model: f.input.Model, UpstreamModel: "sensenova-u1.5-lite", Priority: 50, Weight: 1, CostRatio: "3.0000", Status: "active", VerificationEvidence: json.RawMessage(`{"synthetic":true}`)}, "隔离独立成功成本", "p22-joint-backup-map-0001")
		must(t, err)
		mirror := func(id string, version uint64) {
			t.Helper()
			p, e := json.Marshal(channelmirror.Requested{MappingID: id, DesiredVersion: version})
			must(t, e)
			must(t, handler.Handle(f.ctx, outbox.Event{AggregateType: "channel_mapping", AggregateID: id, EventType: channelmirror.EventTypeRequested, Payload: p}))
		}
		mirror(bm.ID, bm.DesiredVersion)
		changed, err := channels.UpdateMapping(f.ctx, actor, f.channel.ID, m.ID, m.DesiredVersion, channeladmin.MappingInput{Model: f.input.Model, UpstreamModel: m.UpstreamModel, Priority: 100, Weight: 1, CostRatio: "2.0000", Status: "disabled"}, "仅停用失效Key保留其他账户", "p22-joint-disable-primary-0001")
		must(t, err)
		mirror(changed.ID, changed.DesiredVersion)
	}
	if !text {
		var snapshotChannel, remote uint64
		var operation string
		must(t, f.db.QueryRowContext(f.ctx, `SELECT o.id,CAST(JSON_UNQUOTE(JSON_EXTRACT(o.execution_snapshot,'$.fixed_image.channel_id')) AS UNSIGNED),o.remote_channel_id FROM channel_mirror_operations o JOIN channel_mappings m ON m.confirmed_mirror_operation_id=o.id WHERE m.id=?`, m.ID).Scan(&operation, &snapshotChannel, &remote))
		t.Logf("applied image operation=%s immutable supplier physical=%d confirmed physical=%d", operation, snapshotChannel, remote)
		if snapshotChannel != remote || remote == 0 {
			t.Fatalf("first create ACK did not bind image snapshot to actual physical identity: snapshot=%d confirmed=%d", snapshotChannel, remote)
		}
	}
	forkDB, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/una_ab_fork?parseTime=true")
	must(t, err)
	t.Cleanup(func() { _ = forkDB.Close() })
	result, err := forkDB.ExecContext(f.ctx, "INSERT INTO users(username,password,display_name,role,status,quota,`group`,aff_code,setting) VALUES(?,?,?,1,1,10000000,'default',?,'{}')", f.actor.UserID[:16], "synthetic-password", f.input.Model, f.actor.UserID[:12])
	must(t, err)
	owner, err := result.LastInsertId()
	must(t, err)
	tokens, err := newapi.NewHTTPAdapter(newapi.HTTPAdapterConfig{BaseURL: forkURL, MachineCredential: credential, OwnerUserID: int(owner)})
	must(t, err)
	quota := int64(1000000)
	if repriceStream {
		quota = 10000000
	}
	token, err := tokens.CreateToken(f.ctx, newapi.CreateTokenCommand{IdempotencyKey: "p22-joint-token-" + f.actor.UserID, UnaUserID: f.actor.UserID, Name: "p22-native-image", Quota: quota})
	must(t, err)
	key, err := billing.NewID()
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "INSERT INTO api_keys(id,user_id,name,provision_operation_id,key_hash_secure,key_hash_lookup,hmac_version,newapi_token_id) VALUES(?,?,'synthetic',?,?,?,'v1',?)", key, f.actor.UserID, key, "synthetic", strings.Repeat("a", 64), token.ExternalID)
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, "INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES(?,?,0,0,1)", f.actor.UserID, f.actor.UserID)
	must(t, err)
	wallets, err := wallet.NewService(walletmysql.New(f.db))
	must(t, err)
	seed := wallet.Amount(100000)
	if repriceStream {
		seed = 500000
	}
	_, err = wallets.CreditIneligible(f.ctx, wallet.WriteCommand{UserID: f.actor.UserID, TransactionNo: "p22-joint-seed", Amount: seed, FundingSource: wallet.FundingSourceOther})
	must(t, err)
	body, err := json.Marshal(map[string]any{"model": f.input.Model, "prompt": "synthetic image", "n": 4, "size": "1024x1024", "response_format": "b64_json"})
	must(t, err)
	path := "/v1/images/generations"
	if text {
		path = "/v1/chat/completions"
		requestBody := map[string]any{"model": f.input.Model, "messages": []map[string]string{{"role": "user", "content": "synthetic"}}, "max_tokens": 1000}
		if repriceStream {
			requestBody["stream"] = true
			requestBody["stream_options"] = map[string]any{"include_usage": true}
		}
		body, err = json.Marshal(requestBody)
		must(t, err)
	}
	req, err := http.NewRequestWithContext(f.ctx, http.MethodPost, forkURL+path, bytes.NewReader(body))
	must(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token.RawKey)
	req.Header.Set("X-Request-ID", "forged-client-price-identity")
	if repriceStream {
		t.Logf("starting native stream; real offpeak boundary=%s", streamBoundary)
	}
	response, err := http.DefaultClient.Do(req)
	must(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })
	if response.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 65536))
		t.Fatalf("native submission status=%d body=%s", response.StatusCode, raw)
	}
	var acceptedRevision uint64
	if repriceStream {
		t.Log("native stream response headers received")
		select {
		case <-streamStarted:
		case <-f.ctx.Done():
			t.Fatal("mock stream did not start")
		}
		original, err := f.prices.Get(f.ctx, f.input.Model)
		must(t, err)
		acceptedRevision = original.Revision
		recoverLostMirrorACK := func(event outbox.Event, target billing.ChannelMapping, owner string, revision uint64) {
			t.Helper()
			prepared, err := f.repo.PrepareMirrorOperation(f.ctx, target.ID, target.DesiredVersion, ring)
			must(t, err)
			var fingerprint string
			var envelope, snapshot []byte
			must(t, f.db.QueryRowContext(f.ctx, `SELECT request_fingerprint,request_envelope,execution_snapshot FROM channel_mirror_operations WHERE id=?`, prepared.ID).Scan(&fingerprint, &envelope, &snapshot))
			var appliedACK *billing.ExecutionGateProof
			lost, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: forkURL, MachineCredential: credential, Client: &http.Client{Transport: p22MirrorRoundTripper(func(r *http.Request) (*http.Response, error) {
				response, err := http.DefaultTransport.RoundTrip(r)
				if err != nil {
					return nil, err
				}
				raw, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
				response.Body.Close()
				if readErr != nil {
					return nil, readErr
				}
				if response.StatusCode != 200 {
					return nil, fmt.Errorf("synthetic lost-ACK request did not apply: status=%d", response.StatusCode)
				}
				var ack struct {
					ExecutionGate *billing.ExecutionGateProof `json:"execution_gate"`
				}
				if err = json.Unmarshal(raw, &ack); err != nil {
					return nil, err
				}
				appliedACK = ack.ExecutionGate
				return nil, context.DeadlineExceeded
			})}})
			must(t, err)
			lostHandler := handler
			lostHandler.Adapter = lost
			if err = lostHandler.Handle(f.ctx, event); !errors.Is(err, context.DeadlineExceeded) || !appliedACK.Matches(prepared.Command.ExecutionPricing) {
				t.Fatalf("expected real applied exact proof then lost ACK: err=%v proof=%+v", err, appliedACK)
			}
			var nativeOperation string
			var nativeVersion uint64
			var enabled bool
			must(t, forkDB.QueryRowContext(f.ctx, `SELECT operation_id,desired_version,enabled FROM una_channel_mirrors WHERE mapping_id=?`, target.ID).Scan(&nativeOperation, &nativeVersion, &enabled))
			if nativeOperation != prepared.ID || nativeVersion != target.DesiredVersion || enabled {
				t.Fatalf("lost ACK was not a real persisted closed target: operation=%s version=%d enabled=%t", nativeOperation, nativeVersion, enabled)
			}
			var pending string
			must(t, f.db.QueryRowContext(f.ctx, `SELECT status FROM channel_mirror_operations WHERE id=?`, prepared.ID).Scan(&pending))
			if pending != "pending" {
				t.Fatalf("Business guessed ACK after transport timeout: %s", pending)
			}
			if err = f.repo.AdvancePriceSwitch(f.ctx, owner, f.input.Model); !errors.As(err, &convergence) {
				t.Fatalf("partial pause confirmation advanced switch: %v", err)
			}
			current, err := f.prices.Get(f.ctx, f.input.Model)
			must(t, err)
			if current.Revision != revision || current.ConfigurationState != "pausing" {
				t.Fatalf("partial ACK changed sales version: %+v", current)
			}
			body, err := json.Marshal(map[string]any{"model": f.input.Model, "messages": []map[string]string{{"role": "user", "content": "must stay paused"}}})
			must(t, err)
			req, err := http.NewRequestWithContext(f.ctx, http.MethodPost, forkURL+"/v1/chat/completions", bytes.NewReader(body))
			must(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token.RawKey)
			beforeCalls := calls.Load()
			denied, err := http.DefaultClient.Do(req)
			must(t, err)
			_, err = io.Copy(io.Discard, denied.Body)
			denied.Body.Close()
			must(t, err)
			if denied.StatusCode == 200 || calls.Load() != beforeCalls {
				t.Fatalf("partial pause ACK reopened new submission: status=%d providercalls=%d->%d", denied.StatusCode, beforeCalls, calls.Load())
			}
			recovered, err := f.repo.PrepareMirrorOperation(f.ctx, target.ID, target.DesiredVersion, ring)
			must(t, err)
			if recovered.ID != prepared.ID || recovered.Complete {
				t.Fatal("timeout recovery replaced or guessed original operation")
			}
			must(t, handler.Handle(f.ctx, event))
			var afterFingerprint, status string
			var afterEnvelope, afterSnapshot []byte
			must(t, f.db.QueryRowContext(f.ctx, `SELECT request_fingerprint,request_envelope,execution_snapshot,status FROM channel_mirror_operations WHERE id=?`, prepared.ID).Scan(&afterFingerprint, &afterEnvelope, &afterSnapshot, &status))
			if status != "applied" || afterFingerprint != fingerprint || !bytes.Equal(envelope, afterEnvelope) || !bytes.Equal(snapshot, afterSnapshot) {
				t.Fatal("same-operation timeout recovery changed sealed request or price snapshot")
			}
			t.Logf("real Mirror applied then ACK timed out; partial pause stayed closed; original operation=%s exact retry recovered", prepared.ID)
		}
		for next := 1; next <= 2; next++ {
			t.Logf("starting controlled sales revision step=%d", next)
			current, err := f.prices.Get(f.ctx, f.input.Model)
			must(t, err)
			updated := f.input
			input, output := fmt.Sprintf("%d.000000", 3*(next+1)), fmt.Sprintf("%d.000000", 5*(next+1))
			updated.InputPrice, updated.OutputPrice = &input, &output
			_, err = f.prices.Update(f.ctx, f.actor, f.input.Model, current.Revision, updated, "流式在途受控改价", fmt.Sprintf("p22-stream-price-step-%04d", next))
			if !errors.As(err, &convergence) {
				t.Fatalf("stream price switch must start controlled: %v", err)
			}
			for phase := 0; phase < 3; phase++ {
				t.Logf("mirroring controlled step=%d phase=%d", next, phase)
				var owner string
				must(t, f.db.QueryRowContext(f.ctx, `SELECT active_price_operation_id FROM model_pricing WHERE model=?`, f.input.Model).Scan(&owner))
				targets, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
				must(t, err)
				for index, target := range targets {
					payload, err := json.Marshal(channelmirror.Requested{MappingID: target.ID, DesiredVersion: target.DesiredVersion})
					must(t, err)
					event := outbox.Event{AggregateType: "channel_mapping", AggregateID: target.ID, EventType: channelmirror.EventTypeRequested, Payload: payload}
					if next == 1 && phase == 0 && index == len(targets)-1 {
						recoverLostMirrorACK(event, target, owner, current.Revision)
						continue
					}
					if err = handler.Handle(f.ctx, event); err != nil {
						t.Fatalf("real controlled switch step=%d phase=%d failed with disabled primary: %v", next, phase, err)
					}
				}
				must(t, f.repo.AdvancePriceSwitch(f.ctx, owner, f.input.Model))
			}
		}
		current, err := f.prices.Get(f.ctx, f.input.Model)
		must(t, err)
		if current.Revision != acceptedRevision+2 {
			t.Fatalf("expected two sales revisions while original stream remains inflight: initial=%d final=%d", acceptedRevision, current.Revision)
		}
		if wait := time.Until(streamBoundary); wait > 0 {
			timer := time.NewTimer(wait + 10*time.Millisecond)
			select {
			case <-timer.C:
			case <-f.ctx.Done():
				timer.Stop()
				t.Fatal("stream boundary deadline")
			}
		}
		finishOnce.Do(func() { close(finishStream) })
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 65536))
	response.Body.Close()
	must(t, err)
	if response.StatusCode != 200 {
		t.Fatalf("native image status=%d body=%s", response.StatusCode, raw)
	}
	if calls.Load() != 1 {
		t.Fatalf("provider calls=%d", calls.Load())
	}
	var nativeID, requestID string
	deadline := time.Now().Add(15 * time.Second)
	for {
		err = forkDB.QueryRowContext(f.ctx, "SELECT LPAD(id,20,'0'),request_id FROM logs WHERE token_id=? AND type=2 ORDER BY id DESC LIMIT 1", token.ExternalID).Scan(&nativeID, &requestID)
		if err == nil {
			break
		}
		if !errors.Is(err, sql.ErrNoRows) || time.Now().After(deadline) {
			t.Fatalf("native image log: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if requestID == "" || requestID == "forged-client-price-identity" {
		t.Fatalf("untrusted request identity=%s", requestID)
	}
	source, err := newapi.NewLogHTTPAdapter(newapi.LogHTTPAdapterConfig{BaseURL: forkURL, MachineCredential: credential})
	must(t, err)
	worker, err := ingest.NewService(source, ingestmysql.New(f.db), ingest.Config{Overlap: 5 * time.Minute, PageSize: 100, HoldMaxRetry: 1, AllowFixtureImageContracts: true, Now: func() time.Time { return time.Now().Add(2 * time.Second) }})
	must(t, err)
	report, err := worker.RunOnce(f.ctx)
	must(t, err)
	if report.Inserted != 1 || report.Held != 0 {
		var reason string
		var redacted []byte
		if err := f.db.QueryRowContext(f.ctx, `SELECT reason_code,redacted_payload FROM billing_ingest_hold WHERE newapi_log_id=?`, nativeID).Scan(&reason, &redacted); err == nil {
			held, err := ingest.DecodeRedactedLogRow(redacted)
			if err == nil {
				proof, _ := json.Marshal(map[string]any{"reason": reason, "public_model": held.PublicModel, "upstream_model": held.UpstreamModel, "status": held.Status, "channel_id": held.ChannelID, "request_id": held.RequestID, "required": held.IdentityRequired, "acceptance": held.RequestPriceIdentity, "execution": held.ExecutionIdentity, "facts": held.ImageFacts})
				t.Logf("synthetic held producer proof=%s", proof)
				if held.ExecutionIdentity != nil {
					var execution []byte
					if err = f.db.QueryRowContext(f.ctx, `SELECT execution_snapshot FROM channel_mirror_operations WHERE id=?`, held.ExecutionIdentity.OperationID).Scan(&execution); err == nil {
						var snapshot billing.MirrorExecutionSnapshot
						if json.Unmarshal(execution, &snapshot) == nil && snapshot.FixedImage != nil {
							fixed := snapshot.FixedImage
							proof, _ := json.Marshal(map[string]any{"pricing_id": snapshot.Pricing.ID, "revision": snapshot.Pricing.Revision, "mapping_id": snapshot.MappingID, "mapping_version": snapshot.MappingVersion, "physical_id": fixed.ChannelID, "gate": snapshot.GateOperationID, "generation": snapshot.GateGeneration, "accepting": snapshot.Accepting, "contract_scope": fixed.Contract.Scope, "contract_from": fixed.Contract.EffectiveFrom, "contract_until": fixed.Contract.EffectiveUntil, "operation": fixed.Contract.Operation, "size": fixed.Contract.Size, "unit": fixed.Contract.Unit, "cost_ratio": fixed.CostRatio})
							t.Logf("synthetic held execution proof=%s", proof)
						}
					}
				}
			}
		}
		t.Fatalf("real producer historical V3 ingestion: %+v", report)
	}
	var storedID string
	must(t, f.db.QueryRowContext(f.ctx, `SELECT id FROM request_logs WHERE newapi_log_id=?`, nativeID).Scan(&storedID))
	stored, err := f.repo.GetAdminRequest(f.ctx, storedID)
	must(t, err)
	if repriceStream && (stored.RequestPriceSnapshot == nil || !stored.RequestPriceSnapshot.Identity.AcceptedAt.Before(streamBoundary) || stored.CreatedAt.Before(streamBoundary) || stored.RequestPriceSnapshot.Identity.PricingRevision != acceptedRevision || !stored.RequestPriceSnapshot.IsStream) {
		t.Fatalf("stream did not pin original acceptance across boundary/R2/R3: boundary=%s log=%+v", streamBoundary, stored)
	}
	if text {
		wantCost := billing.Price(3600000)
		if disabledKey {
			wantCost = 5400000
		}
		if stored.Cost != 3550000 || stored.UpstreamCost == nil || *stored.UpstreamCost != wantCost || stored.CachedPromptTokens == nil || *stored.CachedPromptTokens != 400000 || stored.RequestPriceSnapshot == nil || stored.InputPriceSnapshot == nil || *stored.InputPriceSnapshot != 1500000 || stored.OutputPriceSnapshot == nil || *stored.OutputPriceSnapshot != 2500000 {
			t.Fatalf("real text discounted units/cache/cost=%+v", stored)
		}
	} else if stored.Cost != 450000 || stored.UpstreamCost == nil || *stored.UpstreamCost != 300000 || stored.ImageCount == nil || *stored.ImageCount != 3 || stored.UnitPriceSnapshot == nil || *stored.UnitPriceSnapshot != 150000 || stored.ImageBillingSnapshot == nil || stored.ImageBillingSnapshot.Version != 3 || stored.RequestPriceSnapshot == nil {
		t.Fatalf("real image price/facts/cost snapshot=%+v", stored)
	}
	interrupted, err := billing.NewSettlement(interruptedMark{f.repo}, wallets)
	must(t, err)
	if _, _, err = interrupted.SettleUnbilled(f.ctx, 100); err == nil {
		t.Fatal("typed native request did not inject interruption after wallet debit")
	}
	settler, err := billing.NewSettlement(f.repo, wallets)
	must(t, err)
	var wg sync.WaitGroup
	errorsOut := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _, e := settler.SettleUnbilled(f.ctx, 100); errorsOut <- e }()
	}
	wg.Wait()
	close(errorsOut)
	for e := range errorsOut {
		must(t, e)
	}
	_, err = worker.RunOnce(f.ctx)
	must(t, err)
	_, _, err = settler.SettleUnbilled(f.ctx, 100)
	must(t, err)
	var count int
	var balance string
	must(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM transactions WHERE transaction_no=?", "bill:"+nativeID).Scan(&count))
	must(t, f.db.QueryRowContext(f.ctx, "SELECT CAST(balance AS CHAR) FROM wallets WHERE user_id=?", f.actor.UserID).Scan(&balance))
	wantBalance := "9.5500"
	if text {
		wantBalance = "6.4500"
	}
	if repriceStream {
		wantBalance = "46.4500"
	}
	if count != 1 || balance != wantBalance {
		t.Fatalf("wallet exactonce count=%d balance=%s", count, balance)
	}
	if repriceStream {
		t.Log("old inflight R1 stream settled once; submitting fresh normal-tier R3 request")
		body, err := json.Marshal(map[string]any{"model": f.input.Model, "messages": []map[string]string{{"role": "user", "content": "fresh R3 synthetic"}}, "max_tokens": 1000})
		must(t, err)
		req, err := http.NewRequestWithContext(f.ctx, http.MethodPost, forkURL+"/v1/chat/completions", bytes.NewReader(body))
		must(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token.RawKey)
		response, err := http.DefaultClient.Do(req)
		must(t, err)
		body, err = io.ReadAll(io.LimitReader(response.Body, 65536))
		response.Body.Close()
		must(t, err)
		if response.StatusCode != 200 || calls.Load() != 2 {
			t.Fatalf("fresh R3 request status=%d calls=%d body=%s", response.StatusCode, calls.Load(), body)
		}
		var latest string
		deadline := time.Now().Add(15 * time.Second)
		for {
			err = forkDB.QueryRowContext(f.ctx, `SELECT LPAD(id,20,'0') FROM logs WHERE token_id=? AND type=2 AND LPAD(id,20,'0')<>? ORDER BY id DESC LIMIT 1`, token.ExternalID, nativeID).Scan(&latest)
			if err == nil {
				break
			}
			if !errors.Is(err, sql.ErrNoRows) || time.Now().After(deadline) {
				t.Fatalf("fresh R3 native log: %v", err)
			}
			time.Sleep(100 * time.Millisecond)
		}
		report, err := worker.RunOnce(f.ctx)
		must(t, err)
		if report.Inserted != 1 || report.Held != 0 {
			t.Fatalf("fresh R3 ingestion: %+v", report)
		}
		var id string
		must(t, f.db.QueryRowContext(f.ctx, `SELECT id FROM request_logs WHERE newapi_log_id=?`, latest).Scan(&id))
		fresh, err := f.repo.GetAdminRequest(f.ctx, id)
		must(t, err)
		if fresh.RequestPriceSnapshot == nil || fresh.RequestPriceSnapshot.Identity.PricingRevision != acceptedRevision+2 || fresh.RequestPriceSnapshot.Identity.AcceptedAt.Before(streamBoundary) || fresh.RequestPriceSnapshot.Identity.RequestID == requestID || fresh.RequestPriceSnapshot.Tier != "normal" || fresh.RequestPriceSnapshot.IsStream || fresh.Cost != 21300000 || fresh.UpstreamCost == nil || *fresh.UpstreamCost != 5400000 {
			t.Fatalf("fresh R3 identity/normal price/cost incorrect: %+v", fresh)
		}
		var settled sync.WaitGroup
		errorsOut := make(chan error, 2)
		for i := 0; i < 2; i++ {
			settled.Add(1)
			go func() { defer settled.Done(); _, _, e := settler.SettleUnbilled(f.ctx, 100); errorsOut <- e }()
		}
		settled.Wait()
		close(errorsOut)
		for e := range errorsOut {
			must(t, e)
		}
		_, err = worker.RunOnce(f.ctx)
		must(t, err)
		_, _, err = settler.SettleUnbilled(f.ctx, 100)
		must(t, err)
		must(t, f.db.QueryRowContext(f.ctx, `SELECT COUNT(*) FROM transactions WHERE transaction_no IN (?,?)`, "bill:"+nativeID, "bill:"+latest).Scan(&count))
		must(t, f.db.QueryRowContext(f.ctx, `SELECT CAST(balance AS CHAR) FROM wallets WHERE user_id=?`, f.actor.UserID).Scan(&balance))
		if count != 2 || balance != "25.1500" {
			t.Fatalf("old R1 and new R3 charge uniqueness count=%d balance=%s", count, balance)
		}
	}
}
