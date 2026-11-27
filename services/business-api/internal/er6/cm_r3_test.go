package er6

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

// Only admission enumeration is fake; mirror HTTP uses the fixed real fork.
type cmAdmission struct{}

func (v cmAdmission) ValidateUpstreamModelConfiguration(ctx context.Context, channel, upstream string) (string, error) {
	return v.VerifyUpstreamModel(ctx, channel, upstream)
}

func (cmAdmission) VerifyUpstreamModel(context.Context, string, string) (string, error) {
	return "CM", nil
}

func TestCMR3OrdinaryReplayBoundary(t *testing.T) {
	guard(t)
	name, db, path, s := fresh(t, "cmr3_worker")
	repo, _ := cmFixture(t, db, s)
	base := rc1Fork(t, s.Machine)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	cmMapping(t, db, repo, id(), "cm-b")
	child(t, os.Args[0], name, path, "kill", channelmirror.EventTypeRequested, a.ID, base)
	assertState(t, db, a.ID, "processing", "1")
	cmRunOrdinaryUntilDeadLetter(t, name, db, base, s, a.ID)
	noMoney(t, db)
	t.Log("BLOCKED exact current ordinary Worker: real fork/local confirmation then Dispatcher SIGKILL before Complete; actual compiled ordinary process reclaims and retries to conflict dead-letter. R3 sub-contract fixes do not repair historical request identity.")
}

func TestCMR3ServingAndHistoricalReplay(t *testing.T) {
	guard(t)
	name, db, path, s := fresh(t, "cmr3_serving")
	repo, ring := cmFixture(t, db, s)
	base := rc1Fork(t, s.Machine)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	b := cmMapping(t, db, repo, id(), "cm-b")
	h := channelmirror.Handler{Repository: repo, Adapter: cmAdapter(t, base, s), Keyring: ring}
	must(t, h.Handle(ctx, a))
	p, err := repo.GetMirrorProjection(ctx, b.AggregateID)
	must(t, err)
	if p.Mapping.NewAPIChannelID != nil || p.Mapping.SyncedVersion != nil || p.SharedChannelID == nil {
		t.Fatal("shared identity must not become this Mapping's confirmation")
	}
	child(t, os.Args[0], name, path, "dispatch", channelmirror.EventTypeRequested, b.ID, base)
	assertState(t, db, b.ID, "completed", "1")
	if scalar(t, db, `SELECT COUNT(DISTINCT newapi_channel_id) FROM channel_mappings WHERE channel_id=?`, channelID) != "1" {
		t.Fatal("confirmed shared identity did not converge")
	}
	service, err := billing.NewAdminPricingService(repo, cmAdmission{})
	must(t, err)
	actor := billing.PricingActor{UserID: user, Role: "admin", Assurance: "step_up"}
	set := func(enabled bool, revision uint64, key string, version string) {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			_, e := service.SetServing(ctx, actor, "cm-a", revision, enabled, "R3 synthetic", key)
			done <- e
		}()
		until(t, "real serving Outbox commit", func() bool {
			return scalar(t, db, `SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=? AND status='pending' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.desired_version'))=? AND JSON_EXTRACT(payload,'$.receipt_id') IS NOT NULL`, a.AggregateID, version) == "1"
		})
		if version != "2" || revision == 1 {
			if scalar(t, db, `SELECT COUNT(*) FROM upstream_channels WHERE id=? AND synced_version IS NULL`, channelID) != "1" {
				t.Fatal("new Serving intent retained a stale Channel rollup")
			}
		}
		event := scalar(t, db, `SELECT id FROM outbox_events WHERE aggregate_id=? AND status='pending' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.desired_version'))=? AND JSON_EXTRACT(payload,'$.receipt_id') IS NOT NULL`, a.AggregateID, version)
		child(t, os.Args[0], name, path, "dispatch", channelmirror.EventTypeRequested, event, base)
		assertState(t, db, event, "completed", "1")
		must(t, <-done)
	}
	key := id()
	set(false, 1, key, "2")
	count := scalar(t, db, `SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=?`, a.AggregateID)
	_, err = service.SetServing(ctx, actor, "cm-a", 1, false, "R3 synthetic", key)
	must(t, err)
	if scalar(t, db, `SELECT desired_version FROM channel_mappings WHERE id=?`, a.AggregateID) != "2" || scalar(t, db, `SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=?`, a.AggregateID) != count {
		t.Fatal("receipt replay changed version or queued duplicate")
	}
	set(false, 2, id(), "2") // Same status, new receipt: same semantic version.
	set(true, 3, id(), "3")
	// Historical V1 event is completed by the real Dispatcher as superseded.
	child(t, os.Args[0], name, path, "dispatch", channelmirror.EventTypeRequested, a.ID, base)
	assertState(t, db, a.ID, "completed", "1")
	_, err = service.RetryServing(ctx, actor, "cm-a", false, key, "R3 receipt retry")
	if err != nil {
		t.Fatalf("historical receipt retry: %T: %v", err, err)
	}
	if scalar(t, db, `SELECT desired_version FROM channel_mappings WHERE id=?`, a.AggregateID) != "3" || scalar(t, db, `SELECT serving FROM model_pricing WHERE model='cm-a'`) != "1" {
		t.Fatal("historical retry altered current Serving intent")
	}
	command := cmCommand(t, repo, a.AggregateID, s)
	wrong := uint64(999999)
	command.ChannelID = &wrong
	if _, err = cmAdapter(t, base, s).ApplyChannel(ctx, command); !errors.Is(err, newapi.ErrConflict) {
		t.Fatal("same-version wrong ID must still be rejected")
	}
	noMoney(t, db)
	t.Log("PASS Serving off/on V1->V2->V3, receipt replay/no-op do not bump; real fork and Dispatcher confirm, sibling ID is distinct from own confirmation, historical V1 is superseded. BLOCKED unchanged: general confirmed replay and bootstrap response-loss identity.")
}

