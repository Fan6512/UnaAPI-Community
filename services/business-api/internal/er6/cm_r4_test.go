package er6

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox/mysqlrepo"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

func cmR4Event(t *testing.T, db *sql.DB, mid string, version uint64) outbox.Event {
	t.Helper()
	var e outbox.Event
	must(t, db.QueryRow(`SELECT id,aggregate_type,aggregate_id,event_type,payload,created_at FROM outbox_events WHERE aggregate_id=? AND JSON_EXTRACT(payload,'$.desired_version')=? ORDER BY created_at DESC LIMIT 1`, mid, version).Scan(&e.ID, &e.AggregateType, &e.AggregateID, &e.EventType, &e.Payload, &e.CreatedAt))
	return e
}
func cmR4Rotate(t *testing.T, repo *billingmysql.Repository, ring secretbox.Keyring, version uint64, credential string) {
	t.Helper()
	sealed, err := ring.Seal([]byte(credential), channeladmin.CredentialAAD(channelID))
	must(t, err)
	env := channeladmin.SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext}
	_, err = repo.ApplyChannelMutation(ctx, channeladmin.ChannelMutation{Kind: "credential", Channel: channeladmin.Channel{ID: channelID}, Envelope: &env, Credential: &channeladmin.CredentialMetadata{SecretKEKVersion: ring.CurrentVersion(), SecretFingerprint: strings.Repeat("b", 64)}, ExpectedCredentialVersion: version, Actor: channeladmin.Actor{UserID: user, Role: "admin"}, Reason: "R4 synthetic rotation", IdempotencyKey: id(), RequestHash: strings.Repeat("b", 64), At: time.Now().UTC()})
	must(t, err)
}

func TestCMR4ConfirmedReplayAndSIGKILL(t *testing.T) {
	guard(t)
	name, db, path, s := fresh(t, "cmr4_confirm")
	repo, ring := cmFixture(t, db, s)
	base, remote := rc1ForkDB(t, s.Machine)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	b := cmMapping(t, db, repo, id(), "cm-b")
	child(t, os.Args[0], name, path, "kill", channelmirror.EventTypeRequested, a.ID, base)
	assertState(t, db, a.ID, "processing", "1")
	if scalar(t, db, `SELECT COUNT(*) FROM channel_mappings WHERE id=? AND confirmed_mirror_operation_id IS NOT NULL AND synced_version=1`, a.AggregateID) != "1" {
		t.Fatal("own durable confirmation missing")
	}
	if scalar(t, db, `SELECT COUNT(*) FROM channel_mappings WHERE id=? AND confirmed_mirror_operation_id IS NULL AND synced_version IS NULL`, b.AggregateID) != "1" {
		t.Fatal("sibling was falsely confirmed")
	}
	cmRunOrdinaryUntil(t, name, db, base, s, a.ID, "completed")
	h := channelmirror.Handler{Repository: repo, Adapter: cmAdapter(t, base, s), Keyring: ring}
	must(t, h.Handle(ctx, a))
	must(t, h.Handle(ctx, b))
	must(t, h.Handle(ctx, a))
	child(t, os.Args[0], name, path, "dispatch", channelmirror.EventTypeRequested, duplicate(t, db, a.ID), base)
	if scalar(t, remote, `SELECT COUNT(*) FROM channels`) != "1" || scalar(t, db, `SELECT COUNT(*) FROM channel_mirror_operations`) != "2" || scalar(t, db, `SELECT synced_version FROM upstream_channels WHERE id=?`, channelID) != "1" {
		t.Fatal("duplicate create/operation or incorrect rollup")
	}
	if scalar(t, db, `SELECT COUNT(*) FROM outbox_events WHERE status='dead_letter'`) != "0" {
		t.Fatal("unexpected dead letter")
	}
	noMoney(t, db)
	t.Log("PASS own confirmed replay, partial sibling, real Dispatcher SIGKILL and actual ordinary restart reclaim; one real MySQL-backed fork Channel, no additional operation on duplicate.")
}

