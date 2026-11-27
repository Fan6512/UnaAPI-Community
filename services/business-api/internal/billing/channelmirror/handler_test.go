package channelmirror

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

type mirrorRepoStub struct {
	projection channeladmin.MirrorProjection
	confirmed  bool
}

type retryMirrorRepo struct {
	projection   channeladmin.MirrorProjection
	confirmCalls int
	synced       bool
}

func (r *retryMirrorRepo) GetMirrorProjection(context.Context, string) (channeladmin.MirrorProjection, error) {
	return r.projection, nil
}
func (r *retryMirrorRepo) ConfirmMirrorSync(_ context.Context, _ string, mappingVersion, channelVersion, channelID uint64) error {
	r.confirmCalls++
	if r.confirmCalls == 1 {
		return errors.New("isolated confirm failure")
	}
	r.synced = mappingVersion == 1 && channelVersion == 1 && channelID == 99
	return nil
}

type idempotentMirrorAdapter struct {
	channelID uint64
	created   int
	calls     int
}

func (a *idempotentMirrorAdapter) ApplyChannel(_ context.Context, command newapi.ApplyChannelCommand) (newapi.AppliedChannel, error) {
	a.calls++
	if command.MappingID != "map-1" || command.DesiredVersion != 1 {
		return newapi.AppliedChannel{}, errors.New("unexpected mirror intent")
	}
	if a.channelID == 0 {
		a.channelID = 99
		a.created++
	}
	return newapi.AppliedChannel{ChannelID: a.channelID}, nil
}

func TestApplySucceededConfirmFailedThenSameEventRetriesWithoutDuplicate(t *testing.T) {
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	channelID := "11111111111111111111111111111111"
	sealed, err := ring.Seal([]byte("isolated-secret"), channeladmin.CredentialAAD(channelID))
	if err != nil {
		t.Fatal(err)
	}
	ratio, _ := billing.ParseRatio("1.0000")
	repo := &retryMirrorRepo{projection: channeladmin.MirrorProjection{
		Mapping:  billing.ChannelMapping{ID: "map-1", ChannelID: channelID, Model: "deepseek-v4-flash-0731", UpstreamModel: "deepseek-v4-flash-0731", Weight: 1, CostRatio: ratio, Status: billing.MappingActive, DesiredVersion: 1},
		Channel:  channeladmin.Channel{ID: channelID, Name: "CMCC", Provider: "cmcc", AdapterType: "openai-compatible", BaseURL: "https://example.com", Settings: json.RawMessage(`{"group":"default"}`), Status: "active", DesiredVersion: 1},
		Envelope: channeladmin.SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext}, Serving: true,
	}}
	adapter := &idempotentMirrorAdapter{}
	at := time.Date(2026, 10, 13, 1, 0, 0, 0, time.UTC)
	payload, _ := json.Marshal(Requested{MappingID: "map-1", DesiredVersion: 1})
	store := outbox.NewMemoryStore(outbox.MemoryRecord{Event: outbox.Event{ID: "target", AggregateType: "channel_mapping", AggregateID: "map-1", EventType: EventTypeRequested, Payload: payload, CreatedAt: at}, Status: "pending", AvailableAt: at})
	dispatcher := &outbox.Dispatcher{Store: store, EventID: "target", WorkerID: "once", BatchSize: 1, Handlers: map[string]outbox.Handler{EventTypeRequested: Handler{Repository: repo, Adapter: adapter, Keyring: ring}}, Now: func() time.Time { return at }}
	if count, err := dispatcher.ProcessOnce(context.Background()); err != nil || count != 1 {
		t.Fatalf("first count=%d err=%v", count, err)
	}
	first, _ := store.Record("target")
	if first.Status != "retry" || first.Attempts != 1 || first.LastError == "" || adapter.created != 1 || repo.synced {
		t.Fatalf("first state=%s attempts=%d created=%d synced=%v", first.Status, first.Attempts, adapter.created, repo.synced)
	}
	at = first.AvailableAt
	if count, err := dispatcher.ProcessOnce(context.Background()); err != nil || count != 1 {
		t.Fatalf("retry count=%d err=%v", count, err)
	}
	final, _ := store.Record("target")
	if final.Status != "completed" || final.Attempts != 2 || adapter.created != 1 || adapter.calls != 2 || !repo.synced {
		t.Fatalf("final state=%s attempts=%d created=%d calls=%d synced=%v", final.Status, final.Attempts, adapter.created, adapter.calls, repo.synced)
	}
}

func (r *mirrorRepoStub) GetMirrorProjection(context.Context, string) (channeladmin.MirrorProjection, error) {
	return r.projection, nil
}
func (r *mirrorRepoStub) ConfirmMirrorSync(_ context.Context, _ string, mappingVersion, channelVersion, channelID uint64) error {
	r.confirmed = mappingVersion == 2 && channelVersion == 3 && channelID == 99
	return nil
}

