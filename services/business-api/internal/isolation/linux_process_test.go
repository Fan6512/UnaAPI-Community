package isolation

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	paymentmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	cachemysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/mysqlrepo"
	cacheredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/redisrepo"
	"github.com/redis/go-redis/v9"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

func killSelf() {
	p, e := os.FindProcess(os.Getpid())
	if e != nil {
		panic(e)
	}
	if e = p.Kill(); e != nil {
		panic(e)
	}
	select {}
}

type killBilled struct{ billing.RequestLogRepository }

func (*killBilled) MarkBilled(context.Context, string, time.Time) error { killSelf(); return nil }

func TestLinuxCrashHelper(t *testing.T) {
	phase := os.Getenv("UNA_D_PHASE")
	if phase == "" {
		t.Skip("subprocess helper only")
	}
	name := os.Getenv("UNA_D_DATABASE")
	if os.Getenv("GITHUB_ACTIONS") != "true" || !regexp.MustCompile(`^task_d_isolated_[0-9]+$`).MatchString(name) {
		t.Fatal("isolated Linux helper only")
	}
	db, e := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/"+name+"?parseTime=true&loc=UTC")
	must(t, e)
	defer db.Close()
	ctx := context.Background()
	now, e := time.Parse(time.RFC3339, os.Getenv("UNA_D_NOW"))
	must(t, e)
	switch phase {
	case "ingested":
		source, e := newapi.NewLogHTTPAdapter(newapi.LogHTTPAdapterConfig{BaseURL: os.Getenv("UNA_D_FAKE_URL"), MachineCredential: "task-d-fake-task-d-fake-task-d-fake-task-d-fake-", Timeout: time.Second})
		must(t, e)
		service, e := ingest.NewService(source, ingestmysql.New(db), ingest.Config{Overlap: time.Hour, PageSize: 10, HoldMaxRetry: 3, Now: func() time.Time { return now }})
		must(t, e)
		_, e = service.RunOnce(ctx)
		must(t, e)
		killSelf()
	case "debited":
		logs := billingmysql.New(db)
		rows, e := logs.ListByUser(ctx, strings.Repeat("a", 32), 100, nil)
		must(t, e)
		w, e := wallet.NewService(walletmysql.New(db))
		must(t, e)
		s, e := billing.NewSettlement(&killBilled{logs}, w)
		must(t, e)
		for _, row := range rows {
			if row.ID == os.Getenv("UNA_D_IDENTIFIER") {
				_, e = s.Settle(ctx, row)
				must(t, e)
			}
		}
		t.Fatal("missing kill boundary")
	case "paid", "credited":
		repo := paymentmysql.New(db)
		id := os.Getenv("UNA_D_IDENTIFIER")
		must(t, repo.MarkPaid(ctx, id, "tx-"+id, now, "{}", payment.MethodAlipay))
		if phase == "credited" {
			_, e = repo.CreditPaidOrder(ctx, payment.CreditPaidOrderCommand{OrderNo: id, At: now})
			must(t, e)
		}
		killSelf()
	default:
		t.Fatal("unknown phase")
	}
}
func TestRebuildAfterContainerRestart(t *testing.T) {
	if os.Getenv("UNA_TASK_D_ISOLATED") != "1" || os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("UNA_D_RESTART_PHASE") != "1" {
		t.Skip("GitHub Actions isolated restart only")
	}
	admin, e := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/?parseTime=true")
	must(t, e)
	defer admin.Close()
	var name string
	must(t, admin.QueryRow("SELECT SCHEMA_NAME FROM information_schema.schemata WHERE SCHEMA_NAME LIKE 'task_d_isolated_%' ORDER BY SCHEMA_NAME DESC LIMIT 1").Scan(&name))
	if !regexp.MustCompile(`^task_d_isolated_[0-9]+$`).MatchString(name) {
		t.Fatal("schema guard")
	}
	db, e := sql.Open("mysql", "root@tcp(127.0.0.1:33414)/"+name+"?parseTime=true")
	must(t, e)
	defer db.Close()
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:33415"})
	defer client.Close()
	ctx := context.Background()
	size, e := client.DBSize(ctx).Result()
	must(t, e)
	if size != 0 {
		t.Fatal("Redis restart should drop cache with persistence disabled")
	}
	rows, e := cachemysql.New(db).ListWalletSnapshots(ctx, "", 100)
	must(t, e)
	if len(rows) == 0 {
		t.Fatal("persistent MySQL wallets missing")
	}
	var inconsistent int
	must(t, db.QueryRow("SELECT COUNT(*) FROM payment_orders p LEFT JOIN transactions tr ON tr.transaction_no=CONCAT('payment:',p.order_no) LEFT JOIN payment_order_funds f ON f.order_id=p.id WHERE p.status='credited' AND (tr.id IS NULL OR f.order_id IS NULL OR tr.amount<>p.amount/100 OR f.credited_amount<>tr.amount)").Scan(&inconsistent))
	if inconsistent != 0 {
		t.Fatal("restart damaged payment facts")
	}
	must(t, db.QueryRow("SELECT COUNT(*) FROM request_logs r LEFT JOIN transactions tr ON tr.transaction_no=CONCAT('bill:',r.newapi_log_id) WHERE r.is_billed=1 AND r.cost>=0.00005 AND (tr.id IS NULL OR tr.amount<>-ROUND(r.cost,4))").Scan(&inconsistent))
	if inconsistent != 0 {
		t.Fatal("restart damaged billing facts")
	}
	cache := cacheredis.New(client, "task-d:", time.Minute)
	for _, row := range rows {
		_, e = cache.Apply(ctx, row, "restart")
		must(t, e)
		v, e := client.HGet(ctx, cache.Key(row.UserID), "balance").Result()
		must(t, e)
		if v != row.Balance {
			t.Fatal("rebuild mismatch")
		}
	}
	t.Log(fmt.Sprintf("container restarts retained %d wallet facts and reconstructed real Redis cache", len(rows)))
}