func TestCMR4BootstrapResponseLoss(t *testing.T) {
	guard(t)
	_, db, _, s := fresh(t, "cmr4_bootstrap")
	repo, ring := cmFixture(t, db, s)
	base, remote := rc1ForkDB(t, s.Machine)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	b := cmMapping(t, db, repo, id(), "cm-b")
	adapter := cmAdapter(t, base, s)
	lost := &cmLoseResponse{ChannelAdapter: adapter}
	h := channelmirror.Handler{Repository: repo, Adapter: lost, Keyring: ring}
	if err := h.Handle(ctx, a); !errors.Is(err, newapi.ErrUnavailable) {
		t.Fatal("response loss not injected")
	}
	owner := scalar(t, db, `SELECT bootstrap_operation_id FROM channel_mirror_state WHERE channel_id=?`, channelID)
	if scalar(t, db, `SELECT COUNT(*) FROM channel_mappings WHERE newapi_channel_id IS NOT NULL`) != "0" {
		t.Fatal("lost response got local confirmation")
	}
	// 新 Handler/Repository 模拟接续；B 只能帮助恢复 A，不能发出第二个 nil-ID 创建。
	h = channelmirror.Handler{Repository: billingmysql.New(db), Adapter: adapter, Keyring: ring}
	if err := h.Handle(ctx, b); !errors.Is(err, channelmirror.ErrRecoveryPending) {
		t.Fatal("sibling did not recover owner before retrying own intent")
	}
	if scalar(t, db, `SELECT COUNT(*) FROM channel_mappings WHERE id=? AND synced_version IS NULL`, b.AggregateID) != "1" {
		t.Fatal("owner recovery falsely confirmed B")
	}
	must(t, h.Handle(ctx, b))
	must(t, h.Handle(ctx, a))
	if scalar(t, db, `SELECT bootstrap_operation_id FROM channel_mirror_state WHERE channel_id=?`, channelID) != owner || scalar(t, remote, `SELECT COUNT(*) FROM channels`) != "1" || scalar(t, db, `SELECT COUNT(DISTINCT newapi_channel_id) FROM channel_mappings`) != "1" {
		t.Fatal("bootstrap identity changed or duplicate physical Channel")
	}
	noMoney(t, db)
	t.Log("PASS remote commit/response loss, competing sibling helps exact nil-ID owner; stable owner across Handler restart and only one physical Channel.")
}

func TestCMR4UpdateResponseLossRotation(t *testing.T) {
	guard(t)
	_, db, _, s := fresh(t, "cmr4_update")
	repo, ring := cmFixture(t, db, s)
	base, remote := rc1ForkDB(t, s.Machine)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	adapter := cmAdapter(t, base, s)
	h := channelmirror.Handler{Repository: repo, Adapter: adapter, Keyring: ring}
	must(t, h.Handle(ctx, a))
	cmR4Rotate(t, repo, ring, 1, id())
	v2 := cmR4Event(t, db, a.AggregateID, 2)
	lost := &cmLoseResponse{ChannelAdapter: adapter}
	h.Adapter = lost
	if err := h.Handle(ctx, v2); !errors.Is(err, newapi.ErrUnavailable) {
		t.Fatal("V2 response not lost")
	}
	op := scalar(t, db, `SELECT inflight_operation_id FROM channel_mirror_state WHERE channel_id=?`, channelID)
	v3Credential := id()
	cmR4Rotate(t, repo, ring, 2, v3Credential)
	v3 := cmR4Event(t, db, a.AggregateID, 3)
	h.Adapter = adapter
	if err := h.Handle(ctx, v3); !errors.Is(err, channelmirror.ErrRecoveryPending) {
		t.Fatal("V3 did not restore exact V2 before its own intent")
	}
	if scalar(t, db, `SELECT status FROM channel_mirror_operations WHERE id=?`, op) != "applied" || scalar(t, db, `SELECT COALESCE(synced_version,0) FROM channel_mappings WHERE id=?`, a.AggregateID) == "3" {
		t.Fatal("old result falsely confirmed new intent")
	}
	must(t, h.Handle(ctx, v3))
	must(t, h.Handle(ctx, v2))
	if scalar(t, db, `SELECT synced_version FROM channel_mappings WHERE id=?`, a.AggregateID) != "3" || scalar(t, remote, `SELECT COUNT(*) FROM channels`) != "1" {
		t.Fatal("updated intent did not converge")
	}
	if scalar(t, remote, `SELECT request_fingerprint FROM una_channel_mirrors WHERE mapping_id=?`, a.AggregateID) != scalar(t, db, `SELECT request_fingerprint FROM channel_mirror_operations WHERE mapping_id=? AND mapping_version=3`, a.AggregateID) {
		t.Fatal("Business fingerprint differs from fixed fork canonical fingerprint")
	}
	cmR4AssertRemote(t, db, remote, v3Credential, 3, []string{"cm-a"})
	noMoney(t, db)
	t.Log("PASS V2 remote success/lost response, actual credential V3 transaction, original V2 snapshot recovered without confirming V3; V3 subsequently converges with matching fork fingerprint.")
}

