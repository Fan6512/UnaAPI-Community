package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

func TestConfirmMirrorSyncOnIsolatedMySQL(t *testing.T) {
	dsn := os.Getenv("S1_ISOLATED_MYSQL_DSN")
	if dsn == "" {
		t.Skip("S1_ISOLATED_MYSQL_DSN is not configured")
	}
	config, err := mysqlDriver.ParseDSN(dsn)
	if err != nil || config.Net != "tcp" || config.Addr != "127.0.0.1:33317" || config.DBName != "s1_one_shot" {
		t.Fatal("integration DSN must target isolated loopback s1_one_shot on port 33317")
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
	if _, err := db.ExecContext(ctx, `CREATE TABLE upstream_channels (id CHAR(32) PRIMARY KEY, desired_version BIGINT UNSIGNED NOT NULL, synced_version BIGINT UNSIGNED NULL) ENGINE=InnoDB`); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE upstream_channels")
	if _, err := db.ExecContext(ctx, `CREATE TABLE channel_mappings (id CHAR(32) PRIMARY KEY, channel_id CHAR(32) NOT NULL, desired_version BIGINT UNSIGNED NOT NULL, synced_version BIGINT UNSIGNED NULL, newapi_channel_id BIGINT UNSIGNED NULL) ENGINE=InnoDB`); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE channel_mappings")
	channelID := "0835b941e888c0499d532bb5e5261bcd"
	mappingID := "6656c741de90585cdb6ef9584d69be7f"
	if _, err := db.ExecContext(ctx, `INSERT INTO upstream_channels(id,desired_version) VALUES(?,1)`, channelID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO channel_mappings(id,channel_id,desired_version) VALUES(?,?,1)`, mappingID, channelID); err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	for i := 0; i < 2; i++ {
		if err := repo.ConfirmMirrorSync(ctx, mappingID, 1, 1, 99); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.ConfirmMirrorSync(ctx, mappingID, 1, 1, 100); !errors.Is(err, billing.ErrVersionConflict) {
		t.Fatalf("different NewAPI channel accepted: %v", err)
	}
	var mappingDesired, mappingSynced, mirrorChannelID, channelDesired, channelSynced uint64
	if err := db.QueryRowContext(ctx, `SELECT desired_version,synced_version,newapi_channel_id FROM channel_mappings WHERE id=?`, mappingID).Scan(&mappingDesired, &mappingSynced, &mirrorChannelID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT desired_version,synced_version FROM upstream_channels WHERE id=?`, channelID).Scan(&channelDesired, &channelSynced); err != nil {
		t.Fatal(err)
	}
	if mappingDesired != 1 || mappingSynced != 1 || mirrorChannelID != 99 || channelDesired != 1 || channelSynced != 1 {
		t.Fatalf("mapping desired/synced=%d/%d mirror=%d channel desired/synced=%d/%d", mappingDesired, mappingSynced, mirrorChannelID, channelDesired, channelSynced)
	}
}

func TestMirrorApplyAndConfirmAcrossIsolatedDatabases(t *testing.T) {
	dsn, baseURL, token := os.Getenv("S1_ISOLATED_MYSQL_DSN"), os.Getenv("S1_ISOLATED_NEWAPI_URL"), os.Getenv("UNA_INTERNAL_PROVISION_TOKEN")
	if dsn == "" || baseURL == "" || token == "" {
		t.Skip("isolated MySQL and NewAPI are not configured")
	}
	config, err := mysqlDriver.ParseDSN(dsn)
	if err != nil || config.Net != "tcp" || config.Addr != "127.0.0.1:33317" || config.DBName != "s1_one_shot" || baseURL != "http://unaapi-s1c-newapi:3000" {
		t.Fatal("integration endpoints must be the isolated S1-C MySQL and NewAPI")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, `CREATE TABLE upstream_channels (id CHAR(32) PRIMARY KEY, desired_version BIGINT UNSIGNED NOT NULL, synced_version BIGINT UNSIGNED NULL) ENGINE=InnoDB`); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE upstream_channels")
	if _, err := db.ExecContext(ctx, `CREATE TABLE channel_mappings (id CHAR(32) PRIMARY KEY, channel_id CHAR(32) NOT NULL, desired_version BIGINT UNSIGNED NOT NULL, synced_version BIGINT UNSIGNED NULL, newapi_channel_id BIGINT UNSIGNED NULL) ENGINE=InnoDB`); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE channel_mappings")
	channelID, mappingID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if _, err := db.ExecContext(ctx, `INSERT INTO upstream_channels(id,desired_version) VALUES(?,1)`, channelID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO channel_mappings(id,channel_id,desired_version) VALUES(?,?,1)`, mappingID, channelID); err != nil {
		t.Fatal(err)
	}
	adapter, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: baseURL, MachineCredential: token})
	if err != nil {
		t.Fatal(err)
	}
	command := newapi.ApplyChannelCommand{MappingID: mappingID, Model: "deepseek-v4-flash-0731", DesiredVersion: 1, ChannelDesiredVersion: 1, ChannelName: "S1-C isolated", Provider: "cmcc", AdapterType: "openai-compatible", BaseURL: "https://example.com", Settings: json.RawMessage(`{"group":"default"}`), Credential: "isolated-fake-credential", UpstreamModel: "deepseek-v4-flash-0731", Priority: 100, Weight: 1, CostRatio: "1.0000", Enabled: true}
	first, err := adapter.ApplyChannel(ctx, command)
	if err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	if err := repo.ConfirmMirrorSync(ctx, mappingID, 1, 2, first.ChannelID); !errors.Is(err, billing.ErrVersionConflict) {
		t.Fatalf("expected pre-confirm version conflict, got %v", err)
	}
	var synced sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT synced_version FROM channel_mappings WHERE id=?`, mappingID).Scan(&synced); err != nil || synced.Valid {
		t.Fatalf("failed confirm changed mapping: synced=%v err=%v", synced, err)
	}
	second, err := adapter.ApplyChannel(ctx, command)
	if err != nil || second.ChannelID != first.ChannelID {
		t.Fatalf("retry did not reuse NewAPI channel: first=%d second=%d err=%v", first.ChannelID, second.ChannelID, err)
	}
	for i := 0; i < 2; i++ {
		if err := repo.ConfirmMirrorSync(ctx, mappingID, 1, 1, first.ChannelID); err != nil {
			t.Fatalf("confirm %d: %v", i, err)
		}
	}
	if err := repo.ConfirmMirrorSync(ctx, mappingID, 1, 1, first.ChannelID+1); !errors.Is(err, billing.ErrVersionConflict) {
		t.Fatalf("different channel ID accepted: %v", err)
	}
	var mappingSynced, upstreamSynced uint64
	if err := db.QueryRowContext(ctx, `SELECT synced_version FROM channel_mappings WHERE id=?`, mappingID).Scan(&mappingSynced); err != nil || mappingSynced != 1 {
		t.Fatalf("mapping synced=%d err=%v", mappingSynced, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT synced_version FROM upstream_channels WHERE id=?`, channelID).Scan(&upstreamSynced); err != nil || upstreamSynced != 1 {
		t.Fatalf("upstream synced=%d err=%v", upstreamSynced, err)
	}
	var channels, mirrors, mirrorChannelID int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM new_api.channels`).Scan(&channels); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*),MAX(channel_id) FROM new_api.una_channel_mirrors WHERE mapping_id=?`, mappingID).Scan(&mirrors, &mirrorChannelID); err != nil || channels != 1 || mirrors != 1 || uint64(mirrorChannelID) != first.ChannelID {
		t.Fatalf("cross-DB channels=%d mirrors=%d channel=%d want=%d err=%v", channels, mirrors, mirrorChannelID, first.ChannelID, err)
	}
}
