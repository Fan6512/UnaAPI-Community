package er6

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	adminmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	authmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
	usermysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache/mysqlrepo"
	userredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache/redisrepo"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
)

type initWeChat struct{}

func (initWeChat) ExchangeCode(context.Context, string) (auth.WeChatProfile, error) {
	return auth.WeChatProfile{UnionID: "isolated-initial-user"}, nil
}

func initAuth(t *testing.T, db *sql.DB, secret []byte, identities auth.ExternalIdentityRepository) (*auth.Service, *auth.MemoryWeChatStateRepository) {
	t.Helper()
	if identities == nil {
		identities = authmysql.New(db)
	}
	memory := auth.NewMemoryStore()
	state := auth.NewMemoryWeChatStateRepository()
	service, err := auth.NewService(authmysql.New(db), memory, auth.Config{Issuer: "isolated-init", Secret: secret, BcryptCost: 4, WeChat: initWeChat{}, WeChatState: state, WeChatLoginEnabled: true, ExternalIdentities: identities})
	must(t, err)
	return service, state
}
func initSnapshot(t *testing.T, db *sql.DB, uid string) usercache.Snapshot {
	t.Helper()
	var snapshot usercache.Snapshot
	must(t, db.QueryRow("SELECT id,status,provisioning_status,gateway_state_version FROM users WHERE id=?", uid).Scan(&snapshot.UserID, &snapshot.Status, &snapshot.ProvisioningStatus, &snapshot.Version))
	return snapshot
}
func initEvent(t *testing.T, db *sql.DB, uid string) string {
	t.Helper()
	if scalar(t, db, "SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=?", uid) != "1" {
		t.Fatal("initial event count not exactly one")
	}
	eid := scalar(t, db, "SELECT id FROM outbox_events WHERE aggregate_id=?", uid)
	var s usercache.Snapshot
	must(t, json.Unmarshal([]byte(scalar(t, db, "SELECT payload FROM outbox_events WHERE id=?", eid)), &s))
	must(t, usercache.Validate(s))
	if s != initSnapshot(t, db, uid) {
		t.Fatal("initial payload differs from actual SQL authority")
	}
	return eid
}
func initGuard(t *testing.T) {
	t.Helper()
	er7Guard(t)
	if os.Getenv("UNA_INIT_FIX") != "1" {
		t.Skip("initial producer opt-in")
	}
}