func TestCMR4RecoveryFailuresAndHistory(t *testing.T) {
	guard(t)
	_, db, _, s := fresh(t, "cmr4_failure")
	repo, ring := cmFixture(t, db, s)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	runSQL(t, db, `UPDATE channel_mirror_state SET classification='legacy_blocked' WHERE channel_id=?`, channelID)
	if _, err := repo.PrepareMirrorOperation(ctx, a.AggregateID, 1, ring); !errors.Is(err, channelmirror.ErrRecoveryBlocked) {
		t.Fatal("legacy ambiguity guessed fresh")
	}
	runSQL(t, db, `UPDATE channel_mirror_state SET classification='ready' WHERE channel_id=?`, channelID)
	op, err := repo.PrepareMirrorOperation(ctx, a.AggregateID, 1, ring)
	must(t, err)
	raw := scalar(t, db, `SELECT request_envelope FROM channel_mirror_operations WHERE id=?`, op.ID)
	if strings.Contains(raw, s.Channel) {
		t.Fatal("plaintext credential in operation")
	}
	wrongRing, err := secretbox.NewKeyring("v2", map[string][]byte{"v2": s.HMAC})
	must(t, err)
	if _, err = repo.PrepareMirrorOperation(ctx, a.AggregateID, 1, wrongRing); !errors.Is(err, channelmirror.ErrRecoveryBlocked) {
		t.Fatal("missing KEK silently replaced pending operation")
	}
	both, err := secretbox.NewKeyring("v2", map[string][]byte{"v1": s.KEK, "v2": s.HMAC})
	must(t, err)
	restored, err := repo.PrepareMirrorOperation(ctx, a.AggregateID, 1, both)
	must(t, err)
	if restored.ID != op.ID || restored.Command.ChannelID != nil || restored.Command.Credential != s.Channel {
		t.Fatal("original request lost across KEK rotation")
	}
	runSQL(t, db, `CREATE TRIGGER r4_fail BEFORE UPDATE ON channel_mappings FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='R4 synthetic rollback'`)
	if err = repo.ConfirmMirrorOperation(ctx, op, 99); err == nil {
		t.Fatal("confirmation failure not propagated")
	}
	if scalar(t, db, `SELECT status FROM channel_mirror_operations WHERE id=?`, op.ID) != "pending" || scalar(t, db, `SELECT inflight_operation_id FROM channel_mirror_state WHERE channel_id=?`, channelID) != op.ID {
		t.Fatal("non atomic confirmation")
	}
	runSQL(t, db, `DROP TRIGGER r4_fail`)
	// 这里仅验事务回滚，99 不是远端来源证据。
	closed := open(t, scalar(t, db, `SELECT DATABASE()`))
	must(t, closed.Close())
	if _, err = billingmysql.New(closed).PrepareMirrorOperation(ctx, a.AggregateID, 1, ring); err == nil {
		t.Fatal("MySQL read failure swallowed")
	}
	if _, err = db.Exec(`DELETE FROM channel_mappings WHERE id=?`, a.AggregateID); err == nil {
		t.Fatal("pending owner was deleted")
	}
	noMoney(t, db)
	t.Log("PASS legacy isolation, encrypted/AAD snapshot, missing/retained KEK, atomic confirmation rollback, MySQL failure and restrictive owner retention; no remote claim from synthetic99.")
}

