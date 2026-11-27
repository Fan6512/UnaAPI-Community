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

	authmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/useradmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
	usermysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache/mysqlrepo"
	userredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache/redisrepo"
	"github.com/redis/go-redis/v9"
)

func er7Guard(t *testing.T) {
	t.Helper()
	guard(t)
	if os.Getenv("UNA_E_R7") != "1" {
		t.Skip("E-R7 opt-in")
	}
}

func userSnapshot(t *testing.T, db *sql.DB) usercache.Snapshot {
	t.Helper()
	var s usercache.Snapshot
	must(t, db.QueryRow("SELECT id,status,provisioning_status,gateway_state_version FROM users WHERE id=?", user).Scan(&s.UserID, &s.Status, &s.ProvisioningStatus, &s.Version))
	return s
}

func userEvent(t *testing.T, s usercache.Snapshot) outbox.Event {
	t.Helper()
	b, err := json.Marshal(s)
	must(t, err)
	return outbox.Event{ID: id(), AggregateType: "user", AggregateID: s.UserID, EventType: usercache.EventTypeStatusChanged, Payload: b}
}

func persistedUserEvent(t *testing.T, db *sql.DB, s usercache.Snapshot) string {
	t.Helper()
	e := userEvent(t, s)
	runSQL(t, db, "INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,available_at) VALUES(?,'user',?,?,?,DATE_SUB(NOW(),INTERVAL 2 SECOND))", e.ID, s.UserID, e.EventType, e.Payload)
	return e.ID
}

func cachedUser(t *testing.T, c *redis.Client, key string, s usercache.Snapshot) {
	t.Helper()
	v, err := c.HGetAll(ctx, key).Result()
	must(t, err)
	if v["user_id"] != s.UserID || v["status"] != s.Status || v["provisioning_status"] != s.ProvisioningStatus || v["version"] != strconv.FormatUint(s.Version, 10) {
		t.Fatal("cached user does not match expected authority")
	}
}

func TestER7ExpiryCrashAndFailures(t *testing.T) {
	er7Guard(t)
	name, db, path, _ := fresh(t, "userremedy")
	current, old := os.Args[0], os.Getenv("ER6_OLD_BINARY")
	kind := usercache.EventTypeStatusChanged
	produce := func(binary, status string) string {
		child(t, binary, name, path, "produce-user", kind, "", "", "ER6_STATUS="+status)
		return scalar(t, db, "SELECT id FROM outbox_events WHERE event_type=? AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.version'))=(SELECT gateway_state_version FROM users WHERE id=?)", kind, user)
	}
	v2 := produce(old, "suspended")
	v3 := produce(current, "active")
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
	defer client.Close()
	raw := userredis.New(client, "er6:"+name+":", time.Second)
	source := usermysql.New(db)
	store := usercache.AuthoritativeStore{Source: source, Cache: raw}
	reconcile := usercache.Reconciler{Source: source, Store: store}
	_, err := reconcile.RunOnce(ctx)
	must(t, err)
	active := userSnapshot(t, db)
	child(t, current, name, path, "dispatch", kind, v3, "")
	assertState(t, db, v3, "completed", "1")
	child(t, current, name, path, "dispatch", kind, v2, "")
	assertState(t, db, v2, "completed", "1")
	cachedUser(t, client, raw.Key(user), active)
	until(t, "active natural expiry", func() bool { return client.Exists(ctx, raw.Key(user)).Val() == 0 })
	copy := duplicate(t, db, v2)
	child(t, current, name, path, "dispatch", kind, copy, "")
	cachedUser(t, client, raw.Key(user), active)
	v4 := produce(current, "suspended")
	suspended := userSnapshot(t, db)
	child(t, current, name, path, "kill", kind, v4, "")
	assertState(t, db, v4, "processing", "1")
	cachedUser(t, client, raw.Key(user), suspended)
	ready(t, db, v4)
	child(t, current, name, path, "dispatch", kind, v4, "")
	assertState(t, db, v4, "completed", "2")
	until(t, "suspended natural expiry", func() bool { return client.Exists(ctx, raw.Key(user)).Val() == 0 })
	for _, previous := range []string{v3, v2, v4, v3} {
		copy = duplicate(t, db, previous)
		child(t, current, name, path, "dispatch", kind, copy, "")
		assertState(t, db, copy, "completed", "1")
		cachedUser(t, client, raw.Key(user), suspended)
	}
	checked := userStoreFunc(func(c context.Context, s usercache.Snapshot, eid string) (usercache.Outcome, error) {
		if s != suspended {
			return 0, errors.New("non-authoritative concurrent CAS input")
		}
		return raw.Apply(c, s, eid)
	})
	parallel := usercache.Consumer{Store: usercache.AuthoritativeStore{Source: source, Cache: checked}}
	failures := make(chan error, 12)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		s := []usercache.Snapshot{active, suspended}[i%2]
		e := userEvent(t, s)
		wg.Add(1)
		go func() { defer wg.Done(); failures <- parallel.Handle(ctx, e) }()
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		must(t, err)
	}
	cachedUser(t, client, raw.Key(user), suspended)
	for _, failure := range []string{"mysql-fail", "redis-fail"} {
		until(t, "expiry before failure", func() bool { return client.Exists(ctx, raw.Key(user)).Val() == 0 })
		copy = duplicate(t, db, v3)
		child(t, current, name, path, failure, kind, copy, "")
		assertState(t, db, copy, "retry", "1")
		if client.Exists(ctx, raw.Key(user)).Val() != 0 {
			t.Fatal("failed authority/cache path fell back to payload")
		}
		ready(t, db, copy)
		child(t, current, name, path, "dispatch", kind, copy, "")
		assertState(t, db, copy, "completed", "2")
		cachedUser(t, client, raw.Key(user), suspended)
	}
	for _, bad := range []string{"same-version", "future", "missing-user", "invalid-state"} {
		s := suspended
		switch bad {
		case "same-version":
			s.Status = "active"
		case "future":
			s.Version++
		case "missing-user":
			s.UserID = "ffffffffffffffffffffffffffffffff"
		case "invalid-state":
			s.Status = "unknown"
		}
		eid := persistedUserEvent(t, db, s)
		child(t, current, name, path, "dead", kind, eid, "")
		assertState(t, db, eid, "retry", "1")
		ready(t, db, eid)
		child(t, current, name, path, "dead", kind, eid, "")
		assertState(t, db, eid, "dead_letter", "2")
	}
	_, err = reconcile.RunOnce(ctx)
	must(t, err)
	cachedUser(t, client, raw.Key(user), suspended)
	noMoney(t, db)
	t.Log("PASS E-R7: natural TTL in both directions, missing key, old E-R2 payload, ordering/duplicates, authoritative startup rebuild, SIGKILL before Complete/reclaim, MySQL/Redis failure retry without payload fallback, conflict/future/invalid/missing-user dead-letter; zero financial changes")
}

