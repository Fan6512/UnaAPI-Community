package isolation

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
)

func TestP2BImageSchemaUpgradePreservesLegacyEvidenceAndTextZero(t *testing.T) {
	if os.Getenv("UNA_AB_ISOLATED") != "1" {
		t.Skip("requires task-owned isolated MySQL")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("Linux required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	admin, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer admin.Close()
	name := fmt.Sprintf("una_p2b_upgrade_%d", time.Now().UnixNano())
	_, err = admin.ExecContext(ctx, "CREATE DATABASE "+name)
	must(t, err)
	db, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/"+name+"?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer db.Close()
	exec := func(q string, args ...any) { t.Helper(); _, e := db.ExecContext(ctx, q, args...); must(t, e) }
	at := time.Date(2026, 10, 23, 1, 2, 3, 0, time.UTC)
	before := map[string][32]byte{}
	seeded := false
	files, err := filepath.Glob("../../migrations/*.sql")
	must(t, err)
	sort.Strings(files)
	for _, file := range files {
		if filepath.Base(file) == "0037_image_contract_pending.sql" {
			exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES('upgrade-user','upgrade@example.invalid','synthetic','user','active','ready')")
			exec("INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id) VALUES('upgrade-key','upgrade-user','synthetic','upgrade-key','55')")
			exec("INSERT INTO request_logs(id,newapi_log_id,user_id,api_key_id,model,request_type,status,cost,image_count,created_at) VALUES('upgrade-text','upgrade-text','upgrade-user','upgrade-key','text','chat','failed',0,0,?)", at)
			for _, id := range []string{"upgrade-pending", "upgrade-dead"} {
				payload, e := ingest.RedactLogRow(ingest.RawRow{ID: id, CreatedAt: at, TokenID: "55", UpstreamModel: "legacy-any-image", RequestPath: "/v1/images/generations", Status: billing.RequestTimeout})
				must(t, e)
				var dead any
				if id == "upgrade-dead" {
					dead = at
				}
				exec("INSERT INTO billing_ingest_hold(id,newapi_log_id,reason_code,redacted_payload,attempt_count,next_retry_at,dead_lettered_at,created_at,updated_at) VALUES(?,?,'capabilities_missing',?,2,?,?,?,?)", id, id, payload, at.Add(time.Hour), dead, at, at)
				var stored []byte
				must(t, db.QueryRowContext(ctx, "SELECT redacted_payload FROM billing_ingest_hold WHERE id=?", id).Scan(&stored))
				before[id] = sha256.Sum256(stored)
			}
			seeded = true
		}
		raw, e := os.ReadFile(file)
		must(t, e)
		exec(string(raw))
	}
	if !seeded {
		t.Fatal("upgrade boundary missing")
	}
	for id, hash := range before {
		var raw []byte
		var reason string
		var attempts int
		var next, dead, resolved sql.NullTime
		var created, updated time.Time
		must(t, db.QueryRowContext(ctx, "SELECT redacted_payload,reason_code,attempt_count,next_retry_at,dead_lettered_at,resolved_at,created_at,updated_at FROM billing_ingest_hold WHERE id=?", id).Scan(&raw, &reason, &attempts, &next, &dead, &resolved, &created, &updated))
		if sha256.Sum256(raw) != hash || reason != "capabilities_missing" || attempts != 2 || !next.Valid || !next.Time.Equal(at.Add(time.Hour)) || dead.Valid != (id == "upgrade-dead") || resolved.Valid || !created.Equal(at) || !updated.Equal(at) {
			t.Fatalf("upgrade changed %s", id)
		}
	}
	var snapshotNull bool
	must(t, db.QueryRowContext(ctx, "SELECT image_billing_snapshot IS NULL FROM request_logs WHERE id='upgrade-text'").Scan(&snapshotNull))
	if !snapshotNull {
		t.Fatal("legacy text snapshot backfilled")
	}
	logs := billingmysql.New(db)
	text, err := logs.GetAdminRequest(ctx, "upgrade-text")
	must(t, err)
	must(t, text.Validate())
	wallets, err := wallet.NewService(walletmysql.New(db))
	must(t, err)
	settler, err := billing.NewSettlement(logs, wallets)
	must(t, err)
	result, err := settler.Settle(ctx, text)
	must(t, err)
	if result.Charged != 0 {
		t.Fatal("legal legacy text zero charged")
	}
	var txs int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions").Scan(&txs))
	if txs != 0 {
		t.Fatal("zero text touched wallet")
	}
	t.Logf("0036 main ->0037->0038->0039 upgrade preserved legacy payload hashes, attempt_count, next_retry_at, dead_lettered_at, created/updated times; text audit image_count=0 remains legal zero; database=%s", name)
}