// 通过屏障控制发出前的网络交错；不使用 lease 或进程锁提供正确性。
type cmR4Delay struct {
	newapi.ChannelAdapter
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (a *cmR4Delay) ApplyChannel(c context.Context, command newapi.ApplyChannelCommand) (newapi.AppliedChannel, error) {
	a.once.Do(func() {
		close(a.entered)
		select {
		case <-a.release:
		case <-c.Done():
		}
	})
	return a.ChannelAdapter.ApplyChannel(c, command)
}

func TestCMR4SharedDelayedOldRequest(t *testing.T) {
	guard(t)
	_, db, _, s := fresh(t, "cmr4_delay")
	repo, ring := cmFixture(t, db, s)
	base, remote := rc1ForkDB(t, s.Machine)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	b := cmMapping(t, db, repo, id(), "cm-b")
	adapter := cmAdapter(t, base, s)
	h := channelmirror.Handler{Repository: repo, Adapter: adapter, Keyring: ring}
	must(t, h.Handle(ctx, a))
	must(t, h.Handle(ctx, b))
	cmR4Rotate(t, repo, ring, 1, id())
	v2 := cmR4Event(t, db, a.AggregateID, 2)
	delayed := &cmR4Delay{ChannelAdapter: adapter, entered: make(chan struct{}), release: make(chan struct{})}
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- (channelmirror.Handler{Repository: repo, Adapter: delayed, Keyring: ring}).Handle(c, v2)
	}()
	<-delayed.entered
	// 原 A/V2 请求尚未到 fork；V3 的 B 事件只能先重放持久化 A/V2。
	v3Credential := id()
	cmR4Rotate(t, repo, ring, 2, v3Credential)
	bv3 := cmR4Event(t, db, b.AggregateID, 3)
	if err := h.Handle(ctx, bv3); !errors.Is(err, channelmirror.ErrRecoveryPending) {
		t.Fatal("inflight channel serialization bypassed")
	}
	must(t, h.Handle(ctx, bv3))
	cmR4AssertRemote(t, db, remote, v3Credential, 3, []string{"cm-a", "cm-b"})
	before := scalar(t, remote, `SELECT SHA2(CONCAT(name,COALESCE(base_url,''),`+"`key`"+`,COALESCE(other_info,''),models,status),256) FROM channels LIMIT 1`)
	close(delayed.release)
	must(t, <-done)
	after := scalar(t, remote, `SELECT SHA2(CONCAT(name,COALESCE(base_url,''),`+"`key`"+`,COALESCE(other_info,''),models,status),256) FROM channels LIMIT 1`)
	cmR4AssertRemote(t, db, remote, v3Credential, 3, []string{"cm-a", "cm-b"})
	if before != after {
		t.Fatal("delayed duplicate regressed shared channel")
	}
	av3 := cmR4Event(t, db, a.AggregateID, 3)
	must(t, h.Handle(ctx, av3))
	if scalar(t, remote, `SELECT COUNT(*) FROM channels`) != "1" {
		t.Fatal("duplicate physical channel")
	}
	noMoney(t, db)
	t.Log("PASS controlled old A/V2 delayed until after B/V3; pending original first recovered via same identity, then latest intent. Delayed original is fork per-Mapping no-op. This does not prove arbitrary stale writers or every remote DB schedule.")
}

func TestCMR4ChannelCreationRegistration(t *testing.T) {
	guard(t)
	_, db, _, s := fresh(t, "cmr4_new")
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": s.KEK})
	must(t, err)
	cid := id()
	sealed, err := ring.Seal([]byte(s.Channel), channeladmin.CredentialAAD(cid))
	must(t, err)
	repo := billingmysql.New(db)
	_, err = repo.ApplyChannelMutation(ctx, channeladmin.ChannelMutation{Kind: "create", Channel: channeladmin.Channel{ID: cid, Name: "R4 new", Provider: "fake", AdapterType: "openai-compatible", BaseURL: "http://127.0.0.1", Settings: json.RawMessage(`{}`), Status: "active", DefaultWeight: 1}, Envelope: &channeladmin.SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext}, Credential: &channeladmin.CredentialMetadata{SecretKEKVersion: "v1", SecretFingerprint: strings.Repeat("a", 64)}, Actor: channeladmin.Actor{UserID: user, Role: "admin"}, Reason: "R4 registration", IdempotencyKey: id(), RequestHash: strings.Repeat("a", 64), At: time.Now().UTC()})
	must(t, err)
	if scalar(t, db, `SELECT classification FROM channel_mirror_state WHERE channel_id=?`, cid) != "ready" {
		t.Fatal("actual new Channel creation not registered")
	}
}