func TestInitialProducerAtomicReplay(t *testing.T) {
	initGuard(t)
	for _, kind := range []string{"create-admin", "bootstrap", "wechat", "register"} {
		t.Run(kind, func(t *testing.T) {
			name, db, path, secrets := fresh(t, "initial")
			repo := adminmysql.New(db)
			service, state := initAuth(t, db, secrets.HMAC, nil)
			uid := id()
			create := func() error {
				switch kind {
				case "create-admin":
					_, err := repo.CreateAdminAccount(ctx, adminauth.CreateAdminCommand{ID: uid, Email: uid + "@example.invalid", PasswordHash: "synthetic-unusable", Role: "viewer", Reason: "isolated initial", Actor: adminauth.SettingsActor{UserID: user, Role: "admin"}, At: time.Now().UTC().Add(-time.Second)})
					return err
				case "bootstrap":
					_, err := repo.BootstrapAdmin(ctx, uid, "initial-owner@example.invalid", "synthetic-unusable", false, time.Now().UTC().Add(-time.Second))
					return err
				case "wechat":
					token := id()
					if err := state.SaveWeChatState(ctx, token, "/console", time.Now().Add(time.Minute)); err != nil {
						return err
					}
					pair, _, err := service.WeChatLogin(ctx, token, "synthetic-code")
					if err == nil {
						uid = pair.User.ID
					}
					return err
				default:
					pair, err := service.Register(ctx, "initial-user@example.invalid", "SyntheticPass123", "")
					if err == nil {
						uid = pair.User.ID
					}
					return err
				}
			}
			// Fail at the actual event INSERT after user/wallet creation, not a mock mutation.
			runSQL(t, db, "CREATE TRIGGER initial_outbox_failure BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='isolated initial event failure'")
			err := create()
			var sqlErr *mysqlDriver.MySQLError
			if !errors.As(err, &sqlErr) || sqlErr.Number != 1644 {
				t.Fatal("actual initial event failure not propagated")
			}
			if scalar(t, db, "SELECT COUNT(*) FROM users") != "1" || scalar(t, db, "SELECT COUNT(*) FROM wallets") != "1" || scalar(t, db, "SELECT COUNT(*) FROM audit_logs") != "0" || scalar(t, db, "SELECT COUNT(*) FROM outbox_events") != "0" {
				t.Fatal("initial event failure committed partial facts")
			}
			runSQL(t, db, "DROP TRIGGER initial_outbox_failure")
			must(t, create())
			eid := initEvent(t, db, uid)
			if initSnapshot(t, db, uid).Version != 1 {
				t.Fatal("unexpected initial SQL version")
			}
			if kind == "bootstrap" {
				outcome, err := repo.BootstrapAdmin(ctx, id(), "INITIAL-OWNER@example.invalid", "different-synthetic", true, time.Now().UTC())
				must(t, err)
				if outcome != adminmysql.BootstrapUnchanged {
					t.Fatal("existing bootstrap recreated credentials")
				}
				initEvent(t, db, uid)
			}
			if kind == "wechat" {
				must(t, create())
				initEvent(t, db, uid)
			}
			client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
			defer client.Close()
			raw := userredis.New(client, "er6:"+name+":", time.Second)
			// Actual production gate Lua on real Redis: no user cache must fail closed.
			body, err := os.ReadFile("../../../../deploy/openresty/scripts/gate.lua")
			must(t, err)
			prefix := "initial-gate:" + name + ":"
			lookup, _ := json.Marshal(map[string]string{"api_key_id": id(), "user_id": uid, "status": "active"})
			must(t, client.Set(ctx, prefix+"lookup", string(lookup), 0).Err())
			must(t, client.Set(ctx, prefix+"ready", "ready", 0).Err())
			must(t, client.Set(ctx, prefix+"epoch", "1", 0).Err())
			must(t, client.HSet(ctx, prefix+"wallet:"+uid, map[string]any{"user_id": uid, "wallet_id": uid, "balance": "0.0000", "freeze_balance": "0.0000", "version": "1"}).Err())
			gate := func() string {
				result, err := client.Eval(ctx, string(body), []string{prefix + "lookup", prefix + "previous", prefix + "ready", prefix + "epoch"}, "er6:"+name+":", prefix+"wallet:", "v1", "v0", prefix+"stream", prefix+"marker", "10", "", "ready").Slice()
				must(t, err)
				return result[0].(string)
			}
			if gate() != "CACHE_INCOMPLETE" {
				t.Fatal("missing initial user cache did not fail closed")
			}
			kind := usercache.EventTypeStatusChanged
			// Service timestamps retain fractions; wait for SQL available_at without rewriting it.
			ready(t, db, eid)
			child(t, os.Args[0], name, path, "redis-fail", kind, eid, "")
			assertState(t, db, eid, "retry", "1")
			ready(t, db, eid)
			child(t, os.Args[0], name, path, "kill", kind, eid, "")
			assertState(t, db, eid, "processing", "2")
			cachedUser(t, client, raw.Key(uid), initSnapshot(t, db, uid))
			ready(t, db, eid)
			child(t, os.Args[0], name, path, "dispatch", kind, eid, "")
			assertState(t, db, eid, "completed", "3")
			// With user state now present, zero synthetic wallet is still not a permission allow.
			if gate() != "INSUFFICIENT_BALANCE" {
				t.Fatal("established user cache did not advance to zero-wallet check")
			}
			until(t, "initial natural TTL expiry", func() bool { return client.Exists(ctx, raw.Key(uid)).Val() == 0 })
			copy := duplicate(t, db, eid)
			child(t, os.Args[0], name, path, "dispatch", kind, copy, "")
			cachedUser(t, client, raw.Key(uid), initSnapshot(t, db, uid))
			source := usermysql.New(db)
			_, err = (usercache.Reconciler{Source: source, Store: usercache.AuthoritativeStore{Source: source, Cache: raw}}).RunOnce(ctx)
			must(t, err)
			if scalar(t, db, "SELECT COUNT(*) FROM transactions") != "0" || scalar(t, db, "SELECT COUNT(*) FROM wallets WHERE balance<>0 OR freeze_balance<>0 OR version<>1") != "0" {
				t.Fatal("initial producer created fund side effects")
			}
			t.Log("VERIFIED actual initial producer atomic rollback/full SQL snapshot; real Redis gate missing state fail-closed, retry, SIGKILL/reclaim, duplicate/TTL/reconcile, no funds")
		})
	}
}

type initialIdentityBarrier struct {
	auth.ExternalIdentityRepository
	misses  atomic.Int32
	release chan struct{}
}

func (b *initialIdentityBarrier) ByProviderSubject(c context.Context, provider, subject string) (string, error) {
	uid, err := b.ExternalIdentityRepository.ByProviderSubject(c, provider, subject)
	if errors.Is(err, auth.ErrNotFound) {
		if b.misses.Add(1) == 2 {
			close(b.release)
		}
		select {
		case <-b.release:
		case <-c.Done():
			return "", c.Err()
		}
	}
	return uid, err
}

