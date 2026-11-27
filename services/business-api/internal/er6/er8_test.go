package er6

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	adminmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
	usermysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache/mysqlrepo"
	userredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache/redisrepo"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

const er8Actor = "11111111111111111111111111111111"
const er8Target = "22222222222222222222222222222222"

func er8Fixture(t *testing.T, label string) (string, *sql.DB, string, *adminmysql.Repository, *adminauth.AdminSettingsService) {
	t.Helper()
	er7Guard(t)
	if os.Getenv("UNA_E_R8") != "1" {
		t.Skip("E-R8 opt-in")
	}
	name, db, path, secrets := fresh(t, label)
	repo := adminmysql.New(db)
	actor := er8SettingsActor()
	for _, account := range []struct{ id, role string }{{er8Actor, "admin"}, {er8Target, "viewer"}} {
		_, err := repo.CreateAdminAccount(ctx, adminauth.CreateAdminCommand{ID: account.id, Email: account.id + "@example.invalid", PasswordHash: "synthetic-unusable", Role: account.role, Reason: "isolated fixture", Actor: actor, At: time.Now().UTC()})
		must(t, err)
	}
	if scalar(t, db, "SELECT COUNT(*) FROM outbox_events WHERE event_type='user.status.changed' AND JSON_EXTRACT(payload,'$.version')=1 AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.provisioning_status'))='ready'") != "2" {
		t.Fatal("initial publisher did not emit both full snapshots")
	}
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": secrets.KEK})
	must(t, err)
	memory := adminauth.NewMemoryStore()
	auth, err := adminauth.NewService(repo, memory, memory, adminauth.Config{JWTSecret: secrets.HMAC, ChallengeHMAC: secrets.HMAC, RecoveryHMAC: secrets.HMAC, Keyring: ring, BcryptCost: bcrypt.MinCost})
	must(t, err)
	service, err := adminauth.NewAdminSettingsService(auth, repo)
	must(t, err)
	return name, db, path, repo, service
}
func er8SettingsActor() adminauth.SettingsActor {
	return adminauth.SettingsActor{UserID: er8Actor, Role: "admin", Assurance: string(adminauth.AssuranceStepUp)}
}
func er8Snapshot(t *testing.T, db *sql.DB) usercache.Snapshot {
	t.Helper()
	var s usercache.Snapshot
	must(t, db.QueryRow("SELECT id,status,provisioning_status,gateway_state_version FROM users WHERE id=?", er8Target).Scan(&s.UserID, &s.Status, &s.ProvisioningStatus, &s.Version))
	return s
}
func er8Token(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	n, err := strconv.ParseInt(scalar(t, db, "SELECT token_version FROM users WHERE id=?", er8Target), 10, 64)
	must(t, err)
	return n
}
func er8Facts(t *testing.T, db *sql.DB, target string) string {
	t.Helper()
	return scalar(t, db, `SELECT CONCAT(role,':',status,':',token_version,':',gateway_state_version) FROM users WHERE id=?`, target) + ":" + scalar(t, db, "SELECT COUNT(*) FROM outbox_events WHERE JSON_EXTRACT(payload,'$.version')>1") + ":" + scalar(t, db, "SELECT COUNT(*) FROM audit_logs WHERE outcome='succeeded'")
}
func er8NoMoney(t *testing.T, db *sql.DB) {
	t.Helper()
	noMoney(t, db)
	if scalar(t, db, "SELECT COUNT(*) FROM wallets WHERE balance<>0 OR freeze_balance<>0 OR version<>1") != "0" || scalar(t, db, "SELECT COUNT(*) FROM outbox_events WHERE aggregate_type='wallet'") != "0" {
		t.Fatal("administrator cache test changed funds")
	}
}
func er8Command(expected int64, role, status string) adminauth.MutateAdminCommand {
	return adminauth.MutateAdminCommand{ID: er8Target, ExpectedTokenVersion: expected, Role: role, Status: status, Reason: "isolated mutation", Action: "admin.account.status.update", Actor: er8SettingsActor(), At: time.Now().UTC().Add(-2 * time.Second)}
}