func TestCMR4RemoteInFlightBarrier(t *testing.T) {
	guard(t)
	_, db, _, s := fresh(t, "cmr4_remote_lock")
	repo, ring := cmFixture(t, db, s)
	base, remote := rc1ForkDB(t, s.Machine)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	b := cmMapping(t, db, repo, id(), "cm-b")
	adapter := cmAdapter(t, base, s)
	h := channelmirror.Handler{Repository: repo, Adapter: adapter, Keyring: ring}
	must(t, h.Handle(ctx, a))
	must(t, h.Handle(ctx, b))
	cmR4Rotate(t, repo, ring, 1, id())
	av2 := cmR4Event(t, db, a.AggregateID, 2)
	locked, err := remote.BeginTx(ctx, nil)
	must(t, err)
	defer locked.Rollback()
	var channel uint64
	must(t, locked.QueryRow(`SELECT id FROM channels LIMIT 1 FOR UPDATE`).Scan(&channel))
	done := make(chan error, 1)
	go func() {
		done <- (channelmirror.Handler{Repository: repo, Adapter: &cmLoseResponse{ChannelAdapter: adapter}, Keyring: ring}).Handle(ctx, av2)
	}()
	schema := scalar(t, remote, `SELECT DATABASE()`)
	until(t, "original request actually waits inside real fork MySQL", func() bool {
		return scalar(t, remote, `SELECT COUNT(*) FROM performance_schema.data_lock_waits w JOIN performance_schema.data_locks l ON w.REQUESTING_ENGINE_LOCK_ID=l.ENGINE_LOCK_ID WHERE l.OBJECT_SCHEMA=? AND l.OBJECT_NAME='channels'`, schema) != "0"
	})
	v3Credential := id()
	cmR4Rotate(t, repo, ring, 2, v3Credential)
	bv3 := cmR4Event(t, db, b.AggregateID, 3)
	c, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	err = h.Handle(c, bv3)
	cancel()
	if err == nil || scalar(t, db, `SELECT COUNT(*) FROM channel_mirror_operations WHERE mapping_id=? AND mapping_version=3`, b.AggregateID) != "0" {
		t.Fatal("new request bypassed unresolved remote transaction")
	}
	must(t, locked.Commit())
	if err = <-done; !errors.Is(err, newapi.ErrUnavailable) {
		t.Fatal("original response loss not preserved")
	}
	if err = h.Handle(ctx, bv3); !errors.Is(err, channelmirror.ErrRecoveryPending) {
		t.Fatal("V3 bypassed original recovery")
	}
	must(t, h.Handle(ctx, bv3))
	must(t, h.Handle(ctx, cmR4Event(t, db, a.AggregateID, 3)))
	if scalar(t, db, `SELECT COUNT(*) FROM channel_mirror_operations WHERE status='pending'`) != "0" || scalar(t, remote, `SELECT COUNT(*) FROM channels`) != "1" {
		t.Fatal("unresolved operation or extra channel")
	}
	cmR4AssertRemote(t, db, remote, v3Credential, 3, []string{"cm-a", "cm-b"})
	noMoney(t, db)
	t.Log("PASS actual fork SQL Channel-lock barrier: unresolved remote A/V2 blocks a duplicate helper at Mapping lock; no B/V3 operation allocated before prior outcome recovery. No network-duration Business DB lock.")
}

