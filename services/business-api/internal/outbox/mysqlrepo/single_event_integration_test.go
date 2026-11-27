package mysqlrepo

import (
	"context"
	"database/sql"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

func TestExactClaimOnIsolatedMySQL(t *testing.T) {
	dsn := os.Getenv("S1_ISOLATED_MYSQL_DSN")
	if dsn == "" {
		t.Skip("S1_ISOLATED_MYSQL_DSN is not configured")
	}
	config, err := mysqlDriver.ParseDSN(dsn)
	if err != nil || config.Net != "tcp" || config.Addr != "127.0.0.1:33317" || config.DBName != "s1_one_shot" {
		t.Fatal("integration DSN must target the isolated loopback s1_one_shot database on port 33317")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `CREATE TABLE outbox_events (
id CHAR(32) PRIMARY KEY, aggregate_type VARCHAR(50) NOT NULL, aggregate_id CHAR(32) NOT NULL,
event_type VARCHAR(100) NOT NULL, payload JSON NOT NULL,
status ENUM('pending','processing','retry','completed','dead_letter') NOT NULL DEFAULT 'pending',
attempts INT UNSIGNED NOT NULL DEFAULT 0, available_at TIMESTAMP NOT NULL,
locked_at TIMESTAMP NULL, locked_by VARCHAR(100) NULL, processed_at TIMESTAMP NULL,
last_error VARCHAR(1000) NULL, created_at TIMESTAMP NOT NULL,
KEY idx_outbox_event_dispatch (event_type,status,available_at,created_at)
) ENGINE=InnoDB`)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE outbox_events")
	at := time.Now().UTC().Add(-time.Minute)
	for _, item := range []struct{ id, kind, state string }{
		{"0095b9450d770c9cd9633a763ddd6d2b", "billing.channel_mirror.requested", "pending"},
		{"11111111111111111111111111111111", "wallet.balance.changed", "pending"},
		{"22222222222222222222222222222222", "wallet.balance.changed", "pending"},
		{"33333333333333333333333333333333", "wallet.balance.changed", "pending"},
		{"44444444444444444444444444444444", "wallet.balance.changed", "pending"},
		{"bed8e17c2a2a5df6918e0ced9bc44f45", "billing.channel_mirror.requested", "dead_letter"},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,created_at) VALUES(?,?,?,?,?,?,?,?,?)`, item.id, "channel_mapping", item.id, item.kind, []byte(`{}`), item.state, 0, at, at); err != nil {
			t.Fatal(err)
		}
	}
	request := outbox.ClaimRequest{EventTypes: []string{"billing.channel_mirror.requested"}, EventID: "0095b9450d770c9cd9633a763ddd6d2b", WorkerID: "once", Limit: 1, Now: time.Now().UTC(), LockBefore: time.Now().UTC().Add(-30 * time.Second)}
	var wg sync.WaitGroup
	counts := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			events, claimErr := New(db).Claim(ctx, request)
			if claimErr != nil {
				t.Error(claimErr)
				return
			}
			counts <- len(events)
		}()
	}
	wg.Wait()
	close(counts)
	total := 0
	for count := range counts {
		total += count
	}
	if total != 1 {
		t.Fatalf("concurrent claims=%d, want 1", total)
	}
	var changed int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox_events WHERE status='processing' AND attempts=1 AND id=?`, request.EventID).Scan(&changed); err != nil || changed != 1 {
		t.Fatalf("target state count=%d err=%v", changed, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox_events WHERE id<>? AND attempts=0 AND status IN ('pending','dead_letter')`, request.EventID).Scan(&changed); err != nil || changed != 5 {
		t.Fatalf("unrelated state count=%d err=%v", changed, err)
	}
	wrong := request
	wrong.EventID = "11111111111111111111111111111111"
	if events, err := New(db).Claim(ctx, wrong); err != nil || len(events) != 0 {
		t.Fatalf("wrong type claimed: events=%d err=%v", len(events), err)
	}
	wrong.EventID = "bed8e17c2a2a5df6918e0ced9bc44f45"
	if events, err := New(db).Claim(ctx, wrong); err != nil || len(events) != 0 {
		t.Fatalf("dead letter claimed: events=%d err=%v", len(events), err)
	}
}