func TestER8TransitionsReplayAndCrash(t *testing.T) {
	name, db, path, repo, _ := er8Fixture(t, "adminreplay")
	mutate := func(role, status string, changed bool) string {
		before, token := er8Snapshot(t, db), er8Token(t, db)
		count := scalar(t, db, "SELECT COUNT(*) FROM outbox_events WHERE JSON_EXTRACT(payload,'$.version')>1")
		result, err := repo.MutateAdminAccount(ctx, er8Command(token, role, status))
		must(t, err)
		after := er8Snapshot(t, db)
		if result.TokenVersion != token+1 || er8Token(t, db) != token+1 {
			t.Fatal("token invalidation regressed")
		}
		if !changed {
			if after != before || scalar(t, db, "SELECT COUNT(*) FROM outbox_events WHERE JSON_EXTRACT(payload,'$.version')>1") != count {
				t.Fatal("no-op/role-only published user permission change")
			}
			return ""
		}
		n, err := strconv.Atoi(count)
		must(t, err)
		if after.Version != before.Version+1 || after.Status != status || after.ProvisioningStatus != "ready" || scalar(t, db, "SELECT COUNT(*) FROM outbox_events WHERE JSON_EXTRACT(payload,'$.version')>1") != strconv.Itoa(n+1) {
			t.Fatal("status/version/event not committed together")
		}
		eid := scalar(t, db, "SELECT id FROM outbox_events WHERE aggregate_id=? AND JSON_EXTRACT(payload,'$.version')=?", er8Target, after.Version)
		var payload usercache.Snapshot
		must(t, json.Unmarshal([]byte(scalar(t, db, "SELECT payload FROM outbox_events WHERE id=?", eid)), &payload))
		if payload != after {
			t.Fatal("Outbox is not updated authority snapshot")
		}
		assertState(t, db, eid, "pending", "0")
		if scalar(t, db, "SELECT COUNT(*) FROM audit_logs WHERE resource_id=? AND resource_version=? AND outcome='succeeded'", er8Target, token+1) != "1" {
			t.Fatal("missing token-version succeeded audit")
		}
		return eid
	}
	mutate("", "active", false)
	mutate("admin", "", false)
	suspended := mutate("", "suspended", true)
	facts := er8Facts(t, db, er8Target)
	_, err := repo.MutateAdminAccount(ctx, er8Command(1, "", "active"))
	if !errors.Is(err, adminauth.ErrAdminAccountConflict) || er8Facts(t, db, er8Target) != facts {
		t.Fatal("stale token mutation changed facts")
	}
	mutate("", "suspended", false)
	mutate("admin", "", false)
	mutate("viewer", "", false)
	active := mutate("", "active", true)
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
	defer client.Close()
	raw := userredis.New(client, "er6:"+name+":", time.Second)
	dispatch := func(eid, action string) {
		child(t, os.Args[0], name, path, action, usercache.EventTypeStatusChanged, eid, "")
	}
	dispatch(active, "dispatch")
	dispatch(suspended, "dispatch")
	cachedUser(t, client, raw.Key(er8Target), er8Snapshot(t, db))
	until(t, "admin active cache natural expiry", func() bool { return client.Exists(ctx, raw.Key(er8Target)).Val() == 0 })
	dispatch(duplicate(t, db, suspended), "dispatch")
	cachedUser(t, client, raw.Key(er8Target), er8Snapshot(t, db))
	suspended2 := mutate("", "suspended", true)
	dispatch(suspended2, "kill")
	assertState(t, db, suspended2, "processing", "1")
	cachedUser(t, client, raw.Key(er8Target), er8Snapshot(t, db))
	ready(t, db, suspended2)
	dispatch(suspended2, "dispatch")
	assertState(t, db, suspended2, "completed", "2")
	until(t, "admin suspended cache natural expiry", func() bool { return client.Exists(ctx, raw.Key(er8Target)).Val() == 0 })
	replay := duplicate(t, db, active)
	dispatch(replay, "redis-fail")
	assertState(t, db, replay, "retry", "1")
	ready(t, db, replay)
	dispatch(replay, "mysql-fail")
	assertState(t, db, replay, "retry", "2")
	ready(t, db, replay)
	dispatch(replay, "dispatch")
	assertState(t, db, replay, "completed", "3")
	cachedUser(t, client, raw.Key(er8Target), er8Snapshot(t, db))
	er8NoMoney(t, db)
	t.Log("PASS real admin mutation both transitions; independent token/gateway versions; same/stale/role-only; actual produced events, natural TTL bidirectional replay, SIGKILL before Complete, lock reclaim, MySQL/Redis retry, zero funds")
}

