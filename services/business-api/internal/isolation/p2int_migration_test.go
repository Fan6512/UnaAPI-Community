package isolation

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	paymentmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/mysqlrepo"
)

// 使用实际迁移命令验证最终发布顺序，不复制迁移执行器逻辑。
func TestP2INTFinalMigrationsFreshAndMainUpgrade(t *testing.T) {
	if os.Getenv("UNA_AB_ISOLATED") != "1" {
		t.Skip("requires task-owned isolated MySQL")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("Linux required")
	}
	binary := os.Getenv("P2INT_MIGRATOR_BINARY")
	if !filepath.IsAbs(binary) {
		t.Fatal("P2INT_MIGRATOR_BINARY must identify the compiled cmd/migrate")
	}
	files, err := filepath.Glob("../../migrations/*.sql")
	must(t, err)
	sort.Strings(files)
	wantTail := []string{"0036_persistent_recharge_code.sql", "0037_image_contract_pending.sql", "0038_image_billing_snapshot.sql", "0039_request_price_identity.sql", "0040_image_api_reservations.sql", "0041_image_api_commercial_contract.sql"}
	var tail []string
	for _, file := range files {
		if filepath.Base(file) >= "0036" {
			tail = append(tail, filepath.Base(file))
		}
	}
	if !reflect.DeepEqual(tail, wantTail) {
		t.Fatalf("final migration sequence got %v want %v", tail, wantTail)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	admin, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer admin.Close()
	for _, upgrade := range []bool{false, true} {
		t.Run(fmt.Sprintf("main_upgrade_%v", upgrade), func(t *testing.T) {
			name := fmt.Sprintf("una_p2int_migration_%d", time.Now().UnixNano())
			_, err := admin.ExecContext(ctx, "CREATE DATABASE "+name)
			must(t, err)
			dsn := "root@tcp(127.0.0.1:3306)/" + name + "?multiStatements=true&parseTime=true&loc=UTC"
			db, err := sql.Open("mysql", dsn)
			must(t, err)
			defer db.Close()
			run := func(dir string) string {
				t.Helper()
				cmd := exec.CommandContext(ctx, binary, "-dir", dir)
				cmd.Env = append(os.Environ(), "MYSQL_DSN="+dsn)
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("migrator: %v\n%s", err, out)
				}
				t.Logf("database=%s\n%s", name, out)
				return string(out)
			}
			var before map[string]p2intRows
			existingMigrations := map[string]bool{}
			if upgrade {
				mainDir := os.Getenv("MAIN_MIGRATIONS_DIR")
				if !filepath.IsAbs(mainDir) {
					t.Fatal("MAIN_MIGRATIONS_DIR must identify migrations extracted from the fixed main SHA")
				}
				baseFiles, err := filepath.Glob(filepath.Join(mainDir, "*.sql"))
				must(t, err)
				for _, file := range baseFiles {
					existingMigrations[filepath.Base(file)] = true
				}
				run(mainDir)
				p2intSeedMain(t, ctx, db)
				before = map[string]p2intRows{}
				if existingMigrations["0040_image_api_reservations.sql"] {
					_, err := db.ExecContext(ctx, "INSERT INTO image_api_reservations(request_id,user_id,api_key_id,token_id,body_digest,state,created_at,updated_at) VALUES(REPEAT('a',32),'int-user','int-key','55',REPEAT('c',64),'hold',UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))")
					must(t, err)
					before["image_api_reservations"] = p2intReadRows(t, db, "image_api_reservations", nil)
				}
				for _, table := range []string{"users", "api_keys", "wallets", "payment_orders", "recharge_codes", "payment_order_funds", "transactions", "outbox_events", "billing_ingest_hold", "request_logs"} {
					before[table] = p2intReadRows(t, db, table, nil)
				}
			}
			first := run("../../migrations")
			for _, name := range wantTail {
				verb := "applied"
				if existingMigrations[name] {
					verb = "skip"
				}
				if !strings.Contains(first, verb+" migration "+name) {
					t.Fatalf("missing %s %s", verb, name)
				}
			}
			for table, previous := range before {
				if after := p2intReadRows(t, db, table, previous.columns); after.hash != previous.hash {
					t.Fatalf("migration changed retained %s rows", table)
				}
			}
			p2intAssertSchema(t, db)
			versions := p2intReadRows(t, db, "schema_migrations", nil)
			second := run("../../migrations")
			if strings.Contains(second, "applied migration") || strings.Count(second, "skip migration ") != len(files) {
				t.Fatal("rerun did not skip every exact filename")
			}
			if after := p2intReadRows(t, db, "schema_migrations", versions.columns); after.hash != versions.hash {
				t.Fatal("rerun changed migration identities or applied_at")
			}
			t.Logf("fresh=%v: exact filenames, schema, retained complete rows and rerun verified; database=%s", !upgrade, name)
		})
	}
}