type channelAdapterStub struct {
	called  bool
	command newapi.ApplyChannelCommand
}

func (a *channelAdapterStub) ApplyChannel(_ context.Context, command newapi.ApplyChannelCommand) (newapi.AppliedChannel, error) {
	a.called = true
	a.command = command
	return newapi.AppliedChannel{ChannelID: 99}, nil
}

func TestHandlerDecryptsCredentialOnlyForCurrentEvent(t *testing.T) {
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	channelID := "11111111111111111111111111111111"
	sealed, err := ring.Seal([]byte("upstream-secret"), channeladmin.CredentialAAD(channelID))
	if err != nil {
		t.Fatal(err)
	}
	ratio, _ := billing.ParseRatio("1.0000")
	repo := &mirrorRepoStub{projection: channeladmin.MirrorProjection{Mapping: billing.ChannelMapping{ID: "map-1", ChannelID: channelID, Model: "deepseek-v3", UpstreamModel: "DeepSeek-V3.1", Priority: 10, Weight: 2, CostRatio: ratio, Status: billing.MappingActive, DesiredVersion: 2}, Channel: channeladmin.Channel{ID: channelID, Name: "CMCC", Provider: "cmcc", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), Status: "active", DesiredVersion: 3}, Envelope: channeladmin.SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext}, Serving: true}}
	adapter := &channelAdapterStub{}
	handler := Handler{Repository: repo, Adapter: adapter, Keyring: ring}
	payload, _ := json.Marshal(Requested{MappingID: "map-1", DesiredVersion: 2})
	event := outbox.Event{AggregateType: "channel_mapping", AggregateID: "map-1", EventType: EventTypeRequested, Payload: payload}
	if err := handler.Handle(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if !adapter.called || adapter.command.Credential != "upstream-secret" || adapter.command.ChannelDesiredVersion != 3 || !repo.confirmed {
		t.Fatalf("unexpected mirror application: %+v confirmed=%v", adapter.command, repo.confirmed)
	}
	adapter.called = false
	repo.projection.Mapping.DesiredVersion = 3
	if err := handler.Handle(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if adapter.called {
		t.Fatal("stale event reached adapter")
	}
}

func TestHandlerDisablesMirrorWhenModelIsNotServing(t *testing.T) {
	ring, _ := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	channelID := "11111111111111111111111111111111"
	sealed, _ := ring.Seal([]byte("secret"), channeladmin.CredentialAAD(channelID))
	ratio, _ := billing.ParseRatio("1.0000")
	repo := &mirrorRepoStub{projection: channeladmin.MirrorProjection{Mapping: billing.ChannelMapping{ID: "map-1", ChannelID: channelID, Model: "deepseek-v3", UpstreamModel: "DeepSeek-V3.1", Weight: 1, CostRatio: ratio, Status: billing.MappingActive, DesiredVersion: 2}, Channel: channeladmin.Channel{ID: channelID, Status: "active", DesiredVersion: 3}, Envelope: channeladmin.SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext}, Serving: false}}
	adapter := &channelAdapterStub{}
	payload, _ := json.Marshal(Requested{MappingID: "map-1", DesiredVersion: 2})
	if err := (Handler{Repository: repo, Adapter: adapter, Keyring: ring}).Handle(context.Background(), outbox.Event{AggregateType: "channel_mapping", AggregateID: "map-1", EventType: EventTypeRequested, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	if adapter.command.Enabled {
		t.Fatal("serving=false must disable the mirrored channel")
	}
}

// 单测 stub 只验证 Handler 编排；持久化与确认身份由真实 MySQL/Fork 专项验证。
func (r *mirrorRepoStub) PrepareMirrorOperation(_ context.Context, _ string, v uint64, k secretbox.Keyring) (Operation, error) {
	if v != r.projection.Mapping.DesiredVersion {
		return Operation{Complete: true}, nil
	}
	c, e := BuildCommand(r.projection, k)
	return Operation{ID: "unit", Command: c}, e
}
func (r *mirrorRepoStub) ConfirmMirrorOperation(c context.Context, o Operation, id uint64) error {
	return r.ConfirmMirrorSync(c, o.Command.MappingID, o.Command.DesiredVersion, o.Command.ChannelDesiredVersion, id)
}
func (r *retryMirrorRepo) PrepareMirrorOperation(_ context.Context, _ string, v uint64, k secretbox.Keyring) (Operation, error) {
	c, e := BuildCommand(r.projection, k)
	return Operation{ID: "unit", Command: c}, e
}
func (r *retryMirrorRepo) ConfirmMirrorOperation(c context.Context, o Operation, id uint64) error {
	return r.ConfirmMirrorSync(c, o.Command.MappingID, o.Command.DesiredVersion, o.Command.ChannelDesiredVersion, id)
}