func TestCMR3ServingAtomicRollback(t *testing.T) {
	guard(t)
	for _, table := range []string{"outbox_events", "audit_logs"} {
		t.Run(table, func(t *testing.T) {
			_, db, _, s := fresh(t, "cmr3_rollback")
			repo, _ := cmFixture(t, db, s)
			a := cmMapping(t, db, repo, mappingID, "cm-a")
			count := scalar(t, db, `SELECT COUNT(*) FROM admin_command_receipts`)
			runSQL(t, db, "CREATE TRIGGER r3_reject BEFORE INSERT ON "+table+" FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='R3 synthetic insertion failure'")
			service, err := billing.NewAdminPricingService(repo)
			must(t, err)
			_, err = service.SetServing(ctx, billing.PricingActor{UserID: user, Role: "admin", Assurance: "step_up"}, "cm-a", 1, false, "R3 atomic", id())
			if err == nil || scalar(t, db, `SELECT desired_version FROM channel_mappings WHERE id=?`, a.AggregateID) != "1" || scalar(t, db, `SELECT revision FROM model_pricing WHERE model='cm-a' AND serving=TRUE`) != "1" || scalar(t, db, `SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=?`, a.AggregateID) != "1" || scalar(t, db, `SELECT COUNT(*) FROM admin_command_receipts`) != count {
				t.Fatal("failed atomic write left version, status, receipt or event changes")
			}
			noMoney(t, db)
		})
	}
}

func TestCMR3ServingMembershipBarrier(t *testing.T) {
	guard(t)
	name, db, _, s := fresh(t, "cmr3_members")
	repo, _ := cmFixture(t, db, s)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	locked, release := make(chan struct{}), make(chan struct{})
	c, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	hooked := cmHookDB(t, name, "FROM model_pricing WHERE model=? LIMIT 1 FOR UPDATE", func(c context.Context) error {
		close(locked)
		select {
		case <-release:
			return nil
		case <-c.Done():
			return c.Err()
		}
	})
	service, err := billing.NewAdminPricingService(billingmysql.New(hooked))
	must(t, err)
	servingDone := make(chan error, 1)
	go func() {
		_, e := service.SetServing(c, billing.PricingActor{UserID: user, Role: "admin", Assurance: "step_up"}, "cm-a", 1, false, "R3 membership", id())
		servingDone <- e
	}()
	select {
	case <-locked:
	case <-c.Done():
		t.Fatal("Serving model lock missing")
	}
	old, err := repo.GetMappingByID(c, a.AggregateID)
	must(t, err)
	created := old
	created.ID, created.ChannelName = id(), "legacy-second"
	createDone, updateDone := make(chan error, 1), make(chan error, 1)
	go func() { _, e := repo.CreateMapping(c, created); createDone <- e }()
	go func() { _, e := repo.UpdateMappingDesired(c, old); updateDone <- e }()
	until(t, "legacy writers wait on actual Serving model lock", func() bool {
		return scalar(t, db, `SELECT COUNT(*) >= 2 FROM performance_schema.data_lock_waits w JOIN performance_schema.data_locks l ON w.REQUESTING_ENGINE_LOCK_ID=l.ENGINE_LOCK_ID WHERE l.OBJECT_SCHEMA=? AND l.OBJECT_NAME='model_pricing'`, name) == "1"
	})
	close(release)
	var convergence *billing.ServingConvergenceError
	if servingErr := <-servingDone; !errors.As(servingErr, &convergence) {
		t.Fatalf("Serving must preserve pending convergence: %T: %v", servingErr, servingErr)
	}
	must(t, <-createDone)
	if !errors.Is(<-updateDone, billing.ErrVersionConflict) {
		t.Fatal("legacy stale update must lose to Serving version bump")
	}
	if scalar(t, db, `SELECT desired_version FROM channel_mappings WHERE id=?`, a.AggregateID) != "2" {
		t.Fatal("Serving did not retain intent version")
	}
	noMoney(t, db)
	t.Log("PASS real Serving holds model X: legacy create/update wait; create continues after new Serving, stale update conflicts; no reverse model/channel acquisition.")
}

