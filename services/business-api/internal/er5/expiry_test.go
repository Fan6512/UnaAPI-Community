package er5

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	outboxmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache"
	cachemysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/mysqlrepo"
	cacheredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/redisrepo"
	"github.com/redis/go-redis/v9"
)

const user = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

var ctx = context.Background()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func guard(t *testing.T) {
	t.Helper()
	if os.Getenv("UNA_E_R5") != "1" {
		t.Skip("E-R5 isolated opt-in only")
	}
	if os.Getenv("GITHUB_ACTIONS") != "true" || runtime.GOOS != "linux" {
		t.Fatal("GitHub Ubuntu only")
	}
}
func open(t *testing.T, name string) *sql.DB {
	t.Helper()
	if !regexp.MustCompile(`^er5_[0-9]+$`).MatchString(name) {
		t.Fatal("isolated schema guard")
	}
	db, err := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/"+name+"?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}
func query(t *testing.T, db *sql.DB, q string, args ...any) string {
	t.Helper()
	var value string
	must(t, db.QueryRow(q, args...).Scan(&value))
	return value
}
func money(t *testing.T, db *sql.DB) string {
	t.Helper()
	return query(t, db, `SELECT CONCAT_WS('|',id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version,recharge_frozen_balance,promo_frozen_balance) FROM wallets WHERE user_id=?`, user) + "|" +
		query(t, db, `SELECT CONCAT(COUNT(*),':',SHA2(COALESCE(GROUP_CONCAT(CONCAT_WS(':',id,transaction_no,type,balance_scope,amount,balance_after,freeze_balance_after,promo_balance_after,rebate_eligible_balance_after,COALESCE(sources,''),COALESCE(requested_sources,'')) ORDER BY id SEPARATOR '|'),''),256)) FROM transactions WHERE user_id=?`, user)
}
func current(t *testing.T, db *sql.DB) walletcache.Snapshot {
	t.Helper()
	rows, err := cachemysql.New(db).ListWalletSnapshots(ctx, "", 10)
	must(t, err)
	if len(rows) != 1 {
		t.Fatal("expected one wallet")
	}
	return rows[0]
}
func event(t *testing.T, s walletcache.Snapshot) outbox.Event {
	t.Helper()
	b, err := json.Marshal(s)
	must(t, err)
	return outbox.Event{ID: fmt.Sprint(s.Version), EventType: walletcache.EventTypeBalanceChanged, Payload: b}
}
func wait(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("timeout: " + what)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

type applyHook struct {
	cache  walletcache.Store
	before func(context.Context, walletcache.Snapshot) error
}

func (h applyHook) Apply(ctx context.Context, s walletcache.Snapshot, id string) (walletcache.Outcome, error) {
	if err := h.before(ctx, s); err != nil {
		return 0, err
	}
	return h.cache.Apply(ctx, s, id)
}

type killComplete struct{ outbox.Store }

func (s killComplete) Complete(context.Context, outbox.Lease) error {
	p, _ := os.FindProcess(os.Getpid())
	_ = p.Kill()
	select {}
}

func TestER5WorkerChild(t *testing.T) {
	if os.Getenv("ER5_CHILD") == "" {
		t.Skip("subprocess only")
	}
	guard(t)
	name := os.Getenv("ER5_DB")
	db := open(t, name)
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
	defer client.Close()
	source := cachemysql.New(db)
	store := walletcache.AuthoritativeStore{Source: source, Cache: cacheredis.New(client, "er5:"+name+":", time.Second)}
	// Same wallet startup rebuild and dispatcher path wired into the production Worker.
	_, err := (walletcache.Reconciler{Source: source, Store: store}).RunOnce(ctx)
	must(t, err)
	var repo outbox.Store = outboxmysql.New(db)
	if os.Getenv("ER5_CHILD") == "kill" {
		repo = killComplete{repo}
	}
	d := outbox.Dispatcher{Store: repo, EventID: os.Getenv("ER5_EVENT"), WorkerID: fmt.Sprint(os.Getpid()), LockTimeout: time.Second, Handlers: map[string]outbox.Handler{walletcache.EventTypeBalanceChanged: walletcache.Consumer{Store: store}}}
	n, err := d.ProcessOnce(ctx)
	must(t, err)
	if n != 1 {
		t.Fatalf("claimed %d events", n)
	}
}

func TestER5ExpiryRemedy(t *testing.T) {
	guard(t)
	name := fmt.Sprintf("er5_%d", time.Now().UnixNano())
	admin, err := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/?multiStatements=true")
	must(t, err)
	defer admin.Close()
	_, err = admin.Exec("CREATE DATABASE " + name)
	must(t, err)
	db := open(t, name)
	files, err := filepath.Glob("../../migrations/*.sql")
	must(t, err)
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("missing migrations")
	}
	for _, p := range files {
		b, err := os.ReadFile(p)
		must(t, err)
		_, err = db.Exec(string(b))
		must(t, err)
	}
	_, err = db.Exec("INSERT INTO users(id,email,password_hash,provisioning_status) VALUES(?,?,'synthetic','ready')", user, name+"@example.invalid")
	must(t, err)
	_, err = db.Exec("INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1)", strings.Repeat("b", 32), user)
	must(t, err)
	w, err := wallet.NewService(walletmysql.New(db))
	must(t, err)
	credit := func(tx string) error {
		_, e := w.CreditIneligible(ctx, wallet.WriteCommand{UserID: user, TransactionNo: tx, Amount: 10000, FundingSource: wallet.FundingSourceOther})
		return e
	}
	must(t, credit("seed-v2"))
	v2 := current(t, db)
	must(t, credit("seed-v3"))
	v3 := current(t, db)
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
	defer client.Close()
	raw := cacheredis.New(client, "er5:"+name+":", time.Second)
	source := cachemysql.New(db)
	store := walletcache.AuthoritativeStore{Source: source, Cache: raw}
	consume := func(t *testing.T, s walletcache.Snapshot) {
		t.Helper()
		must(t, (walletcache.Consumer{Store: store}).Handle(ctx, event(t, s)))
	}
	assertVersion := func(t *testing.T, v uint64) {
		t.Helper()
		actual, e := client.HGet(ctx, raw.Key(user), "version").Result()
		must(t, e)
		if actual != fmt.Sprint(v) {
			t.Fatalf("cache version=%s want=%d", actual, v)
		}
	}
	fingerprint := money(t, db)
	t.Run("existing_v3_rejects_old_v2", func(t *testing.T) { _, e := store.Apply(ctx, v3, "seed"); must(t, e); consume(t, v2); assertVersion(t, 3) })
	t.Run("E_R4_counterexample_now_rebuilds_v3", func(t *testing.T) {
		wait(t, "natural key expiry", func() bool { return client.Exists(ctx, raw.Key(user)).Val() == 0 })
		consume(t, v2)
		assertVersion(t, 3)
	})
	t.Run("authority_read_failure_keeps_real_outbox_retry", func(t *testing.T) {
		wait(t, "cache expiry", func() bool { return client.Exists(ctx, raw.Key(user)).Val() == 0 })
		broken, err := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/"+name)
		must(t, err)
		must(t, broken.Close())
		id := query(t, db, "SELECT id FROM outbox_events ORDER BY created_at,id LIMIT 1")
		wait(t, "event available", func() bool {
			return query(t, db, "SELECT COUNT(*) FROM outbox_events WHERE id=? AND available_at<=NOW()", id) == "1"
		})
		d := outbox.Dispatcher{Store: outboxmysql.New(db), EventID: id, WorkerID: "er5-failed-read", Handlers: map[string]outbox.Handler{walletcache.EventTypeBalanceChanged: walletcache.Consumer{Store: walletcache.AuthoritativeStore{Source: cachemysql.New(broken), Cache: raw}}}}
		n, err := d.ProcessOnce(ctx)
		must(t, err)
		if n != 1 || query(t, db, "SELECT status FROM outbox_events WHERE id=?", id) != "retry" {
			t.Fatal("read failure silently completed event")
		}
		if client.Exists(ctx, raw.Key(user)).Val() != 0 {
			t.Fatal("cache filled after failed authority read")
		}
	})
	if money(t, db) != fingerprint {
		t.Fatal("cache replay modified money")
	}
	t.Run("expiry_between_read_and_CAS_blocks_wallet_commit", func(t *testing.T) {
		_, err := store.Apply(ctx, v3, "before-gap")
		must(t, err)
		writerResult := make(chan error, 1)
		hook := applyHook{cache: raw, before: func(lockedCtx context.Context, s walletcache.Snapshot) error {
			if s.Version != 3 {
				return fmt.Errorf("locked version=%d", s.Version)
			}
			go func() { writerResult <- credit("seed-v4") }()
			wait(t, "actual InnoDB row-lock wait", func() bool {
				return query(t, db, `SELECT COUNT(*) FROM performance_schema.data_lock_waits w JOIN performance_schema.data_locks l ON l.ENGINE_LOCK_ID=w.REQUESTING_ENGINE_LOCK_ID WHERE l.OBJECT_SCHEMA=? AND l.OBJECT_NAME='wallets'`, name) != "0"
			})
			select {
			case e := <-writerResult:
				return fmt.Errorf("writer escaped shared lock: %v", e)
			default:
			}
			wait(t, "expiry during shared lock", func() bool { return client.Exists(lockedCtx, raw.Key(user)).Val() == 0 })
			if query(t, db, "SELECT version FROM wallets WHERE user_id=?", user) != "3" {
				return fmt.Errorf("writer committed before CAS")
			}
			t.Log("observed trace: locked V3; Wallet writer waits in InnoDB; Redis key naturally expired; next CAS uses authoritative V3")
			return nil
		}}
		_, err = (walletcache.AuthoritativeStore{Source: source, Cache: hook}).Apply(ctx, v2, "gap")
		must(t, err)
		select {
		case err := <-writerResult:
			must(t, err)
		case <-time.After(3 * time.Second):
			t.Fatal("writer did not resume after cache transaction")
		}
		if query(t, db, "SELECT version FROM wallets WHERE user_id=?", user) != "4" {
			t.Fatal("missing controlled V4 write")
		}
		consume(t, v2)
		assertVersion(t, 4)
	})
	v4 := current(t, db)
	fingerprint = money(t, db)
	t.Run("concurrent_v2_v4_v3_events", func(t *testing.T) {
		var wg sync.WaitGroup
		failures := make(chan error, 12)
		checked := walletcache.AuthoritativeStore{Source: source, Cache: applyHook{cache: raw, before: func(_ context.Context, s walletcache.Snapshot) error {
			if s.Version != 4 || s.Balance != v4.Balance {
				return fmt.Errorf("non-authoritative CAS input: %+v", s)
			}
			return nil
		}}}
		for i := 0; i < 12; i++ {
			s := []walletcache.Snapshot{v2, v4, v3}[i%3]
			wg.Add(1)
			go func() { defer wg.Done(); _, e := checked.Apply(ctx, s, "unordered"); failures <- e }()
		}
		wg.Wait()
		close(failures)
		for e := range failures {
			must(t, e)
		}
		assertVersion(t, 4)
	})
	t.Run("stale_reconcile_page_cannot_reinsert_v3", func(t *testing.T) {
		wait(t, "expiry before stale page", func() bool { return client.Exists(ctx, raw.Key(user)).Val() == 0 })
		// The Reconciler's Apply path receives a previously paged V3 hint after V4 commits.
		_, err := store.Apply(ctx, v3, "reconcile")
		must(t, err)
		assertVersion(t, 4)
	})
	t.Run("SIGKILL_after_Redis_before_Outbox_complete_and_startup_rebuild", func(t *testing.T) {
		id := query(t, db, "SELECT id FROM outbox_events WHERE status='pending' ORDER BY created_at,id LIMIT 1")
		wait(t, "pending event available", func() bool {
			return query(t, db, "SELECT COUNT(*) FROM outbox_events WHERE id=? AND available_at<=NOW()", id) == "1"
		})
		child := func(action string) {
			t.Helper()
			cmd := exec.Command(os.Args[0], "-test.run=^TestER5WorkerChild$", "-test.v")
			cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0", "ER5_CHILD="+action, "ER5_DB="+name, "ER5_EVENT="+id)
			b, e := cmd.CombinedOutput()
			if action == "kill" {
				var exited *exec.ExitError
				if !errors.As(e, &exited) || exited.ProcessState.String() != "signal: killed" {
					t.Fatalf("expected SIGKILL: %v %s", e, b)
				}
			} else {
				if e != nil {
					t.Fatalf("child: %v %s", e, b)
				}
			}
			t.Logf("%s child: %s", action, b)
		}
		child("kill")
		if query(t, db, "SELECT status FROM outbox_events WHERE id=?", id) != "processing" {
			t.Fatal("missing crash boundary")
		}
		assertVersion(t, 4)
		wait(t, "natural expiry after process death", func() bool { return client.Exists(ctx, raw.Key(user)).Val() == 0 })
		wait(t, "lock reclaim", func() bool {
			return query(t, db, "SELECT COUNT(*) FROM outbox_events WHERE id=? AND locked_at<=DATE_SUB(NOW(),INTERVAL 2 SECOND)", id) == "1"
		})
		child("recover")
		assertVersion(t, 4)
		if query(t, db, "SELECT status FROM outbox_events WHERE id=?", id) != "completed" || query(t, db, "SELECT attempts FROM outbox_events WHERE id=?", id) != "2" {
			t.Fatal("crash replay did not converge")
		}
	})
	if money(t, db) != fingerprint {
		t.Fatal("cache/restart/Outbox replay modified financial facts")
	}
	if query(t, db, "SELECT COUNT(*) FROM transactions") != "3" {
		t.Fatal("unexpected financial transaction")
	}
	t.Log("PASS: all E-R5 expiry, failure, concurrency and crash assertions; only the three explicit seed wallet writes changed financial facts. Existing Redis CAS tests run separately.")
}