func p2intSeedMain(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	execute := func(q string, args ...any) { t.Helper(); _, err := db.ExecContext(ctx, q, args...); must(t, err) }
	execute("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES('int-user','int@synthetic.invalid','synthetic','user','active','ready')")
	execute("INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES('int-wallet','int-user',0,0,1)")
	execute("INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id) VALUES('int-key','int-user','synthetic','int-key','55')")
	execute("INSERT INTO recharge_codes(id,user_id,code,status) VALUES('int-code','int-user','IntCode12345','active')")
	at := time.Date(2026, 10, 26, 1, 2, 3, 123456000, time.UTC)
	repo := paymentmysql.New(db)
	for _, kind := range []string{"recharge", "recharge_code"} {
		o := payment.Order{ID: "int-" + kind, UserID: "int-user", OrderNo: "int-" + kind, PaymentMethod: payment.MethodAlipay, PaymentChannel: payment.ChannelAlipayMain, Amount: 1234, Status: payment.StatusPending, ExpireAt: at.Add(time.Hour), CreatedAt: at, UpdatedAt: at, BusinessType: kind}
		if kind == "recharge_code" {
			o.RechargeCodeID, o.PublicTokenHash = "int-code", strings.Repeat("a", 64)
		}
		must(t, repo.Create(ctx, o))
		must(t, repo.MarkPaid(ctx, o.OrderNo, "synthetic:"+kind, at, "", payment.MethodAlipay))
		_, err := repo.CreditPaidOrder(ctx, payment.CreditPaidOrderCommand{OrderNo: o.OrderNo, At: at})
		must(t, err)
	}
	var balance string
	var transactions, funds int
	must(t, db.QueryRow("SELECT balance FROM wallets WHERE id='int-wallet'").Scan(&balance))
	must(t, db.QueryRow("SELECT COUNT(*) FROM transactions WHERE user_id='int-user'").Scan(&transactions))
	must(t, db.QueryRow("SELECT COUNT(*) FROM payment_order_funds WHERE user_id='int-user'").Scan(&funds))
	if balance != "24.6800" || transactions != 2 || funds != 1 {
		t.Fatalf("main fixture balance=%s transactions=%d funds=%d", balance, transactions, funds)
	}
	execute("INSERT INTO request_logs(id,newapi_log_id,user_id,api_key_id,model,request_type,status,cost,image_count,created_at) VALUES('int-text','int-text','int-user','int-key','text','chat','failed',0,0,?)", at)
	for _, dead := range []bool{false, true} {
		var deadAt any
		if dead {
			deadAt = at
		}
		id := fmt.Sprintf("int-hold-%v", dead)
		execute("INSERT INTO billing_ingest_hold(id,newapi_log_id,reason_code,redacted_payload,attempt_count,next_retry_at,dead_lettered_at,created_at,updated_at) VALUES(?,?,'capabilities_missing',?,2,?,?,?,?)", id, id, `{"fixture":"legacy-image","image_count":2}`, at.Add(time.Hour), deadAt, at, at)
	}
}

type p2intRows struct {
	columns []string
	hash    [32]byte
}

// 复用升级前列集合，逐值保留包括 NULL、精确金额、时间、载荷及账务关联的证据。
func p2intReadRows(t *testing.T, db *sql.DB, table string, columns []string) p2intRows {
	t.Helper()
	projection := "*"
	if columns != nil {
		projection = "`" + strings.Join(columns, "`,`") + "`"
	}
	rows, err := db.Query("SELECT " + projection + " FROM `" + table + "`")
	must(t, err)
	defer rows.Close()
	columns, err = rows.Columns()
	must(t, err)
	var encoded []string
	for rows.Next() {
		values := make([]sql.RawBytes, len(columns))
		args := make([]any, len(columns))
		for i := range values {
			args[i] = &values[i]
		}
		must(t, rows.Scan(args...))
		raw, err := json.Marshal(values)
		must(t, err)
		encoded = append(encoded, string(raw))
	}
	must(t, rows.Err())
	sort.Strings(encoded)
	return p2intRows{columns: columns, hash: sha256.Sum256([]byte(strings.Join(encoded, "\n")))}
}

func p2intAssertSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, field := range [][2]string{{"model_pricing", "sales_policy"}, {"model_pricing", "active_price_operation_id"}, {"admin_command_receipts", "operation_context"}, {"channel_mirror_operations", "execution_snapshot"}, {"request_logs", "request_price_snapshot"}, {"request_logs", "image_billing_snapshot"}} {
		table, column := field[0], field[1]
		var count int
		must(t, db.QueryRow("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=? AND column_name=? AND is_nullable='YES'", table, column).Scan(&count))
		if count != 1 {
			t.Fatalf("missing unique nullable column %s.%s", table, column)
		}
	}
	var count int
	must(t, db.QueryRow("SELECT COUNT(*) FROM information_schema.referential_constraints WHERE constraint_schema=DATABASE() AND constraint_name='fk_pricing_active_operation' AND table_name='model_pricing' AND referenced_table_name='admin_command_receipts' AND delete_rule='RESTRICT'").Scan(&count))
	if count != 1 {
		t.Fatal("price identity FK missing")
	}
	var reason string
	must(t, db.QueryRow("SELECT column_type FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='billing_ingest_hold' AND column_name='reason_code'").Scan(&reason))
	if !strings.Contains(reason, "'image_contract_pending'") {
		t.Fatal("image Hold reason missing")
	}
	must(t, db.QueryRow("SELECT COUNT(*) FROM image_request_bindings").Scan(&count))
	if count != 0 {
		t.Fatal("historical bindings backfilled")
	}
	must(t, db.QueryRow("SELECT COUNT(*) FROM request_logs WHERE image_billing_snapshot IS NOT NULL OR request_price_snapshot IS NOT NULL").Scan(&count))
	if count != 0 {
		t.Fatal("historical request snapshots backfilled")
	}
}