func TestCMR3ConsistentProjection(t *testing.T) {
	guard(t)
	name, db, _, s := fresh(t, "cmr3_read")
	repo, ring := cmFixture(t, db, s)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	sealed, err := ring.Seal([]byte(id()), channeladmin.CredentialAAD(channelID))
	must(t, err)
	envelope := channeladmin.SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext}
	hooked := cmHookDB(t, name, "FROM channel_mappings WHERE id=?", func(c context.Context) error {
		_, e := repo.ApplyChannelMutation(c, channeladmin.ChannelMutation{Kind: "credential", Channel: channeladmin.Channel{ID: channelID}, Envelope: &envelope, Credential: &channeladmin.CredentialMetadata{SecretKEKVersion: "v1", SecretFingerprint: strings.Repeat("b", 64)}, ExpectedCredentialVersion: 1, Actor: channeladmin.Actor{UserID: user, Role: "admin"}, Reason: "R3 snapshot", IdempotencyKey: id(), RequestHash: strings.Repeat("b", 64), At: time.Now().UTC()})
		return e
	})
	p, err := billingmysql.New(hooked).GetMirrorProjection(ctx, a.AggregateID)
	must(t, err)
	if p.Mapping.DesiredVersion != 1 || p.Channel.DesiredVersion != 1 || p.Channel.Credential.Version != 1 || scalar(t, db, `SELECT desired_version FROM channel_mappings WHERE id=?`, a.AggregateID) != "2" {
		t.Fatal("projection mixed snapshots")
	}
	plaintext, err := ring.Open(secretbox.Sealed{KEKVersion: p.Envelope.KEKVersion, Nonce: p.Envelope.Nonce, Ciphertext: p.Envelope.Ciphertext}, channeladmin.CredentialAAD(channelID))
	must(t, err)
	credentialMatches := string(plaintext) == s.Channel
	clear(plaintext)
	if !credentialMatches {
		t.Fatal("projection returned a newer credential envelope")
	}
	if !errors.Is(repo.ConfirmMirrorSync(ctx, a.AggregateID, 1, 1, 99), billing.ErrVersionConflict) || scalar(t, db, `SELECT COUNT(*) FROM channel_mappings WHERE id=? AND synced_version IS NULL`, a.AggregateID) != "1" {
		t.Fatal("post-HTTP stale intent must not be confirmed")
	}
	noMoney(t, db)
	t.Log("PASS deterministic credential mutation commits during read; repeatable-read retains complete V1, current SQL is V2 and stale confirmation rejects without writes. Snapshot does not serialize external HTTP.")
}