type userStoreFunc func(context.Context, usercache.Snapshot, string) (usercache.Outcome, error)

func (f userStoreFunc) Apply(c context.Context, s usercache.Snapshot, e string) (usercache.Outcome, error) {
	return f(c, s, e)
}

func mutateUser(db *sql.DB, desired string, expected int64) error {
	_, err := authmysql.New(db).ApplyUserMutation(ctx, useradmin.Mutation{UserID: user, ExpectedTokenVersion: expected, Status: desired, Action: "user.status", Reason: "synthetic interleaving", Actor: useradmin.Actor{UserID: user, Role: "admin"}, At: time.Now().UTC()})
	return err
}

func userLockWait(t *testing.T, db *sql.DB, schema string) {
	t.Helper()
	until(t, "actual MySQL user-row lock wait", func() bool {
		return scalar(t, db, `SELECT COUNT(*) FROM performance_schema.data_lock_waits w JOIN performance_schema.data_locks l ON w.REQUESTING_ENGINE_LOCK_ID=l.ENGINE_LOCK_ID WHERE l.OBJECT_SCHEMA=? AND l.OBJECT_NAME='users'`, schema) != "0"
	})
}

func TestER7MutationSerialization(t *testing.T) {
	er7Guard(t)
	for _, initial := range []string{"active", "suspended"} {
		t.Run(initial, func(t *testing.T) {
			name, db, _, _ := fresh(t, "interleave")
			if initial == "suspended" {
				must(t, mutateUser(db, "suspended", 1))
			}
			before := userSnapshot(t, db)
			var expected int64
			must(t, db.QueryRow("SELECT token_version FROM users WHERE id=?", user).Scan(&expected))
			desired := "suspended"
			if initial == "suspended" {
				desired = "active"
			}
			client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
			defer client.Close()
			raw := userredis.New(client, "er7:"+name+":", 5*time.Second)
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
				if err := db.QueryRow("SELECT status FROM users WHERE id=?", user).Scan(&status); err != nil {
					return 0, err
				}
				if status != before.Status {
					return 0, errors.New("mutation committed before guarded Redis write")
				}
				return outcome, nil
			})
			store := usercache.AuthoritativeStore{Source: usermysql.New(db), Cache: hook}
			refreshed := make(chan error, 1)
			go func() { _, err := store.Apply(ctx, before, "interleave"); refreshed <- err }()
			select {
			case <-locked:
			case <-time.After(4 * time.Second):
				t.Fatal("authority did not reach Redis barrier")
			}
			mutated := make(chan error, 1)
			go func() { mutated <- mutateUser(db, desired, expected) }()
			userLockWait(t, db, name)
			select {
			case <-mutated:
				t.Fatal("writer did not wait for the authority lock")
			default:
			}
			if client.Exists(ctx, raw.Key(user)).Val() != 0 {
				t.Fatal("write crossed controlled barrier")
			}
			once.Do(func() { close(release) })
			must(t, <-refreshed)
			must(t, <-mutated)
			// A mutation AFTER cache linearization creates the existing asynchronous convergence window.
			cachedUser(t, client, raw.Key(user), before)
			after := userSnapshot(t, db)
			if after.Status != desired || after.Version <= before.Version {
				t.Fatal("real mutation version/status did not commit")
			}
			consumer := usercache.Consumer{Store: usercache.AuthoritativeStore{Source: usermysql.New(db), Cache: raw}}
			must(t, consumer.Handle(ctx, userEvent(t, before)))
			cachedUser(t, client, raw.Key(user), after)
			noMoney(t, db)
			t.Log("PASS deterministic MySQL lock-wait observed: writer blocked through Redis linearization; committed afterward; asynchronous old snapshot observed, then replay refreshed current authority without regression")
		})
	}
}

