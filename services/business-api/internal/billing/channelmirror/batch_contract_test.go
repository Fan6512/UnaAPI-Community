package channelmirror

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

type batchMirrorRepository struct {
	mirrorRepoStub
	remoteID uint64
}

func (r *batchMirrorRepository) ConfirmMirrorOperation(_ context.Context, op Operation, remoteID uint64) error {
	p := r.projection
	if op.Command.MappingID != p.Mapping.ID || op.Command.DesiredVersion != p.Mapping.DesiredVersion || op.Command.ChannelDesiredVersion != p.Channel.DesiredVersion || remoteID != r.remoteID {
		return errors.New("unexpected batch mirror confirmation")
	}
	r.confirmed = true
	return nil
}

type batchMirrorCapture struct {
	account int
	calls   int
}

func (a *batchMirrorCapture) ApplyChannel(_ context.Context, cmd newapi.ApplyChannelCommand) (newapi.AppliedChannel, error) {
	if cmd.Credential != fmt.Sprintf("synthetic-account-%d", a.account) || cmd.UpstreamModel != fmt.Sprintf("upstream-%d", a.account) {
		return newapi.AppliedChannel{}, errors.New("cross-account mirror command")
	}
	a.calls++
	return newapi.AppliedChannel{ChannelID: uint64(a.account + 100)}, nil
}

// Existing SQL/fork persistence has separate acceptance; this exercises new batch bindings through the real dispatcher/command builder.
func TestBatchAccountsReachExistingOutboxMirrorWithoutCredentialMixing(t *testing.T) {
	ctx := context.Background()
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{3}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	repo := channeladmin.NewMemory()
	service, err := channeladmin.NewService(repo, ring, channeladmin.ConnectionTester{Policy: channeladmin.TargetPolicy{AllowedHosts: []string{"api.example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	actor := channeladmin.Actor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	request := channeladmin.BatchChannelRequest{Reason: "synthetic batch mirror"}
	for i := 0; i < 2; i++ {
		request.Items = append(request.Items, channeladmin.BatchChannelItem{ItemID: fmt.Sprintf("account-%d", i), Credential: fmt.Sprintf("synthetic-account-%d", i), Channel: channeladmin.ChannelInput{Name: fmt.Sprintf("Account %d", i), Provider: "synthetic", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", DefaultWeight: 1, DefaultPriority: 10, Status: "active", Settings: json.RawMessage(`{"group":"default"}`)}})
	}
	preview, err := service.PreviewBatchChannels(actor, request, "batch-mirror-accounts")
	if err != nil {
		t.Fatal(err)
	}
	request.PreviewHash = preview.PreviewHash
	accounts, err := service.ApplyBatchChannels(ctx, actor, request, "batch-mirror-accounts")
	if err != nil {
		t.Fatal(err)
	}
	mappings := channeladmin.BatchMappingRequest{Reason: "synthetic per-account models"}
	for i, account := range accounts {
		if account.Channel == nil {
			t.Fatal("account not created")
		}
		mappings.Items = append(mappings.Items, channeladmin.BatchMappingItem{ItemID: fmt.Sprintf("model-%d", i), ChannelID: account.Channel.ID, Mapping: channeladmin.MappingInput{Model: fmt.Sprintf("model-%d", i), UpstreamModel: fmt.Sprintf("upstream-%d", i), Weight: 1, Priority: 10, CostRatio: "1", Status: "active"}})
	}
	mp, err := service.PreviewBatchMappings(ctx, actor, mappings, "batch-mirror-mappings")
	if err != nil {
		t.Fatal(err)
	}
	mappings.PreviewHash = mp.PreviewHash
	result, err := service.ApplyBatchMappings(ctx, actor, mappings, "batch-mirror-mappings")
	if err != nil {
		t.Fatal(err)
	}
	ratio, _ := billing.ParseRatio("1")
	at := time.Now().UTC()
	for i, item := range result {
		if item.Mapping == nil || item.Mapping.Outbox.Status != "pending" {
			t.Fatal("mapping command not pending")
		}
		account := accounts[i].Channel
		envelope, _, err := repo.GetCredentialEnvelope(ctx, account.ID)
		if err != nil {
			t.Fatal(err)
		}
		projection := channeladmin.MirrorProjection{Channel: *account, Envelope: envelope, Serving: true, Mapping: billing.ChannelMapping{ID: item.Mapping.ID, ChannelID: account.ID, Model: item.Mapping.Model, UpstreamModel: item.Mapping.UpstreamModel, Priority: 10, Weight: 1, CostRatio: ratio, Status: billing.MappingActive, DesiredVersion: item.Mapping.DesiredVersion}}
		mirror := &batchMirrorRepository{mirrorRepoStub: mirrorRepoStub{projection: projection}, remoteID: uint64(i + 100)}
		adapter := &batchMirrorCapture{account: i}
		payload, _ := json.Marshal(Requested{MappingID: item.Mapping.ID, DesiredVersion: item.Mapping.DesiredVersion})
		event := outbox.Event{ID: fmt.Sprintf("event-%d", i), AggregateType: "channel_mapping", AggregateID: item.Mapping.ID, EventType: EventTypeRequested, Payload: payload, CreatedAt: at}
		if bytes.Contains(payload, []byte("synthetic-account")) {
			t.Fatal("outbox leaked credential")
		}
		store := outbox.NewMemoryStore(outbox.MemoryRecord{Event: event, Status: "pending", AvailableAt: at})
		worker := outbox.Dispatcher{Store: store, WorkerID: "synthetic-batch", BatchSize: 1, Handlers: map[string]outbox.Handler{EventTypeRequested: Handler{Repository: mirror, Adapter: adapter, Keyring: ring}}, Now: func() time.Time { return at }}
		if n, err := worker.ProcessOnce(ctx); err != nil || n != 1 {
			t.Fatal("mirror dispatch failed", err)
		}
		record, _ := store.Record(event.ID)
		if record.Status != "completed" || !mirror.confirmed || adapter.calls != 1 {
			t.Fatal("mirror not confirmed")
		}
		if n, err := worker.ProcessOnce(ctx); err != nil || n != 0 || adapter.calls != 1 {
			t.Fatal("completed outbox replayed")
		}
	}
}