func TestCMR3AdmissionParentRevalidation(t *testing.T) {
	guard(t)
	name, db, _, s := fresh(t, "cmr3_admission")
	repo, _ := cmFixture(t, db, s)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	other := id()
	runSQL(t, db, `INSERT INTO upstream_channels(id,name,provider,adapter_type,base_url,settings) VALUES(?,'cm-other','fake','openai-compatible','http://127.0.0.1','{}')`, other)
	m, err := repo.GetMappingByID(ctx, a.AggregateID)
	must(t, err)
	second := m
	second.ID, second.ChannelID, second.ChannelName = id(), other, "cm-other"
	_, err = repo.CreateMapping(ctx, second)
	must(t, err)
	runSQL(t, db, `UPDATE model_pricing SET v1_status='candidate' WHERE model='cm-a'`)
	p, err := repo.GetAdminPricing(ctx, "cm-a")
	must(t, err)
	p.Pricing.V1Status = billing.V1Enabled
	hooked := cmHookDB(t, name, "SELECT id,channel_id FROM channel_mappings WHERE model=? AND channel_name=? LIMIT 1", func(c context.Context) error {
		for _, pair := range [][2]string{{channelID, "cm-renamed"}, {other, "cm-boundary"}} {
			ch, e := repo.GetChannel(c, pair[0])
			if e != nil {
				return e
			}
			ch.Name = pair[1]
			_, e = repo.ApplyChannelMutation(c, channeladmin.ChannelMutation{Kind: "update", Channel: ch, ExpectedVersion: ch.DesiredVersion, Actor: channeladmin.Actor{UserID: user, Role: "admin"}, Reason: "R3 rename", IdempotencyKey: id(), RequestHash: strings.Repeat("a", 64), At: time.Now().UTC()})
			if e != nil {
				return e
			}
		}
		return nil
	})
	err = billingmysql.New(hooked).EnableCandidate(ctx, billing.AdmissionEnableCommand{Pricing: p.Pricing, Capabilities: billing.ModelCapabilities{Model: "cm-a", MaxContext: 100, APIFormat: "openai"}, Mapping: m, OperatorID: user})
	if !errors.Is(err, billing.ErrVersionConflict) || scalar(t, db, `SELECT channel_id FROM channel_mappings WHERE id=?`, second.ID) != other || scalar(t, db, `SELECT v1_status FROM model_pricing WHERE model='cm-a'`) != "candidate" {
		t.Fatal("mutable Channel name swapped admission parent or committed pricing")
	}
	noMoney(t, db)
	t.Log("PASS real Channel rename interleaving after admission parent observation: changed Mapping identity rejected, no unowned parent move or pricing commit.")
}

func TestCMR3ConcurrentConfirmation(t *testing.T) {
	guard(t)
	name, db, _, s := fresh(t, "cmr3_confirm")
	repo, _ := cmFixture(t, db, s)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	b := cmMapping(t, db, repo, id(), "cm-b")
	counted, release := make(chan struct{}), make(chan struct{})
	c, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	hooked := cmHookDB(t, name, "SELECT COUNT(*) FROM channel_mappings WHERE channel_id=? AND (synced_version", func(c context.Context) error {
		close(counted)
		select {
		case <-release:
			return nil
		case <-c.Done():
			return c.Err()
		}
	})
	doneA, doneB := make(chan error, 1), make(chan error, 1)
	go func() { doneA <- billingmysql.New(hooked).ConfirmMirrorSync(c, a.AggregateID, 1, 1, 99) }()
	select {
	case <-counted:
	case <-c.Done():
		t.Fatal("A did not reach count")
	}
	go func() { doneB <- repo.ConfirmMirrorSync(c, b.AggregateID, 1, 1, 99) }()
	until(t, "B waits on real Channel lock", func() bool {
		return scalar(t, db, `SELECT COUNT(*) FROM performance_schema.data_lock_waits w JOIN performance_schema.data_locks l ON w.REQUESTING_ENGINE_LOCK_ID=l.ENGINE_LOCK_ID WHERE l.OBJECT_SCHEMA=? AND l.OBJECT_NAME='upstream_channels'`, name) != "0"
	})
	close(release)
	must(t, <-doneA)
	must(t, <-doneB)
	if scalar(t, db, `SELECT COUNT(*) FROM channel_mappings WHERE channel_id=? AND synced_version=desired_version`, channelID) != "2" || scalar(t, db, `SELECT synced_version FROM upstream_channels WHERE id=?`, channelID) != "1" {
		t.Fatal("concurrent rollup did not converge")
	}
	if !errors.Is(repo.ConfirmMirrorSync(ctx, a.AggregateID, 1, 2, 99), billing.ErrVersionConflict) || !errors.Is(repo.ConfirmMirrorSync(ctx, a.AggregateID, 1, 1, 100), billing.ErrVersionConflict) {
		t.Fatal("wrong Channel version/ID accepted")
	}
	noMoney(t, db)
	t.Log("PASS real SQL lock wait: A commits before B count; both mappings and Channel converge. Synthetic ID99 is SQL-only, not fork provenance.")
}