func TestCMR4PreexistingRemoteIdentityBlocksBootstrap(t *testing.T) {
	guard(t)
	_, db, _, s := fresh(t, "cmr4_existing_id")
	repo, ring := cmFixture(t, db, s)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	b := cmMapping(t, db, repo, id(), "cm-b")
	m, err := repo.GetMappingByID(ctx, a.AggregateID)
	must(t, err)
	remote := uint64(99)
	m.NewAPIChannelID = &remote
	m, err = repo.UpdateMappingDesired(ctx, m)
	must(t, err)
	for _, entry := range []struct {
		id      string
		version uint64
	}{{m.ID, m.DesiredVersion}, {b.AggregateID, 1}} {
		if _, err = repo.PrepareMirrorOperation(ctx, entry.id, entry.version, ring); !errors.Is(err, channelmirror.ErrRecoveryBlocked) {
			t.Fatal("explicit own/sibling remote identity mistaken for never-created Channel")
		}
	}
	if scalar(t, db, `SELECT COUNT(*) FROM channel_mirror_operations`) != "0" {
		t.Fatal("unsafe nil-ID operation was persisted")
	}
	noMoney(t, db)
}

// 只输出布尔失败，不将合成 Credential 或远端完整配置写入日志。
func cmR4AssertRemote(t *testing.T, business, remote *sql.DB, credential string, version uint64, models []string) {
	t.Helper()
	var base, name string
	must(t, business.QueryRow(`SELECT base_url,name FROM upstream_channels WHERE id=?`, channelID).Scan(&base, &name))
	var correct int
	must(t, remote.QueryRow("SELECT COUNT(*) FROM channels WHERE `key`=? AND base_url=? AND name=? AND status=1 AND `group`='default' AND JSON_EXTRACT(other_info,'$.desired_version')=?", credential, base, name, version).Scan(&correct))
	if correct != 1 {
		t.Fatal("real fork final credential/base/name/group/status/metadata version differ from authoritative V3 intent")
	}
	for _, model := range models {
		if scalar(t, remote, `SELECT COUNT(*) FROM channels WHERE FIND_IN_SET(?,models)>0`, model) != "1" {
			t.Fatal("real fork final managed model missing")
		}
	}
}

func TestCMR4ConcurrentOwnerElection(t *testing.T) {
	guard(t)
	_, db, _, s := fresh(t, "cmr4_owner_race")
	repo, ring := cmFixture(t, db, s)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	b := cmMapping(t, db, repo, id(), "cm-b")
	type answer struct {
		op  channelmirror.Operation
		err error
	}
	results := make(chan answer, 8)
	start := make(chan struct{})
	for n := 0; n < 8; n++ {
		mid := a.AggregateID
		if n%2 == 1 {
			mid = b.AggregateID
		}
		go func(mid string) {
			<-start
			op, err := repo.PrepareMirrorOperation(ctx, mid, 1, ring)
			results <- answer{op, err}
		}(mid)
	}
	close(start)
	owner := ""
	for n := 0; n < 8; n++ {
		r := <-results
		must(t, r.err)
		if owner == "" {
			owner = r.op.ID
		}
		if r.op.ID != owner || r.op.Command.ChannelID != nil {
			t.Fatal("concurrent preparation elected distinct bootstrap operations")
		}
	}
	if scalar(t, db, `SELECT COUNT(*) FROM channel_mirror_operations`) != "1" {
		t.Fatal("database owner uniqueness failed")
	}
	noMoney(t, db)
}

func TestCMR4MigrationPreservesHistoricalAmbiguity(t *testing.T) {
	guard(t)
	name := "er6_r4_legacy_" + id()
	root, err := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/?multiStatements=true&parseTime=true")
	must(t, err)
	defer root.Close()
	runSQL(t, root, "CREATE DATABASE "+name)
	defer root.Exec("DROP DATABASE " + name)
	db := open(t, name)
	defer db.Close()
	files, err := filepath.Glob("../../migrations/*.sql")
	must(t, err)
	for _, path := range files {
		if strings.HasSuffix(path, "0035_channel_mirror_operations.sql") {
			continue
		}
		raw, err := os.ReadFile(path)
		must(t, err)
		runSQL(t, db, string(raw))
	}
	runSQL(t, db, `INSERT INTO upstream_channels(id,name,provider,adapter_type,base_url,settings) VALUES(?,'legacy','fake','openai-compatible','http://127.0.0.1','{}')`, channelID)
	raw, err := os.ReadFile("../../migrations/0035_channel_mirror_operations.sql")
	must(t, err)
	runSQL(t, db, string(raw))
	if scalar(t, db, `SELECT classification FROM channel_mirror_state WHERE channel_id=?`, channelID) != "legacy_blocked" || scalar(t, db, `SELECT COUNT(*) FROM channel_mirror_operations`) != "0" {
		t.Fatal("migration guessed historical creation or remote identity")
	}
}