func TestER7WriterFirstAndRedisRaces(t *testing.T) {
	er7Guard(t)
	name, db, _, _ := fresh(t, "casrace")
	before := userSnapshot(t, db)
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
	defer client.Close()
	source := usermysql.New(db)
	raw := userredis.New(client, "er7:"+name+":", time.Second)
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	must(t, err)
	defer tx.Rollback()
	// Explicit synthetic transaction holds the same row lock while the real locking Source waits.
	_, err = tx.Exec("UPDATE users SET status='suspended',gateway_state_version=gateway_state_version+1 WHERE id=?", user)
	must(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := (usercache.AuthoritativeStore{Source: source, Cache: raw}).Apply(ctx, before, "writer-first")
		done <- err
	}()
	userLockWait(t, db, name)
	must(t, tx.Commit())
	must(t, <-done)
	authority := userSnapshot(t, db)
	cachedUser(t, client, raw.Key(user), authority)
	// Let the key expire after the authority read, immediately before actual Lua execution.
	hook := userStoreFunc(func(c context.Context, s usercache.Snapshot, eid string) (usercache.Outcome, error) {
		for client.Exists(c, raw.Key(user)).Val() != 0 {
			select {
			case <-c.Done():
				return 0, c.Err()
			case <-time.After(20 * time.Millisecond):
			}
		}
		return raw.Apply(c, s, eid)
	})
	_, err = (usercache.AuthoritativeStore{Source: source, Cache: hook}).Apply(ctx, before, "expiry-between-read-write")
	must(t, err)
	cachedUser(t, client, raw.Key(user), authority)
	for _, race := range []string{"future", "same-version-conflict"} {
		other := userredis.New(client, "er7:"+name+":"+race+":", time.Second)
		injected := authority
		if race == "future" {
			injected.Version++
		} else {
			injected.Status = "active"
		}
		hook := userStoreFunc(func(c context.Context, s usercache.Snapshot, eid string) (usercache.Outcome, error) {
			if _, err := other.Apply(c, injected, "competing-cache-writer"); err != nil {
				return 0, err
			}
			return other.Apply(c, s, eid)
		})
		_, err := (usercache.AuthoritativeStore{Source: source, Cache: hook}).Apply(ctx, before, "cas-race")
		if !errors.Is(err, usercache.ErrVersionConflict) {
			t.Fatal("Redis CAS race silently completed")
		}
		cachedUser(t, client, other.Key(user), injected)
	}
	noMoney(t, db)
	t.Log("PASS writer-first SQL lock wait/current read; key expiry between authority read and Lua; competing future/same-version content cache write rejected; zero financial changes")
}

func TestER7UnversionedWriterConflict(t *testing.T) {
	er7Guard(t)
	name, db, path, _ := fresh(t, "unversioned")
	before := userSnapshot(t, db)
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
	defer client.Close()
	raw := userredis.New(client, "er6:"+name+":", 3*time.Second)
	source := usermysql.New(db)
	store := usercache.AuthoritativeStore{Source: source, Cache: raw}
	_, err := store.Apply(ctx, before, "before-unversioned-write")
	must(t, err)
	// Models the discovered admin writer; no production mutation implementation changes here.
	runSQL(t, db, "UPDATE users SET status='suspended' WHERE id=?", user)
	eid := persistedUserEvent(t, db, before)
	child(t, os.Args[0], name, path, "dead", usercache.EventTypeStatusChanged, eid, "")
	assertState(t, db, eid, "retry", "1")
	reconciler := usercache.Reconciler{Source: source, Store: store}
	if _, err := reconciler.RunOnce(ctx); !errors.Is(err, usercache.ErrVersionConflict) {
		t.Fatal("same-version authority/cache conflict silently accepted")
	}
	until(t, "unversioned cache natural expiry", func() bool { return client.Exists(ctx, raw.Key(user)).Val() == 0 })
	_, err = reconciler.RunOnce(ctx)
	must(t, err)
	after := userSnapshot(t, db)
	cachedUser(t, client, raw.Key(user), after)
	ready(t, db, eid)
	child(t, os.Args[0], name, path, "dead", usercache.EventTypeStatusChanged, eid, "")
	assertState(t, db, eid, "dead_letter", "2")
	cachedUser(t, client, raw.Key(user), after)
	noMoney(t, db)
	t.Log("LIMITATION confirmed: unversioned status change rejects old equal-version payload, may fail reconciliation until natural expiry, and retains dead-letter; no false completion or stale-payload fallback. Version/outbox producer repair requires separate authorization")
}