func TestER8Guards(t *testing.T) {
	_, db, _, repo, service := er8Fixture(t, "adminguards")
	actor := er8SettingsActor()
	for _, tc := range []struct {
		name, role, status string
		actor              adminauth.SettingsActor
	}{
		{"viewer-cannot-mutate", "", "suspended", adminauth.SettingsActor{UserID: er8Actor, Role: "viewer", Assurance: string(adminauth.AssuranceStepUp)}},
		{"step-up-required", "", "suspended", adminauth.SettingsActor{UserID: er8Actor, Role: "admin"}},
		{"invalid-role", "customer", "", actor}, {"invalid-status", "", "disabled", actor},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts := er8Facts(t, db, er8Target)
			_, err := service.Mutate(ctx, tc.actor, er8Target, 1, tc.role, tc.status, "isolated rejection")
			if !errors.Is(err, adminauth.ErrAdminSettingsValidation) || er8Facts(t, db, er8Target) != facts {
				t.Fatal("service role/step-up/validation guard regressed")
			}
		})
	}
	for _, change := range []struct{ role, status string }{{"viewer", ""}, {"", "suspended"}} {
		facts := er8Facts(t, db, er8Actor)
		_, err := service.Mutate(ctx, actor, er8Actor, 1, change.role, change.status, "self rejection")
		if !errors.Is(err, adminauth.ErrSelfMutation) || er8Facts(t, db, er8Actor) != facts {
			t.Fatal("service self guard regressed")
		}
		cmd := er8Command(1, change.role, change.status)
		cmd.ID = er8Actor
		_, err = repo.MutateAdminAccount(ctx, cmd)
		if !errors.Is(err, adminauth.ErrSelfMutation) || er8Facts(t, db, er8Actor) != facts {
			t.Fatal("repository self guard regressed")
		}
		// Trusted storage call isolates last-admin protection; this is not an HTTP authentication claim.
		cmd.Actor.UserID = er8Target
		_, err = repo.MutateAdminAccount(ctx, cmd)
		if !errors.Is(err, adminauth.ErrLastActiveAdmin) || er8Facts(t, db, er8Actor) != facts {
			t.Fatal("last active admin guard regressed")
		}
	}
	if scalar(t, db, "SELECT COUNT(*) FROM audit_logs WHERE outcome<>'succeeded'") != "6" {
		t.Fatal("rejected service audits lost")
	}
	// A permitted service call must reach the same real repository and atomic event path.
	_, err := service.Mutate(ctx, actor, er8Target, 1, "", "suspended", "allowed synthetic change")
	must(t, err)
	if er8Snapshot(t, db).Version != 2 || scalar(t, db, "SELECT COUNT(*) FROM outbox_events WHERE JSON_EXTRACT(payload,'$.version')>1") != "1" {
		t.Fatal("service did not publish mutation")
	}
	er8NoMoney(t, db)
	t.Log("PASS actual service authorization/validation/self checks, repository self and last-admin guards, rejection auditing and permitted service mutation")
}

func TestER8AtomicRollback(t *testing.T) {
	for _, table := range []string{"outbox_events", "audit_logs"} {
		t.Run(table, func(t *testing.T) {
			_, db, _, repo, _ := er8Fixture(t, "adminrollback")
			facts := er8Facts(t, db, er8Target)
			runSQL(t, db, "CREATE TRIGGER er8_injected_failure BEFORE INSERT ON "+table+" FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='er8 synthetic rollback'")
			_, err := repo.MutateAdminAccount(ctx, er8Command(1, "admin", "suspended"))
			var sqlErr *mysqlDriver.MySQLError
			if !errors.As(err, &sqlErr) || sqlErr.Number != 1644 {
				t.Fatal("real transaction did not hit injected SQL error")
			}
			if er8Facts(t, db, er8Target) != facts {
				t.Fatal("partial status/role/token/gateway/outbox/succeeded audit escaped rollback")
			}
			runSQL(t, db, "DROP TRIGGER er8_injected_failure")
			_, err = repo.MutateAdminAccount(ctx, er8Command(1, "admin", "suspended"))
			must(t, err)
			if er8Snapshot(t, db).Version != 2 || er8Token(t, db) != 2 || scalar(t, db, "SELECT COUNT(*) FROM outbox_events WHERE JSON_EXTRACT(payload,'$.version')>1") != "1" {
				t.Fatal("retry after transaction rollback failed")
			}
			er8NoMoney(t, db)
			t.Log("PASS real MySQL injected insertion failure rolls back all mutation facts; later retry commits exactly one event")
		})
	}
}

