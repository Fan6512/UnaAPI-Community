package isolation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
)

type interruptedMark struct{ billing.RequestLogRepository }

func (interruptedMark) MarkBilled(context.Context, string, time.Time) error {
	return errors.New("synthetic crash after committed wallet debit")
}

func TestRuntimeSafetyIsolatedMySQL(t *testing.T) {
	if os.Getenv("UNA_A_ISOLATED_MYSQL") != "1" {
		t.Skip("task-owned MySQL network namespace required")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("Linux isolated runtime required")
	}
	// Runner joins only the disposable MySQL container; no published host port.
	admin, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer admin.Close()
	name := fmt.Sprintf("una_a_runtime_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	must(t, err)
	defer admin.Exec("DROP DATABASE " + name)
	db, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/"+name+"?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer db.Close()
	db.SetMaxOpenConns(4)
	files, err := filepath.Glob("../../migrations/*.sql")
	must(t, err)
	if len(files) == 0 {
		t.Fatal("original migrations missing")
	}
	sort.Strings(files)
	for _, file := range files {
		raw, err := os.ReadFile(file)
		must(t, err)
		if _, err := db.Exec(string(raw)); err != nil {
			t.Fatalf("migration %s: %v", filepath.Base(file), err)
		}
	}
	ctx := context.Background()
	exec := func(q string, args ...any) { t.Helper(); _, err := db.Exec(q, args...); must(t, err) }
	for _, user := range []string{"a", "b"} {
		exec("INSERT INTO users(id,email,password_hash,provisioning_status) VALUES(?,?,?,'ready')", user, user+"@example.invalid", "synthetic")
		exec("INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES(?,?,0,0,1)", "wallet-"+user, user)
		exec("INSERT INTO api_keys(id,user_id,name,provision_operation_id,key_hash_secure,key_hash_lookup,hmac_version,newapi_token_id) VALUES(?,?,'synthetic',?,?,?,'v1',?)", "key-"+user, user, "operation-"+user, "synthetic", strings.Repeat(user, 64), user)
	}
	wallets, err := wallet.NewService(walletmysql.New(db))
	must(t, err)
	for _, user := range []string{"a", "b"} {
		_, err = wallets.CreditIneligible(ctx, wallet.WriteCommand{UserID: user, TransactionNo: "seed-" + user, Amount: 10000, FundingSource: wallet.FundingSourceOther})
		must(t, err)
	}
	logs := billingmysql.New(db)
	now := time.Now().UTC().Truncate(time.Second)
	log := func(id, source, user string, at time.Time) billing.RequestLog {
		return billing.RequestLog{ID: id, NewAPILogID: source, UserID: user, APIKeyID: "key-" + user, NewAPITokenID: user, Model: "synthetic", UpstreamModel: "synthetic", RequestType: billing.RequestChat, Status: billing.RequestSuccess, Cost: 100000, CreatedAt: at}
	}
	bad := log("bad", strings.Repeat("x", 61), "a", now.Add(-3*time.Second))
	later := log("later", "later", "a", now.Add(-2*time.Second))
	good := log("good", "good", "b", now.Add(-time.Second))
	for _, fact := range []billing.RequestLog{bad, later, good} {
		_, _, err = logs.InsertIdempotent(ctx, fact)
		must(t, err)
	}
	settler, err := billing.NewSettlement(interruptedMark{logs}, wallets)
	must(t, err)
	if _, _, err := settler.SettleUnbilled(ctx, 10); err == nil {
		t.Fatal("injected post-debit failure accepted")
	}
	// A new process retries the SQL queue and replays the already committed debit.
	settler, err = billing.NewSettlement(logs, wallets)
	must(t, err)
	if n, _, err := settler.SettleUnbilled(ctx, 10); n != 1 || !errors.Is(err, billing.ErrSettlementInvalidFact) {
		t.Fatalf("poisoned owner blocked healthy replay: %d %v", n, err)
	}
	var count int
	must(t, db.QueryRow("SELECT COUNT(*) FROM transactions WHERE transaction_no='bill:good'").Scan(&count))
	if count != 1 {
		t.Fatalf("duplicate charge: %d", count)
	}
	var amount string
	must(t, db.QueryRow("SELECT balance FROM wallets WHERE user_id='b'").Scan(&amount))
	if amount != "0.9000" {
		t.Fatalf("unexpected balance: %s", amount)
	}
	must(t, db.QueryRow("SELECT COUNT(*) FROM request_logs WHERE user_id='a' AND is_billed=TRUE").Scan(&count))
	if count != 0 {
		t.Fatal("same-user later fact advanced past poisoned head")
	}
	repo := ingestmysql.New(db)
	changed := good
	changed.RequestType = billing.RequestOther
	if _, err := repo.StoreResolved(ctx, changed, now); !errors.Is(err, ingest.ErrSourceDrift) {
		t.Fatalf("source conflict accepted: %v", err)
	}
	row := ingest.RawRow{ID: "good", TokenID: "b", UpstreamModel: "synthetic", RequestPath: "/v1/other", Status: billing.RequestSuccess, CreatedAt: good.CreatedAt}
	must(t, repo.RecordSourceFailure(ctx, "source_drift", &row, now))
	var requestType string
	must(t, db.QueryRow("SELECT request_type FROM request_logs WHERE id='good'").Scan(&requestType))
	if requestType != "chat" {
		t.Fatal("source conflict overwrote accepted history")
	}
	must(t, db.QueryRow("SELECT COUNT(*) FROM audit_logs WHERE action='billing.ingest.finding'").Scan(&count))
	if count != 1 {
		t.Fatal("source conflict evidence missing")
	}
	t.Logf("MySQL original migrations=%d; unique debit, poisoned-owner ordering, committed-debit retry, immutable source conflict and audit verified", len(files))
}
