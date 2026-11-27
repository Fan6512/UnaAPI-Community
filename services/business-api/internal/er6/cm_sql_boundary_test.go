package er6

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

// 只在真实SQL查询结束时设置测试屏障，不替换SQL结果或生产Repository。
type cmConnector struct {
	driver.Connector
	match string
	after func(context.Context) error
}

func (c cmConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return cmConn{Conn: conn, owner: c}, nil
}

type cmConn struct {
	driver.Conn
	owner cmConnector
}

func (c cmConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}
func (c cmConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	stmt, err := c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, q)
	if err != nil || !strings.Contains(q, c.owner.match) {
		return stmt, err
	}
	return cmStmt{Stmt: stmt, after: c.owner.after}, nil
}

type cmStmt struct {
	driver.Stmt
	after func(context.Context) error
}

func (s cmStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
	if err != nil {
		return rows, err
	}
	return &cmRows{Rows: rows, after: func() error { return s.after(ctx) }}, nil
}
func (c cmConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}
func (c cmConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
	if err != nil || !strings.Contains(q, c.owner.match) {
		return rows, err
	}
	return &cmRows{Rows: rows, after: func() error { return c.owner.after(ctx) }}, nil
}

type cmRows struct {
	driver.Rows
	once  sync.Once
	after func() error
	err   error
}

func (r *cmRows) Close() error {
	r.once.Do(func() {
		r.err = r.Rows.Close()
		if r.err == nil {
			r.err = r.after()
		}
	})
	return r.err
}

func cmHookDB(t *testing.T, name, match string, after func(context.Context) error) *sql.DB {
	t.Helper()
	config, err := mysqlDriver.ParseDSN("root@tcp(127.0.0.1:33414)/" + name + "?parseTime=true&loc=UTC")
	must(t, err)
	// Preserve real prepared-parameter JSON binding; PrepareContext wraps its query path.
	connector, err := mysqlDriver.NewConnector(config)
	must(t, err)
	db := sql.OpenDB(cmConnector{Connector: connector, match: match, after: after})
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestCMProjectionMixedCommit(t *testing.T) {
	guard(t)
	name, db, _, s := fresh(t, "cm_read")
	repo, ring := cmFixture(t, db, s)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	sealed, err := ring.Seal([]byte(id()), channeladmin.CredentialAAD(channelID))
	must(t, err)
	envelope := channeladmin.SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext}
	var changed atomic.Bool
	hooked := cmHookDB(t, name, "FROM channel_mappings WHERE id=?", func(c context.Context) error {
		_, e := repo.ApplyChannelMutation(c, channeladmin.ChannelMutation{Kind: "credential", Channel: channeladmin.Channel{ID: channelID}, Envelope: &envelope, Credential: &channeladmin.CredentialMetadata{SecretKEKVersion: "v1", SecretFingerprint: strings.Repeat("b", 64)}, ExpectedCredentialVersion: 1, Actor: channeladmin.Actor{UserID: user, Role: "admin"}, Reason: "隔离读取交错", IdempotencyKey: id(), RequestHash: strings.Repeat("b", 64), At: time.Now().UTC()})
		changed.Store(e == nil)
		return e
	})
	p, err := billingmysql.New(hooked).GetMirrorProjection(ctx, a.AggregateID)
	must(t, err)
	if !changed.Load() || p.Mapping.DesiredVersion != 1 || p.Channel.DesiredVersion != 2 || p.Channel.Credential == nil || p.Channel.Credential.Version != 2 || scalar(t, db, `SELECT desired_version FROM channel_mappings WHERE id=?`, a.AggregateID) != "2" {
		t.Fatal("未复现旧Mapping加新Channel/Credential的混合投影")
	}
	plaintext, err := ring.Open(secretbox.Sealed{KEKVersion: p.Envelope.KEKVersion, Nonce: p.Envelope.Nonce, Ciphertext: p.Envelope.Ciphertext}, channeladmin.CredentialAAD(channelID))
	must(t, err)
	clear(plaintext)
	noMoney(t, db)
	t.Log("BLOCKED：读取真实Mapping V1后，真实credential事务原子推进Mapping/Channel/Credential至V2，投影仍返回MappingV1搭配其余V2；不是同一一致快照。")
}

func TestCMConcurrentConfirmationRollupGap(t *testing.T) {
	guard(t)
	name, db, _, s := fresh(t, "cm_confirm")
	repo, _ := cmFixture(t, db, s)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	b := cmMapping(t, db, repo, id(), "cm-b")
	barrier := make(chan struct{})
	var counted atomic.Int32
	c, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	hooked := cmHookDB(t, name, "SELECT COUNT(*) FROM channel_mappings WHERE channel_id=? AND (synced_version", func(ctx context.Context) error {
		if counted.Add(1) == 2 {
			close(barrier)
		}
		select {
		case <-barrier:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	errors := make(chan error, 2)
	for _, mid := range []string{a.AggregateID, b.AggregateID} {
		go func(mid string) { errors <- billingmysql.New(hooked).ConfirmMirrorSync(c, mid, 1, 1, 99) }(mid)
	}
	for range 2 {
		must(t, <-errors)
	}
	if counted.Load() != 2 || scalar(t, db, `SELECT COUNT(*) FROM channel_mappings WHERE channel_id=? AND synced_version=desired_version`, channelID) != "2" || scalar(t, db, `SELECT COUNT(*) FROM upstream_channels WHERE id=? AND synced_version IS NULL`, channelID) != "1" {
		t.Fatal("未复现并发确认后所有Mapping完成但Channel汇总仍缺失")
	}
	noMoney(t, db)
	t.Log("BLOCKED限真实MySQL Repository：同时COUNT各自看到另一未提交Mapping，双提交后Channel synced仍NULL。此SQL隔离反例不声称远端ID99来自真实fork。")
}
