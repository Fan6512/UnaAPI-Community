package mysqlrepo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

type legacyTestAdapter struct {
	calls    int
	expected uint64
}

func (a *legacyTestAdapter) ApplyChannel(_ context.Context, c newapi.ApplyChannelCommand) (newapi.AppliedChannel, error) {
	a.calls++
	if c.ChannelID == nil || *c.ChannelID != a.expected || c.DesiredVersion != 2 || c.ChannelDesiredVersion != 2 {
		return newapi.AppliedChannel{}, errors.New("unexpected identity/version")
	}
	return newapi.AppliedChannel{ChannelID: a.expected}, nil
}

func TestLegacyAdoptionOnIsolatedMySQL(t *testing.T) {
	dsn := os.Getenv("S53_ISOLATED_MYSQL_DSN")
	if dsn == "" {
		t.Skip("S53 isolated MySQL not configured")
	}
	config, err := mysqlDriver.ParseDSN(dsn)
	if err != nil || config.Net != "tcp" || config.Addr != "127.0.0.1:3306" || config.DBName != "" || os.Getenv("S53_ISOLATED_RUN_ID") == "" {
		t.Fatal("requires explicit isolated container loopback and run identity")
	}
	root, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var initialUUID string
	if err = root.QueryRow(`SELECT @@server_uuid`).Scan(&initialUUID); err != nil {
		t.Fatal("cannot identify isolated server")
	}
	initialHash := sha256.Sum256([]byte(initialUUID))
	if os.Getenv("S53_EXPECTED_MYSQL_UUID_SHA256") != hex.EncodeToString(initialHash[:]) {
		t.Fatal("isolated server identity not independently pinned; no DDL permitted")
	}
	id, _ := billing.NewID()
	localName, remoteName := "s53_business_"+id, "s53_remote_"+id
	exec := func(db *sql.DB, q string, args ...any) {
		t.Helper()
		if _, e := db.Exec(q, args...); e != nil {
			hash := sha256.Sum256([]byte(q))
			var me *mysqlDriver.MySQLError
			var code uint16
			if errors.As(e, &me) {
				code = me.Number
			}
			t.Fatalf("fixture SQL failed: %T mysql_code=%d statement_sha256=%x", e, code, hash)
		}
	}
	exec(root, "CREATE DATABASE "+localName)
	exec(root, "CREATE DATABASE "+remoteName)
	defer root.Exec("DROP DATABASE " + remoteName)
	defer root.Exec("DROP DATABASE " + localName)
	config.DBName = localName
	config.ParseTime = true
	config.MultiStatements = true
	db, err := sql.Open("mysql", config.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	files, err := filepath.Glob("../../../migrations/*.sql")
	if err != nil || len(files) != 37 {
		t.Fatal("fixed 37-file fixture manifest missing")
	}
	for _, path := range files {
		raw, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		exec(db, string(raw))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	actorID, _ := billing.NewID()
	exec(db, `INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,'s53@example.test','synthetic','admin','active','ready')`, actorID)
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": bytes.Repeat([]byte{9}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	if err = repo.ConfigureLegacyChannelSource(remoteName); err != nil {
		t.Fatal(err)
	}
	service, err := channeladmin.NewService(repo, ring, channeladmin.ConnectionTester{Policy: channeladmin.TargetPolicy{AllowedHosts: []string{"api.example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	actor := channeladmin.Actor{UserID: actorID, Role: "admin", Assurance: "step_up"}
	channel, err := service.Create(ctx, actor, channeladmin.ChannelInput{Name: "legacy", Provider: "cmcc", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), DefaultPriority: 10, DefaultWeight: 2, Status: "active"}, "synthetic-only", "合成渠道夹具", "s53-create-channel")
	if err != nil {
		t.Fatal(err)
	}
	modelID, _ := billing.NewID()
	exec(db, `INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,cost_input_price,cost_output_price,cost_cache_hit_ratio,serving) VALUES(?,'model-a','Synthetic','cmcc','text','per_token',1,2,0.5,1,1,TRUE)`, modelID)
	mapping, err := service.CreateMapping(ctx, actor, channel.ID, channeladmin.MappingInput{Model: "model-a", UpstreamModel: "upstream-a", Priority: 10, Weight: 2, CostRatio: "1.0000", Status: "active"}, "合成映射夹具", "s53-create-mapping")
	if err != nil {
		t.Fatal(err)
	}
	// Represent a pre0035 synchronized channel and retained failed event.
	exec(db, `UPDATE channel_mirror_state SET classification='legacy_blocked' WHERE channel_id=?`, channel.ID)
	exec(db, `UPDATE upstream_channels SET synced_version=desired_version WHERE id=?`, channel.ID)
	exec(db, `UPDATE channel_mappings SET synced_version=desired_version,newapi_channel_id=99 WHERE id=?`, mapping.ID)
	exec(db, `UPDATE outbox_events SET status='dead_letter',attempts=7 WHERE aggregate_id=?`, mapping.ID)
	exec(db, `CREATE TABLE `+remoteName+`.channels(id BIGINT PRIMARY KEY,type INT,name VARCHAR(100),base_url TEXT,`+"`key`"+` TEXT,status INT,weight BIGINT,priority BIGINT,`+"`group`"+` VARCHAR(64),models TEXT,model_mapping TEXT,other_info TEXT,tag VARCHAR(64)) ENGINE=InnoDB`)
	exec(db, `CREATE TABLE `+remoteName+`.una_channel_mirrors(mapping_id VARCHAR(64) PRIMARY KEY,channel_id BIGINT,model VARCHAR(100),channel_name VARCHAR(100),upstream_model VARCHAR(150),priority BIGINT,weight BIGINT,enabled BOOL,desired_version BIGINT,request_fingerprint CHAR(64),INDEX(channel_id)) ENGINE=InnoDB`)
	exec(db, `CREATE TABLE `+remoteName+`.abilities(channel_id BIGINT,`+"`group`"+` VARCHAR(64),model VARCHAR(100),enabled BOOL,priority BIGINT,weight BIGINT,tag VARCHAR(64),PRIMARY KEY(channel_id,`+"`group`"+`,model)) ENGINE=InnoDB`)
	p, err := repo.GetMirrorProjection(ctx, mapping.ID)
	if err != nil {
		t.Fatal(err)
	}
	command, err := channelmirror.BuildCommand(p, ring)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint, err := newapi.ChannelFingerprint(command)
	if err != nil {
		t.Fatal(err)
	}
	exec(db, `INSERT INTO `+remoteName+`.channels VALUES(99,1,'legacy','https://api.example.com','synthetic-only',1,2,10,'default','model-a','{"model-a":"upstream-a"}','{"provider":"cmcc","adapter_type":"openai-compatible","desired_version":1,"settings":{"group":"default"}}','')`)
	exec(db, `INSERT INTO `+remoteName+`.una_channel_mirrors VALUES(?,99,'model-a','legacy','upstream-a',10,2,TRUE,1,?)`, mapping.ID, fingerprint)
	exec(db, `INSERT INTO `+remoteName+`.abilities VALUES(99,'default','model-a',TRUE,10,2,'')`)
	// Unconfigured model stays outside adoption and the serving mirror path.
	unbound, _ := billing.NewID()
	exec(db, `INSERT INTO channel_mappings(id,model,channel_name,upstream_model,priority,weight,cost_ratio,status,desired_version) VALUES(?,'unconfigured','unconfigured','none',0,1,1,'active',1)`, unbound)
	// Nonempty synthetic money/order/key sentinels must survive byte-for-byte.
	walletID, _ := billing.NewID()
	orderID, _ := billing.NewID()
	entryID, _ := billing.NewID()
	keyID, _ := billing.NewID()
	exec(db, `INSERT INTO wallets(id,user_id,balance,rebate_eligible_balance) VALUES(?,?,33,33)`, walletID, actorID)
	exec(db, `INSERT INTO payment_orders(id,user_id,order_no,payment_method,payment_channel,amount,status,transaction_id,paid_at,credited_at,expire_at) VALUES(?,?,'s53-order','alipay','youqian_main',3300,'credited','synthetic-provider-id',NOW(6),NOW(6),NOW(6))`, orderID, actorID)
	exec(db, `INSERT INTO transactions(id,user_id,wallet_id,transaction_no,type,funding_source,amount,balance_after,rebate_eligible_balance_after,related_order_id) VALUES(?,?,?,'payment:s53-order','recharge','payment',33,33,33,?)`, entryID, actorID, walletID, orderID)
	exec(db, `INSERT INTO payment_order_funds(order_id,user_id,credited_amount,available_amount,credited_at) VALUES(?,?,33,33,NOW(6))`, orderID, actorID)
	exec(db, `INSERT INTO api_keys(id,user_id,provision_operation_id,name,key_prefix,key_suffix,key_hash_secure,key_hash_lookup,hmac_version,newapi_token_id) VALUES(?,?,?,'synthetic','prefix','suffix','hash',?,'v1','77')`, keyID, actorID, keyID, strings.Repeat("a", 64))
	other, e := service.Create(ctx, actor, channeladmin.ChannelInput{Name: "other-channel", Provider: "cmcc", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{}`), DefaultWeight: 1, Status: "disabled"}, "other-synthetic", "其他渠道夹具", "s53-other-channel")
	if e != nil {
		t.Fatal(e)
	}
	snapshot := func(q string) string {
		t.Helper()
		rows, e := db.Query(q)
		if e != nil {
			t.Fatal(e)
		}
		defer rows.Close()
		cols, e := rows.Columns()
		if e != nil {
			t.Fatal(e)
		}
		var hashes []string
		for rows.Next() {
			values := make([]sql.RawBytes, len(cols))
			ptrs := make([]any, len(cols))
			for i := range values {
				ptrs[i] = &values[i]
			}
			if e = rows.Scan(ptrs...); e != nil {
				t.Fatal(e)
			}
			raw, _ := json.Marshal(values)
			h := sha256.Sum256(raw)
			hashes = append(hashes, hex.EncodeToString(h[:]))
		}
		if rows.Err() != nil {
			t.Fatal(rows.Err())
		}
		sort.Strings(hashes)
		return strings.Join(hashes, ",")
	}
	protected := map[string]string{}
	for _, table := range []string{"wallets", "transactions", "payment_orders", "api_keys", "payment_order_funds"} {
		protected[table] = snapshot("SELECT * FROM " + table)
	}
	otherBefore := snapshot("SELECT * FROM upstream_channels WHERE id='" + other.ID + "'")
	// Actual owner runs with local DML and remote SELECT only, not fixture root.
	adopterUser := "s53_adopter_" + id[:10]
	adopterPassword, _ := billing.NewID()
	if _, err := hex.DecodeString(adopterPassword); err != nil || adopterPassword == "" {
		t.Fatal("synthetic account password must be generated hexadecimal")
	}
	account := "'" + adopterUser + "'@'%'"
	// CREATE USER does not accept a prepared password marker; only generated hex is interpolated.
	exec(root, "CREATE USER "+account+" IDENTIFIED BY '"+adopterPassword+"'")
	defer root.Exec("DROP USER " + account)
	exec(root, "GRANT SELECT,INSERT,UPDATE ON "+localName+".* TO "+account)
	for _, table := range []string{"channels", "una_channel_mirrors", "abilities"} {
		exec(root, "GRANT SELECT ON "+remoteName+"."+table+" TO "+account)
	}
	adopterConfig := *config
	adopterConfig.User = adopterUser
	adopterConfig.Passwd = adopterPassword
	ownerDB, e := sql.Open("mysql", adopterConfig.FormatDSN())
	if e != nil {
		t.Fatal(e)
	}
	defer ownerDB.Close()
	repo = New(ownerDB)
	if e = repo.ConfigureLegacyChannelSource(remoteName); e != nil {
		t.Fatal(e)
	}
	service, e = channeladmin.NewService(repo, ring, channeladmin.ConnectionTester{Policy: channeladmin.TargetPolicy{AllowedHosts: []string{"api.example.com"}}})
	if e != nil {
		t.Fatal(e)
	}
	input := channeladmin.LegacyAdoption{MappingID: mapping.ID, ExpectedMappingVersion: 1, RemoteChannelID: 99}
	scalar := func(q string, args ...any) string {
		t.Helper()
		var v string
		if e := db.QueryRow(q, args...).Scan(&v); e != nil {
			t.Fatal(e)
		}
		return v
	}
	before := scalar(`SELECT CONCAT(status,':',attempts,':',payload) FROM outbox_events WHERE aggregate_id=?`, mapping.ID)
	t.Run("remote-source-is-read-only", func(t *testing.T) {
		_, e := ownerDB.Exec("UPDATE " + remoteName + ".channels SET status=status WHERE id=99")
		var denied *mysqlDriver.MySQLError
		if !errors.As(e, &denied) || denied.Number != 1142 {
			t.Fatal("remote write privilege unexpectedly available")
		}
	})
	t.Run("legacy-four-writes-preserve-transaction-facts", func(t *testing.T) {
		tables := []string{"upstream_channels", "channel_credentials", "channel_mappings", "channel_mirror_state", "admin_command_receipts", "audit_logs", "outbox_events"}
		before := map[string]string{}
		for _, table := range tables {
			before[table] = snapshot("SELECT * FROM " + table)
		}
		ci := channeladmin.ChannelInput{Name: "must-not-change", Provider: "cmcc", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), DefaultWeight: 2, Status: "active"}
		mi := channeladmin.MappingInput{Model: "model-a", UpstreamModel: "must-not-change", Priority: 10, Weight: 2, CostRatio: "1.0000", Status: "active"}
		writes := []func() error{
			func() error {
				_, e := service.Update(ctx, actor, channel.ID, 1, ci, "拒绝历史配置修改", "s57-block-update")
				return e
			},
			func() error {
				_, e := service.RotateCredential(ctx, actor, channel.ID, 1, "must-not-change", "拒绝历史凭据修改", "s57-block-credential")
				return e
			},
			func() error {
				_, e := service.CreateMapping(ctx, actor, channel.ID, mi, "拒绝历史映射新增", "s57-block-map-create")
				return e
			},
			func() error {
				_, e := service.UpdateMapping(ctx, actor, channel.ID, mapping.ID, 1, mi, "拒绝历史映射修改", "s57-block-map-update")
				return e
			},
		}
		for i, write := range writes {
			if e := write(); !errors.Is(e, channeladmin.ErrLegacyReadOnly) {
				t.Fatalf("write %d: %v", i, e)
			}
			for _, table := range tables {
				if snapshot("SELECT * FROM "+table) != before[table] {
					t.Fatalf("write %d changed %s", i, table)
				}
			}
		}
	})
	t.Run("model-serving-and-publication-cannot-bypass-legacy", func(t *testing.T) {
		tables := []string{"upstream_channels", "channel_credentials", "channel_mappings", "channel_mirror_state", "admin_command_receipts", "audit_logs", "outbox_events", "model_pricing", "model_capabilities", "model_pricing_revisions"}
		snapshots := func() map[string]string {
			m := map[string]string{}
			for _, table := range tables {
				m[table] = snapshot("SELECT * FROM " + table)
			}
			return m
		}
		prior := snapshots()
		current, e := repo.GetAdminPricing(ctx, "model-a")
		if e != nil {
			t.Fatal(e)
		}
		serving := false
		_, e = repo.ApplyPricingMutation(ctx, billing.PricingMutation{Pricing: current.Pricing, ExpectedRevision: current.Revision, Actor: billing.PricingActor{UserID: actorID, Role: "admin", Assurance: "step_up"}, Reason: "拒绝模型下架旁路", IdempotencyKey: "s57-serving-block", RequestHash: "s57-serving-block", At: time.Now(), Serving: &serving})
		if !errors.Is(e, billing.ErrChannelLegacyReadOnly) {
			t.Fatalf("serving bypass: %v", e)
		}
		if !reflect.DeepEqual(prior, snapshots()) {
			t.Fatal("blocked serving changed facts")
		}
		// 仅合成候选状态用于调用真实发布 owner；与生产数据无关。
		exec(db, `UPDATE model_pricing SET v1_status='candidate' WHERE model='model-a'`)
		prior = snapshots()
		pricing, e := repo.GetPricingByModel(ctx, "model-a")
		if e != nil {
			t.Fatal(e)
		}
		pricing.V1Status = billing.V1Enabled
		mapValue := billing.ChannelMapping{ID: mapping.ID, ChannelID: channel.ID, Model: "model-a", ChannelName: "legacy", UpstreamModel: "upstream-a", Priority: 10, Weight: 2, CostRatio: billing.Ratio(10000), Status: billing.MappingActive}
		e = repo.EnableCandidate(ctx, billing.AdmissionEnableCommand{Pricing: pricing, Capabilities: billing.ModelCapabilities{Model: "model-a", MaxContext: 1000, APIFormat: "openai"}, Mapping: mapValue, OperatorID: actorID})
		if !errors.Is(e, billing.ErrChannelLegacyReadOnly) {
			t.Fatalf("publication bypass: %v", e)
		}
		if !reflect.DeepEqual(prior, snapshots()) {
			t.Fatal("blocked publication changed facts")
		}
		exec(db, `UPDATE model_pricing SET v1_status='enabled' WHERE model='model-a'`)
	})
	t.Run("channel-lock-serializes-guard-and-adoption", func(t *testing.T) {
		tx, e := ownerDB.BeginTx(ctx, nil)
		if e != nil {
			t.Fatal(e)
		}
		defer tx.Rollback()
		if _, e = channelByIDTx(ctx, tx, channel.ID, true); e != nil {
			t.Fatal(e)
		}
		if e = requireWritableChannelTx(ctx, tx, channel.ID); !errors.Is(e, channeladmin.ErrLegacyReadOnly) {
			t.Fatal(e)
		}
		blockedCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		_, e = service.AdoptLegacy(blockedCtx, actor, channel.ID, 1, input, "验证渠道锁串行", "s57-adopt-waits")
		if !errors.Is(e, context.DeadlineExceeded) {
			t.Fatalf("adoption crossed held channel lock: %v", e)
		}
		if e = tx.Rollback(); e != nil {
			t.Fatal(e)
		}
		if scalar(`SELECT COUNT(*) FROM admin_command_receipts WHERE idempotency_key='s57-adopt-waits'`) != "0" {
			t.Fatal("timed out adoption left receipt")
		}
	})
	t.Run("wrong-id-and-version-rejected", func(t *testing.T) {
		bad := input
		bad.RemoteChannelID = 100
		if _, e := service.AdoptLegacy(ctx, actor, channel.ID, 1, bad, "拒绝错误身份", "s53-wrong-id"); !errors.Is(e, channeladmin.ErrAdoptionBlocked) {
			t.Fatalf("wrong ID: %v", e)
		}
		bad = input
		bad.ExpectedMappingVersion = 2
		if _, e := service.AdoptLegacy(ctx, actor, channel.ID, 1, bad, "拒绝版本冲突", "s53-wrong-version"); !errors.Is(e, channeladmin.ErrVersionConflict) {
			t.Fatalf("wrong version: %v", e)
		}
	})
	t.Run("remote-drift-rolls-back", func(t *testing.T) {
		exec(db, `UPDATE `+remoteName+`.channels SET other_info='{}' WHERE id=99`)
		if _, e := service.AdoptLegacy(ctx, actor, channel.ID, 1, input, "拒绝漂移状态", "s53-drift"); !errors.Is(e, channeladmin.ErrAdoptionBlocked) {
			t.Fatal(e)
		}
		if scalar(`SELECT classification FROM channel_mirror_state WHERE channel_id=?`, channel.ID) != "legacy_blocked" || scalar(`SELECT COUNT(*) FROM admin_command_receipts WHERE command_scope='channel.adopt'`) != "0" {
			t.Fatal("failed adoption left ready or receipt")
		}
		exec(db, `UPDATE `+remoteName+`.channels SET other_info='{"provider":"cmcc","adapter_type":"openai-compatible","desired_version":1,"settings":{"group":"default"}}' WHERE id=99`)
	})
	t.Run("cross-channel-operation-reference-rejected", func(t *testing.T) {
		opID, _ := billing.NewID()
		exec(db, `INSERT INTO channel_mirror_operations(id,channel_id,mapping_id,mapping_version,channel_version,request_fingerprint,request_envelope) VALUES(?,?,?,2,1,?,'{}')`, opID, other.ID, mapping.ID, strings.Repeat("a", 64))
		_, e := service.AdoptLegacy(ctx, actor, channel.ID, 1, input, "拒绝跨渠道操作", "s53-cross-operation")
		if !errors.Is(e, channeladmin.ErrAdoptionBlocked) {
			t.Fatal("cross-channel operation accepted", e)
		}
		if scalar(`SELECT classification FROM channel_mirror_state WHERE channel_id=?`, channel.ID) != "legacy_blocked" {
			t.Fatal("cross-channel reference left ready")
		}
		exec(db, `DELETE FROM channel_mirror_operations WHERE id=?`, opID)
	})
	t.Run("audit-failure-rolls-back-ready-and-new-event", func(t *testing.T) {
		exec(db, `CREATE TRIGGER s53_block_adoption BEFORE INSERT ON audit_logs FOR EACH ROW BEGIN IF NEW.action='upstream_channel.adopt' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='synthetic audit failure'; END IF; END`)
		_, e := service.AdoptLegacy(ctx, actor, channel.ID, 1, input, "验证事务回滚", "s53-audit-failure")
		exec(db, `DROP TRIGGER s53_block_adoption`)
		if e == nil {
			t.Fatal("audit failure was swallowed")
		}
		if scalar(`SELECT classification FROM channel_mirror_state WHERE channel_id=?`, channel.ID) != "legacy_blocked" || scalar(`SELECT desired_version FROM upstream_channels WHERE id=?`, channel.ID) != "1" || scalar(`SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=?`, mapping.ID) != "1" || scalar(`SELECT COUNT(*) FROM admin_command_receipts WHERE command_scope='channel.adopt'`) != "0" {
			t.Fatal("partial adoption survived rollback")
		}
	})
	t.Run("adopt-retry-and-normal-mirror", func(t *testing.T) {
		result, e := service.AdoptLegacy(ctx, actor, channel.ID, 1, input, "确认合成渠道", "s53-adopt-success")
		if e != nil {
			t.Fatal(e)
		}
		if result.ID != channel.ID || result.DesiredVersion != 2 || result.SyncedVersion == nil || *result.SyncedVersion != 1 {
			t.Fatal("adoption fabricated confirmation or replaced channel")
		}
		again, e := service.AdoptLegacy(ctx, actor, channel.ID, 1, input, "确认合成渠道", "s53-adopt-success")
		if e != nil || again.ID != result.ID {
			t.Fatal("idempotent receipt failed", e)
		}
		wrong := input
		wrong.RemoteChannelID = 100
		if _, e = service.AdoptLegacy(ctx, actor, channel.ID, 1, wrong, "拒绝幂等键冲突", "s53-adopt-success"); !errors.Is(e, channeladmin.ErrIdempotencyConflict) {
			t.Fatal("idempotency conflict accepted", e)
		}
		if scalar(`SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=?`, mapping.ID) != "2" || scalar(`SELECT COUNT(*) FROM audit_logs WHERE action='upstream_channel.adopt'`) != "1" {
			t.Fatal("duplicate event or audit")
		}
		adapter := &legacyTestAdapter{expected: 99}
		handler := channelmirror.Handler{Repository: repo, Adapter: adapter, Keyring: ring}
		var event outbox.Event
		if e = db.QueryRow(`SELECT id,aggregate_type,aggregate_id,event_type,payload,created_at FROM outbox_events WHERE aggregate_id=? AND status='pending'`, mapping.ID).Scan(&event.ID, &event.AggregateType, &event.AggregateID, &event.EventType, &event.Payload, &event.CreatedAt); e != nil {
			t.Fatal(e)
		}
		if e = handler.Handle(ctx, event); e != nil {
			t.Fatal(e)
		}
		if e = handler.Handle(ctx, event); e != nil {
			t.Fatal(e)
		}
		if adapter.calls != 1 || scalar(`SELECT CONCAT(desired_version,':',synced_version,':',newapi_channel_id) FROM channel_mappings WHERE id=?`, mapping.ID) != "2:2:99" || scalar(`SELECT COUNT(*) FROM `+remoteName+`.channels`) != "1" {
			t.Fatal("normal mirror identity/confirmation contract failed")
		}
		if scalar(`SELECT CONCAT(status,':',attempts,':',payload) FROM outbox_events WHERE aggregate_id=? AND status='dead_letter'`, mapping.ID) != before {
			t.Fatal("historical dead-letter changed")
		}
		if scalar(`SELECT COUNT(*) FROM channel_mirror_operations WHERE status='applied'`) != "1" {
			t.Fatal("missing durable operation")
		}
	})
	t.Run("unconfigured-and-unrelated-data-preserved", func(t *testing.T) {
		if scalar(`SELECT COUNT(*) FROM channel_mappings WHERE id=? AND channel_id IS NULL AND newapi_channel_id IS NULL AND synced_version IS NULL AND confirmed_mirror_operation_id IS NULL AND desired_version=1`, unbound) != "1" {
			t.Fatal("unconfigured mapping acquired fake identity")
		}
		after := map[string]string{}
		for table := range protected {
			after[table] = snapshot("SELECT * FROM " + table)
		}
		if !reflect.DeepEqual(protected, after) {
			t.Fatal("money/order/key sentinels changed")
		}
		if otherBefore != snapshot("SELECT * FROM upstream_channels WHERE id='"+other.ID+"'") {
			t.Fatal("other channel changed")
		}
		var audit string
		if e := db.QueryRow(`SELECT CAST(after_json AS CHAR) FROM audit_logs WHERE action='upstream_channel.adopt'`).Scan(&audit); e != nil {
			t.Fatal(e)
		}
		if strings.Contains(audit, "synthetic-only") || !strings.Contains(audit, "locked_full_projection_v2") {
			t.Fatal("audit leak or missing identity evidence")
		}
	})
	t.Run("adopted-channel-normal-writes-resume", func(t *testing.T) {
		current, e := repo.GetChannel(ctx, channel.ID)
		if e != nil {
			t.Fatal(e)
		}
		ci := channeladmin.ChannelInput{Name: current.Name, Provider: current.Provider, AdapterType: current.AdapterType, BaseURL: current.BaseURL, Settings: current.Settings, DefaultPriority: current.DefaultPriority, DefaultWeight: current.DefaultWeight, Status: current.Status}
		if _, e = service.Update(ctx, actor, channel.ID, current.DesiredVersion, ci, "接管后配置修改", "s57-ready-update"); e != nil {
			t.Fatal(e)
		}
		if _, e = service.RotateCredential(ctx, actor, channel.ID, current.Credential.Version, "updated-synthetic", "接管后凭据修改", "s57-ready-credential"); e != nil {
			t.Fatal(e)
		}
		var version uint64
		if e = db.QueryRow(`SELECT desired_version FROM channel_mappings WHERE id=?`, mapping.ID).Scan(&version); e != nil {
			t.Fatal(e)
		}
		mi := channeladmin.MappingInput{Model: "model-a", UpstreamModel: "upstream-a", Priority: 10, Weight: 2, CostRatio: "1.0000", Status: "active"}
		if _, e = service.UpdateMapping(ctx, actor, channel.ID, mapping.ID, version, mi, "接管后映射修改", "s57-ready-map-update"); e != nil {
			t.Fatal(e)
		}
		mi.Model = "model-b"
		otherModel, _ := billing.NewID()
		exec(db, `INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,cost_input_price,cost_output_price,cost_cache_hit_ratio,serving) VALUES(?,'model-b','Synthetic','cmcc','text','per_token',1,2,0.5,1,1,TRUE)`, otherModel)
		if _, e = service.CreateMapping(ctx, actor, channel.ID, mi, "接管后映射新增", "s57-ready-map-create"); e != nil {
			t.Fatal(e)
		}
		for table, hash := range protected {
			if snapshot("SELECT * FROM "+table) != hash {
				t.Fatalf("ready edits changed %s", table)
			}
		}
		if scalar(`SELECT CONCAT(status,':',attempts,':',payload) FROM outbox_events WHERE aggregate_id=? AND status='dead_letter'`, mapping.ID) != before {
			t.Fatal("ready edits replayed dead-letter")
		}
	})
	var uuid string
	_ = db.QueryRow(`SELECT @@server_uuid`).Scan(&uuid)
	hash := sha256.Sum256([]byte(uuid))
	t.Logf("isolated MySQL execution complete; server UUID SHA256=%s; synthetic adapter only, no real fork/provider requests", hex.EncodeToString(hash[:]))
}
