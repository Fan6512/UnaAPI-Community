package metrics

import (
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	_ "github.com/go-sql-driver/mysql"
)

func TestCollectorTracksRouteAndError(t *testing.T) {
	c := NewCollector()
	c.Observe("/api/v1/test", 200, 2*time.Millisecond)
	c.ObserveContext(nil, "/api/v1/test", errors.New("failed"), time.Millisecond)
	snapshot := c.Snapshot()["/api/v1/test"]
	if snapshot.Requests != 2 || snapshot.Errors != 1 || snapshot.MaxNanos == 0 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
}

func TestResourceSnapshotProviderIncludesPoolStatsWithoutConnectionDetails(t *testing.T) {
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(9)

	snapshot := NewResourceSnapshotProvider(db)()
	if snapshot.Goroutines < 1 || snapshot.HeapAllocBytes == 0 || snapshot.MySQLConnection == nil {
		t.Fatalf("resource snapshot missing process or pool values: %+v", snapshot)
	}
	if snapshot.MySQLConnection.MaxOpenConnections != 9 {
		t.Fatalf("max open connections: %+v", snapshot.MySQLConnection)
	}
}

func TestResourceSnapshotProviderReportsLiveMySQLPool(t *testing.T) {
	dsn := os.Getenv("UNA_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("UNA_TEST_MYSQL_DSN is not configured")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(2)
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	var one int
	if err := db.QueryRow("SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("mysql query: result=%d err=%v", one, err)
	}

	snapshot := NewResourceSnapshotProvider(db)()
	if snapshot.MySQLConnection == nil || snapshot.MySQLConnection.MaxOpenConnections != 2 || snapshot.MySQLConnection.OpenConnections < 1 {
		t.Fatalf("live mysql pool snapshot: %+v", snapshot.MySQLConnection)
	}
}

func TestCollectorTracksTTFTTokensAndAggregateTPS(t *testing.T) {
	c := NewCollector()
	c.ObserveUsage("/v1/chat", 200, 2*time.Second, 250*time.Millisecond, 10)
	c.ObserveUsage("/v1/chat", 200, 1*time.Second, 100*time.Millisecond, 5)

	snapshot := c.Snapshot()["/v1/chat"]
	if snapshot.TTFTTotalNanos != uint64(350*time.Millisecond) || snapshot.TTFTMaxNanos != uint64(250*time.Millisecond) {
		t.Fatalf("unexpected TTFT contract: %+v", snapshot)
	}
	if snapshot.OutputTokens != 15 || snapshot.ThroughputTPS != 5 {
		t.Fatalf("unexpected throughput contract: %+v", snapshot)
	}
}

func TestCollectorIgnoresNonPositiveTTFT(t *testing.T) {
	c := NewCollector()
	c.ObserveUsage("/v1/chat", 200, time.Second, 0, 2)
	snapshot := c.Snapshot()["/v1/chat"]
	if snapshot.TTFTTotalNanos != 0 || snapshot.TTFTMaxNanos != 0 {
		t.Fatalf("non-positive TTFT must be omitted: %+v", snapshot)
	}
}
