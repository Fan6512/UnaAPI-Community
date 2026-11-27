package provision

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/delivery"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"golang.org/x/crypto/bcrypt"
)

var workerTestRawKey = "sk-una-" + strings.Repeat("A", 48)

type fakeRepository struct {
	key                 apikey.APIKey
	provisionStatus     string
	activation          *apikey.Activation
	savedExternalID     string
	recoveryExpiredID   string
	deliveryExpiredCode string
	revoked             bool
	calls               *[]string
}

func (r *fakeRepository) addCall(value string) {
	if r.calls != nil {
		*r.calls = append(*r.calls, value)
	}
}

func (r *fakeRepository) GetByID(context.Context, string) (apikey.APIKey, error) { return r.key, nil }
func (r *fakeRepository) GetProvisionOutboxStatus(context.Context, string) (string, error) {
	return r.provisionStatus, nil
}
func (r *fakeRepository) MarkDeliveryReadyAndActive(_ context.Context, activation apikey.Activation) error {
	r.activation = &activation
	r.key.Status = apikey.StatusActive
	r.key.DeliveryStatus = apikey.DeliveryReady
	r.key.DeliveryExpiresAt = &activation.DeliveryExpiresAt
	r.key.KeyHashSecure = activation.KeyHashSecure
	r.key.KeyHashLookup = activation.KeyHashLookup
	r.key.HMACVersion = activation.HMACVersion
	r.key.NewAPITokenID = activation.NewAPITokenID
	return nil
}
func (r *fakeRepository) SaveExternalIDForRevocation(_ context.Context, _, _, externalID string, _ time.Time) error {
	r.savedExternalID = externalID
	r.key.NewAPITokenID = externalID
	return nil
}
func (r *fakeRepository) MarkRecoveryExpiredWithOutbox(_ context.Context, _, _, externalID string, _ apikey.OutboxEvent, _ time.Time) error {
	r.recoveryExpiredID = externalID
	r.key.Status = apikey.StatusRevocationPending
	r.key.DeliveryStatus = apikey.DeliveryExpired
	return nil
}
func (r *fakeRepository) MarkDeliveryExpired(_ context.Context, _, _, code string, _ time.Time) error {
	r.deliveryExpiredCode = code
	r.key.DeliveryStatus = apikey.DeliveryExpired
	return nil
}
func (r *fakeRepository) MarkRevoked(context.Context, string, time.Time) error {
	r.addCall("db-revoked")
	r.revoked = true
	r.key.Status = apikey.StatusRevoked
	return nil
}

type fakeAdapter struct {
	createToken    newapi.Token
	createErr      error
	recoverToken   newapi.Token
	recoverErr     error
	disableErr     error
	createCommand  newapi.CreateTokenCommand
	recoverCommand newapi.CreateTokenCommand
	creates        int
	recovers       int
	disables       int
	calls          *[]string
}

func (a *fakeAdapter) CreateToken(_ context.Context, command newapi.CreateTokenCommand) (newapi.Token, error) {
	a.creates++
	a.createCommand = command
	return a.createToken, a.createErr
}
func (a *fakeAdapter) RecoverToken(_ context.Context, command newapi.CreateTokenCommand) (newapi.Token, error) {
	a.recovers++
	a.recoverCommand = command
	return a.recoverToken, a.recoverErr
}
func (a *fakeAdapter) DisableToken(context.Context, string) error {
	a.disables++
	if a.calls != nil {
		*a.calls = append(*a.calls, "disable")
	}
	return a.disableErr
}

type fakeDelivery struct {
	putOrReplay  delivery.PutCommand
	putStrict    delivery.PutCommand
	actualExpiry time.Time
}

func (d *fakeDelivery) PutOrReplay(_ context.Context, command delivery.PutCommand) (time.Time, error) {
	d.putOrReplay = command
	if !d.actualExpiry.IsZero() {
		return d.actualExpiry, nil
	}
	return command.ExpiresAt, nil
}
func (d *fakeDelivery) PutIfAbsent(_ context.Context, command delivery.PutCommand) error {
	d.putStrict = command
	return nil
}

type fakeGateway struct {
	putErr  error
	puts    int
	revokes int
	calls   *[]string
}

func (g *fakeGateway) Put(context.Context, string, string, apikey.LookupEntry) error {
	g.puts++
	return g.putErr
}
func (g *fakeGateway) Revoke(context.Context, string, string, apikey.LookupEntry) error {
	g.revokes++
	if g.calls != nil {
		*g.calls = append(*g.calls, "tombstone")
	}
	return nil
}