func TestER8CacheLockAndConcurrentConflict(t *testing.T) {
	name, db, path, repo, _ := er8Fixture(t, "adminlocks")
	before := er8Snapshot(t, db)
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
	defer client.Close()
	raw := userredis.New(client, "er6:"+name+":", 10*time.Second)
	locked, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	hook := userStoreFunc(func(c context.Context, s usercache.Snapshot, eid string) (usercache.Outcome, error) {
		close(locked)
		select {
		case <-release:
		case <-c.Done():
			return 0, c.Err()
		}
		outcome, err := raw.Apply(c, s, eid)
		if err != nil {
			return outcome, err
		}
		var status string
		if err = db.QueryRow("SELECT status FROM users WHERE id=?", er8Target).Scan(&status); err != nil {
			return 0, err
		}
		if status != before.Status {
			return 0, errors.New("admin committed before guarded cache linearization")
		}
		return outcome, nil
	})
	refreshed := make(chan error, 1)
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	go func() {
		_, err := (usercache.AuthoritativeStore{Source: usermysql.New(db), Cache: hook}).Apply(c, before, "er8-lock")
		refreshed <- err
	}()
	select {
	case <-locked:
	case <-time.After(4 * time.Second):
		t.Fatal("authority barrier not reached")
	}
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, err := repo.MutateAdminAccount(c, er8Command(1, "", "suspended")); results <- err }()
	}
	until(t, "two actual admin row-lock waiters", func() bool {
		n, err := strconv.Atoi(scalar(t, db, `SELECT COUNT(*) FROM performance_schema.data_lock_waits w JOIN performance_schema.data_locks l ON w.REQUESTING_ENGINE_LOCK_ID=l.ENGINE_LOCK_ID WHERE l.OBJECT_SCHEMA=? AND l.OBJECT_NAME='users'`, name))
		must(t, err)
		return n >= 2
	})
	select {
	case <-results:
		t.Fatal("admin mutation crossed held authority lock")
	default:
	}
	if client.Exists(ctx, raw.Key(er8Target)).Val() != 0 || er8Snapshot(t, db) != before {
		t.Fatal("controlled pre-write state changed")
	}
	once.Do(func() { close(release) })
	must(t, <-refreshed)
	success, conflicts := 0, 0
	for i := 0; i < 2; i++ {
		err := <-results
		if err == nil {
			success++
		} else if errors.Is(err, adminauth.ErrAdminAccountConflict) {
			conflicts++
		} else {
			must(t, err)
		}
	}
	if success != 1 || conflicts != 1 || er8Token(t, db) != 2 || er8Snapshot(t, db).Version != 2 || scalar(t, db, "SELECT COUNT(*) FROM outbox_events WHERE JSON_EXTRACT(payload,'$.version')>1") != "1" {
		t.Fatal("concurrent expected-version guard lost")
	}
	cachedUser(t, client, raw.Key(er8Target), before)
	eid := scalar(t, db, "SELECT id FROM outbox_events WHERE JSON_EXTRACT(payload,'$.version')>1")
	child(t, os.Args[0], name, path, "dispatch", usercache.EventTypeStatusChanged, eid, "")
	cachedUser(t, client, raw.Key(er8Target), er8Snapshot(t, db))
	assertState(t, db, eid, "completed", "1")
	er8NoMoney(t, db)
	t.Log("PASS deterministic two real admin writers blocked by E-R7 FOR SHARE through Redis CAS; one commit/one token conflict; asynchronous old cache after later SQL commit observed, then actual event converged; zero funds")
}