func TestCMR4MySQLFailureRetriesActualOutbox(t *testing.T) {
	guard(t)
	name, db, _, s := fresh(t, "cmr4_db_failure")
	repo, ring := cmFixture(t, db, s)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	closed := open(t, name)
	must(t, closed.Close())
	h := channelmirror.Handler{Repository: billingmysql.New(closed), Adapter: newapi.DisabledChannelAdapter{}, Keyring: ring}
	d := outbox.Dispatcher{Store: mysqlrepo.New(db), EventID: a.ID, WorkerID: id(), LockTimeout: time.Second, MaxAttempts: 3, BaseBackoff: time.Millisecond, Handlers: map[string]outbox.Handler{channelmirror.EventTypeRequested: h}}
	_, err := d.ProcessOnce(ctx)
	must(t, err)
	assertState(t, db, a.ID, "retry", "1")
	if scalar(t, db, `SELECT COUNT(*) FROM channel_mirror_operations`) != "0" {
		t.Fatal("failed read persisted operation")
	}
	noMoney(t, db)
}

func TestCMR4LegacyMappingCannotEscapeByMove(t *testing.T) {
	guard(t)
	_, db, _, s := fresh(t, "cmr4_legacy_move")
	repo, _ := cmFixture(t, db, s)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	m, err := repo.GetMappingByID(ctx, a.AggregateID)
	must(t, err)
	old := uint64(99)
	m.NewAPIChannelID = &old
	m, err = repo.UpdateMappingDesired(ctx, m)
	must(t, err)
	runSQL(t, db, `UPDATE channel_mirror_state SET classification='legacy_blocked' WHERE channel_id=?`, channelID)
	target := id()
	runSQL(t, db, `INSERT INTO upstream_channels(id,name,provider,adapter_type,base_url,settings) VALUES(?,'new-target','fake','openai-compatible','http://127.0.0.1','{}')`, target)
	runSQL(t, db, `INSERT INTO channel_mirror_state(channel_id,classification) VALUES(?,'ready')`, target)
	m.ChannelID = target
	m.NewAPIChannelID = nil
	if _, err = repo.UpdateMappingDesired(ctx, m); !errors.Is(err, channelmirror.ErrRecoveryBlocked) {
		t.Fatal("historical Mapping escaped classification through move/ID clearing")
	}
	if scalar(t, db, `SELECT channel_id FROM channel_mappings WHERE id=?`, m.ID) != channelID || scalar(t, db, `SELECT newapi_channel_id FROM channel_mappings WHERE id=?`, m.ID) != "99" {
		t.Fatal("rejected move changed original identity")
	}
	noMoney(t, db)
}

func TestCMR4ForkRestartAfterLostBootstrapResponse(t *testing.T) {
	guard(t)
	_, db, _, s := fresh(t, "cmr4_fork_restart")
	repo, ring := cmFixture(t, db, s)
	base, remote, restart := rc1ForkControlled(t, s.Machine)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	adapter := cmAdapter(t, base, s)
	h := channelmirror.Handler{Repository: repo, Adapter: &cmLoseResponse{ChannelAdapter: adapter}, Keyring: ring}
	if err := h.Handle(ctx, a); !errors.Is(err, newapi.ErrUnavailable) {
		t.Fatal("response loss missing")
	}
	owner := scalar(t, db, `SELECT bootstrap_operation_id FROM channel_mirror_state WHERE channel_id=?`, channelID)
	restart()
	h.Adapter = adapter
	must(t, h.Handle(ctx, a))
	if scalar(t, remote, `SELECT COUNT(*) FROM channels`) != "1" || scalar(t, db, `SELECT bootstrap_operation_id FROM channel_mirror_state WHERE channel_id=?`, channelID) != owner {
		t.Fatal("fork restart lost original identity")
	}
	noMoney(t, db)
	t.Log("PASS actual fixed fork SIGKILL/restart against same isolated MySQL; lost bootstrap result replay returns original Channel.")
}