func workerTestKey(now time.Time, status apikey.Status) apikey.APIKey {
	return apikey.APIKey{
		ID: "11111111111111111111111111111111", UserID: "22222222222222222222222222222222",
		Name: "default", ProvisionOperationID: "33333333333333333333333333333333",
		Status: status, DeliveryStatus: apikey.DeliveryNotReady, CreatedAt: now, UpdatedAt: now,
	}
}

func newTestHandler(t *testing.T, now time.Time, repository *fakeRepository, adapter *fakeAdapter, deliveryStore *fakeDelivery, gateway *fakeGateway) *Handler {
	t.Helper()
	handler, err := NewHandler(Config{
		Repository: repository, NewAPI: adapter, Delivery: deliveryStore, Gateway: gateway,
		HMACSecret: []byte("0123456789abcdef0123456789abcdef"), HMACVersion: "v1",
		BcryptCost: bcrypt.MinCost, DeliveryTTL: 15 * time.Minute, TokenQuota: 123, Now: func() time.Time { return now },
		NewEventID: func() (string, error) { return "44444444444444444444444444444444", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func provisionEventForTest(t *testing.T, key apikey.APIKey, eventType string) outbox.Event {
	t.Helper()
	payload, err := json.Marshal(provisionPayload{ContractVersion: apikey.ProvisionContractVersion, APIKeyID: key.ID, OperationID: key.ProvisionOperationID})
	if err != nil {
		t.Fatal(err)
	}
	return outbox.Event{ID: "event-1", AggregateType: "api_key", AggregateID: key.ID, EventType: eventType, Payload: payload}
}

func revokeEventForTest(t *testing.T, key apikey.APIKey) outbox.Event {
	t.Helper()
	payload, err := json.Marshal(revokePayload{ContractVersion: apikey.RevokeContractVersion, APIKeyID: key.ID})
	if err != nil {
		t.Fatal(err)
	}
	return outbox.Event{ID: "event-2", AggregateType: "api_key", AggregateID: key.ID, EventType: apikey.EventRevokeRequested, Payload: payload}
}

func TestProvisionCreatesOnlyForPendingAndUsesDeliveryActualExpiry(t *testing.T) {
	now := time.Date(2026, 7, 14, 10, 0, 0, 123456789, time.UTC)
	key := workerTestKey(now, apikey.StatusPending)
	repository := &fakeRepository{key: key}
	adapter := &fakeAdapter{createToken: newapi.Token{ExternalID: "42", RawKey: workerTestRawKey}}
	deliveryStore := &fakeDelivery{actualExpiry: now.Truncate(time.Second).Add(12 * time.Minute)}
	gateway := &fakeGateway{}
	handler := newTestHandler(t, now, repository, adapter, deliveryStore, gateway)

	if err := handler.Handle(context.Background(), provisionEventForTest(t, key, apikey.EventProvisionRequested)); err != nil {
		t.Fatal(err)
	}
	if adapter.creates != 1 || adapter.recovers != 0 || repository.activation == nil || gateway.puts != 1 {
		t.Fatalf("creates=%d recovers=%d activation=%+v puts=%d", adapter.creates, adapter.recovers, repository.activation, gateway.puts)
	}
	if adapter.createCommand.Quota != 123 {
		t.Fatalf("protective quota=%d", adapter.createCommand.Quota)
	}
	wantPutExpiry := now.Truncate(time.Second).Add(15 * time.Minute)
	if !deliveryStore.putOrReplay.ExpiresAt.Equal(wantPutExpiry) {
		t.Fatalf("put expiry=%s, want second-precision expiry=%s", deliveryStore.putOrReplay.ExpiresAt, wantPutExpiry)
	}
	if !repository.activation.DeliveryExpiresAt.Equal(deliveryStore.actualExpiry) {
		t.Fatalf("activation expiry=%s, want envelope expiry=%s", repository.activation.DeliveryExpiresAt, deliveryStore.actualExpiry)
	}
}

func TestNewAPITokenNameTruncatesByRune(t *testing.T) {
	name := strings.Repeat("密", 51)
	if got := newAPITokenName(name); len([]rune(got)) != 50 {
		t.Fatalf("truncated rune count=%d", len([]rune(got)))
	}
}

func TestCanceledProvisionUsesRecoverOnlyAndNeverCreates(t *testing.T) {
	now := time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC)
	key := workerTestKey(now, apikey.StatusRevocationPending)
	repository := &fakeRepository{key: key}
	adapter := &fakeAdapter{recoverErr: newapi.ErrNotFound}
	handler := newTestHandler(t, now, repository, adapter, &fakeDelivery{}, &fakeGateway{})

	if err := handler.Handle(context.Background(), provisionEventForTest(t, key, apikey.EventProvisionRequested)); err != nil {
		t.Fatal(err)
	}
	if adapter.creates != 0 || adapter.recovers != 1 || repository.activation != nil {
		t.Fatalf("creates=%d recovers=%d activation=%+v", adapter.creates, adapter.recovers, repository.activation)
	}
}

func TestProvisionRecoveryExpiredTransitionsToRevoke(t *testing.T) {
	now := time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC)
	key := workerTestKey(now, apikey.StatusPending)
	repository := &fakeRepository{key: key}
	adapter := &fakeAdapter{createErr: &newapi.RecoveryExpiredError{ExternalID: "42"}}
	handler := newTestHandler(t, now, repository, adapter, &fakeDelivery{}, &fakeGateway{})

	if err := handler.Handle(context.Background(), provisionEventForTest(t, key, apikey.EventProvisionRequested)); err != nil {
		t.Fatal(err)
	}
	if repository.recoveryExpiredID != "42" || repository.key.Status != apikey.StatusRevocationPending {
		t.Fatalf("expired transition id=%q status=%s", repository.recoveryExpiredID, repository.key.Status)
	}
}

func TestRecoveryUsesRecoverOnlyAndOriginalDatabaseExpiry(t *testing.T) {
	now := time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC)
	key := workerTestKey(now, apikey.StatusActive)
	key.DeliveryStatus = apikey.DeliveryReady
	expiresAt := now.Add(7 * time.Minute)
	key.DeliveryExpiresAt = &expiresAt
	key.NewAPITokenID = "42"
	key.HMACVersion = "v1"
	key.KeyHashLookup = apikey.LookupHash([]byte("0123456789abcdef0123456789abcdef"), workerTestRawKey)
	secureHash, err := bcrypt.GenerateFromPassword([]byte(workerTestRawKey), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	key.KeyHashSecure = string(secureHash)
	repository := &fakeRepository{key: key}
	adapter := &fakeAdapter{recoverToken: newapi.Token{ExternalID: "42", RawKey: workerTestRawKey}}
	deliveryStore := &fakeDelivery{}
	handler := newTestHandler(t, now, repository, adapter, deliveryStore, &fakeGateway{})

	if err := handler.Handle(context.Background(), provisionEventForTest(t, key, apikey.EventRecoveryRequested)); err != nil {
		t.Fatal(err)
	}
	if adapter.creates != 0 || adapter.recovers != 1 || !deliveryStore.putStrict.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("creates=%d recovers=%d expiry=%s", adapter.creates, adapter.recovers, deliveryStore.putStrict.ExpiresAt)
	}
}

func TestRevokeWaitsForProvisionThenOrdersTombstoneDisableAndDatabase(t *testing.T) {
	now := time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC)
	key := workerTestKey(now, apikey.StatusRevocationPending)
	key.NewAPITokenID = "42"
	key.HMACVersion = "v1"
	key.KeyHashLookup = "lookup"
	repository := &fakeRepository{key: key, provisionStatus: "processing"}
	adapter := &fakeAdapter{}
	handler := newTestHandler(t, now, repository, adapter, &fakeDelivery{}, &fakeGateway{})

	err := handler.Handle(context.Background(), revokeEventForTest(t, key))
	if !errors.Is(err, ErrProvisionInFlight) || adapter.disables != 0 || repository.revoked {
		t.Fatalf("in-flight err=%v disables=%d revoked=%v", err, adapter.disables, repository.revoked)
	}

	calls := []string{}
	repository.provisionStatus = "completed"
	repository.calls = &calls
	adapter.calls = &calls
	gateway := &fakeGateway{calls: &calls}
	handler = newTestHandler(t, now, repository, adapter, &fakeDelivery{}, gateway)
	if err := handler.Handle(context.Background(), revokeEventForTest(t, key)); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, ",") != "tombstone,disable,db-revoked" {
		t.Fatalf("call order=%v", calls)
	}
}

func TestDeadLetterRevokeUsesRecoverOnlyBeforeDeclaringNoRemoteToken(t *testing.T) {
	now := time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC)
	key := workerTestKey(now, apikey.StatusRevocationPending)
	repository := &fakeRepository{key: key, provisionStatus: "dead_letter"}
	adapter := &fakeAdapter{recoverErr: newapi.ErrNotFound}
	handler := newTestHandler(t, now, repository, adapter, &fakeDelivery{}, &fakeGateway{})

	if err := handler.Handle(context.Background(), revokeEventForTest(t, key)); err != nil {
		t.Fatal(err)
	}
	if adapter.creates != 0 || adapter.recovers != 1 || adapter.disables != 0 || !repository.revoked {
		t.Fatalf("creates=%d recovers=%d disables=%d revoked=%v", adapter.creates, adapter.recovers, adapter.disables, repository.revoked)
	}
}