func TestInitialWeChatConcurrentFirstLogin(t *testing.T) {
	initGuard(t)
	_, db, _, secrets := fresh(t, "wechatconcurrent")
	barrier := &initialIdentityBarrier{ExternalIdentityRepository: authmysql.New(db), release: make(chan struct{})}
	service, state := initAuth(t, db, secrets.HMAC, barrier)
	start := make(chan struct{})
	loginCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	results := make(chan error, 2)
	users := make(chan string, 2)
	for i := 0; i < 2; i++ {
		token := id()
		must(t, state.SaveWeChatState(ctx, token, "/console", time.Now().Add(time.Minute)))
		go func(token string) {
			<-start
			pair, _, err := service.WeChatLogin(loginCtx, token, "synthetic-code")
			if err == nil {
				users <- pair.User.ID
			}
			results <- err
		}(token)
	}
	close(start)
	for i := 0; i < 2; i++ {
		must(t, <-results)
	}
	first, second := <-users, <-users
	if barrier.misses.Load() != 2 || first != second || scalar(t, db, "SELECT COUNT(*) FROM external_identities") != "1" || scalar(t, db, "SELECT COUNT(*) FROM users") != "2" || scalar(t, db, "SELECT COUNT(*) FROM wallets") != "2" {
		t.Fatal("concurrent first login duplicated or misbound user")
	}
	initEvent(t, db, first)
	t.Log("VERIFIED actual SQL duplicate-email/identity-bind conflict paths converge to one initial user/wallet/event/identity; no credentials printed")
}

func TestInitialWeChatBindFailureRecovery(t *testing.T) {
	initGuard(t)
	_, db, _, secrets := fresh(t, "wechatbindfail")
	service, state := initAuth(t, db, secrets.HMAC, nil)
	login := func() (auth.TokenPair, error) {
		token := id()
		must(t, state.SaveWeChatState(ctx, token, "/console", time.Now().Add(time.Minute)))
		pair, _, err := service.WeChatLogin(ctx, token, "synthetic-code")
		return pair, err
	}
	runSQL(t, db, "CREATE TRIGGER initial_identity_failure BEFORE INSERT ON external_identities FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='isolated bind failure'")
	_, err := login()
	var sqlErr *mysqlDriver.MySQLError
	if !errors.As(err, &sqlErr) || sqlErr.Number != 1644 {
		t.Fatal("identity insertion failure not propagated")
	}
	if scalar(t, db, "SELECT COUNT(*) FROM external_identities") != "0" || scalar(t, db, "SELECT COUNT(*) FROM users") != "2" || scalar(t, db, "SELECT COUNT(*) FROM wallets") != "2" {
		t.Fatal("existing post-registration bind transaction boundary changed")
	}
	uid := scalar(t, db, "SELECT aggregate_id FROM outbox_events")
	initEvent(t, db, uid)
	runSQL(t, db, "DROP TRIGGER initial_identity_failure")
	pair, err := login()
	must(t, err)
	if pair.User.ID != uid || scalar(t, db, "SELECT COUNT(*) FROM external_identities") != "1" || scalar(t, db, "SELECT COUNT(*) FROM users") != "2" || scalar(t, db, "SELECT COUNT(*) FROM wallets") != "2" {
		t.Fatal("bind failure retry duplicated initial identity facts")
	}
	initEvent(t, db, uid)
	t.Log("VERIFIED bind failure leaves existing atomic user/wallet/event facts, retry reuses SQL email winner and binds once; identity binding remains separate transaction")
}

func TestInitialBootstrapConcurrent(t *testing.T) {
	initGuard(t)
	_, db, _, _ := fresh(t, "bootstrapconcurrent")
	repo := adminmysql.New(db)
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := repo.BootstrapAdmin(ctx, id(), "same-owner@example.invalid", "synthetic-unusable", false, time.Now().UTC())
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
			continue
		}
		var sqlErr *mysqlDriver.MySQLError
		if !errors.As(err, &sqlErr) || sqlErr.Number != 1213 {
			t.Fatal("unexpected concurrent bootstrap error")
		}
	}
	if successes == 0 || scalar(t, db, "SELECT COUNT(*) FROM users WHERE role='admin'") != "1" || scalar(t, db, "SELECT COUNT(*) FROM wallets") != "2" || scalar(t, db, "SELECT COUNT(*) FROM outbox_events") != "1" {
		t.Fatal("concurrent bootstrap duplicated facts")
	}
	uid := scalar(t, db, "SELECT id FROM users WHERE role='admin'")
	initEvent(t, db, uid)
	outcome, err := repo.BootstrapAdmin(ctx, id(), "same-owner@example.invalid", "replacement-synthetic", true, time.Now().UTC())
	must(t, err)
	if outcome != adminmysql.BootstrapUnchanged {
		t.Fatal("retry after bootstrap conflict recreated admin")
	}
	t.Log("VERIFIED concurrent actual bootstrap retains one admin/wallet/event; existing SERIALIZABLE deadlock may require caller retry; retry unchanged")
}
