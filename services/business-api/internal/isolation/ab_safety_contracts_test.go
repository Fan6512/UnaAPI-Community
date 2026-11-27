package isolation

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
)

func verifyABRealForkEmptySource(t *testing.T, ctx context.Context, businessDB, forkDB *sql.DB, baseURL, credential string) {
	t.Helper()
	t.Run("real_fork_known_empty_initialization", func(t *testing.T) {
		var count int
		must(t, forkDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM logs WHERE type=2").Scan(&count))
		if count != 0 {
			t.Fatal("this single real-fork test requires a fresh task-only source DB; never clear existing history")
		}
		source, err := newapi.NewLogHTTPAdapter(newapi.LogHTTPAdapterConfig{BaseURL: baseURL, MachineCredential: credential})
		must(t, err)
		now := time.Now().UTC().Truncate(time.Second).Add(2 * time.Second)
		page, err := source.ListBillingLogs(ctx, ingest.PageRequest{Start: now.Add(-24 * time.Hour), End: now, Limit: 1})
		must(t, err)
		if !page.HistoryKnown || page.HistoryStart != nil || len(page.Rows) != 0 || page.HasMore {
			t.Fatalf("actual fork did not prove an empty source: %+v", page)
		}
		repository := ingestmysql.New(businessDB)
		const sourceName = "ab-known-empty"
		service, err := ingest.NewService(source, repository, ingest.Config{SourceName: sourceName, Overlap: 5 * time.Minute, PageSize: 100, HoldMaxRetry: 5, Now: func() time.Time { return now }})
		must(t, err)
		queries := []string{"SELECT * FROM request_logs ORDER BY id", "SELECT * FROM billing_ingest_hold ORDER BY id", "SELECT * FROM transactions ORDER BY id", "SELECT * FROM wallets ORDER BY id"}
		before := abSQLSnapshot(t, ctx, businessDB, queries)
		report, err := service.RunOnce(ctx)
		must(t, err)
		state, err := repository.ReadState(ctx, sourceName)
		must(t, err)
		if report.Fetched != 0 || state.Watermark != nil || state.LastSuccess == nil || !state.LastSuccess.Equal(now) || state.LastSweep == nil || abSQLSnapshot(t, ctx, businessDB, queries) != before {
			t.Fatalf("empty initialization changed facts/funds or failed to initialize: report=%+v state=%+v", report, state)
		}
		t.Logf("actual fork empty source proof; initialized last_success=%s; request/hold/funds unchanged=%s", state.LastSuccess.Format(time.RFC3339), before)
	})
}

func verifyABRealForkSafety(t *testing.T, ctx context.Context, businessDB, forkDB *sql.DB, adapter *newapi.ChannelHTTPAdapter, source *newapi.LogHTTPAdapter, command newapi.ApplyChannelCommand, channelID uint64, tokenID string) {
	t.Helper()
	// Positive convergence is already asserted. Advance only the remote fixture for negative protocol probes.
	// Its intentional version difference is not a Business convergence claim.
	command.DesiredVersion++
	pricing := *command.ExecutionPricing
	pricing.Version++
	command.ExecutionPricing = &pricing
	applied, err := adapter.ApplyChannel(ctx, command)
	must(t, err)
	if applied.ChannelID != channelID {
		t.Fatal("valid newer mapping changed physical channel identity")
	}
	forkSnapshot := func() string {
		return abSQLSnapshot(t, ctx, forkDB, []string{
			"SELECT * FROM options ORDER BY `key`",
			"SELECT * FROM una_channel_mirrors ORDER BY id",
			"SELECT id,type,`key`,name,base_url,models,model_mapping,status,weight,priority,`group`,other_info FROM channels ORDER BY id",
			"SELECT * FROM abilities ORDER BY channel_id,model,`group`",
		})
	}
	for _, name := range []string{"stale_mapping_newer_price", "channel_identity", "mapping_ownership", "channel_version", "credential", "fingerprint"} {
		t.Run("real_fork_"+name, func(t *testing.T) {
			bad := command
			price := pricing
			bad.ExecutionPricing = &price
			switch name {
			case "stale_mapping_newer_price":
				bad.DesiredVersion--
				price.Version++
				price.ModelRatio = "9"
			case "channel_identity":
				wrong := channelID + 1000000
				bad.ChannelID = &wrong
			case "mapping_ownership":
				bad.MappingID += "-other"
				bad.ChannelID = &channelID
			case "channel_version":
				bad.ChannelDesiredVersion++
			case "credential":
				bad.Credential = "synthetic-conflicting-credential"
			case "fingerprint":
				bad.UpstreamModel = "synthetic-conflicting-upstream"
			}
			before := forkSnapshot()
			if _, err := adapter.ApplyChannel(ctx, bad); !errors.Is(err, newapi.ErrConflict) {
				t.Fatalf("expected actual fork HTTP409, got %v", err)
			}
			if after := forkSnapshot(); after != before {
				t.Fatalf("rejected fork command changed pricing/receipt/mirror/channel/abilities: %s -> %s", before, after)
			}
			t.Logf("actual fork HTTP409; unchanged MySQL configuration snapshot=%s", before)
		})
	}
	// The exact valid command still replays after all rejected variants.
	before := forkSnapshot()
	applied, err = adapter.ApplyChannel(ctx, command)
	must(t, err)
	if applied.ChannelID != channelID || forkSnapshot() != before {
		t.Fatal("negative commands damaged valid same-operation replay")
	}

	t.Run("real_fork_initial_history_gap", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Second).Add(2 * time.Second)
		old := now.Add(-25 * time.Hour)
		result, err := forkDB.ExecContext(ctx, `INSERT INTO logs(type,created_at,token_id,model_name,channel_id,prompt_tokens,completion_tokens,quota,other) VALUES(2,?,?,?,?,1,1,0,?)`, old.Unix(), tokenID, command.Model, channelID, `{"request_path":"/v1/chat/completions"}`)
		must(t, err)
		oldID, err := result.LastInsertId()
		must(t, err)
		page, err := source.ListBillingLogs(ctx, ingest.PageRequest{Start: now.Add(-24 * time.Hour), End: now, Limit: 1})
		must(t, err)
		if !page.HistoryKnown || page.HistoryStart == nil || !page.HistoryStart.CreatedAt.Equal(old) || page.HistoryStart.ID != fmt.Sprintf("%020d", oldID) {
			t.Fatalf("real bounded API omitted earlier source history: %+v", page)
		}
		repository := ingestmysql.New(businessDB)
		const sourceName = "ab-initial-history-gap"
		service, err := ingest.NewService(source, repository, ingest.Config{SourceName: sourceName, Overlap: 5 * time.Minute, PageSize: 100, HoldMaxRetry: 5, Now: func() time.Time { return now }})
		must(t, err)
		businessSnapshot := func() string {
			return abSQLSnapshot(t, ctx, businessDB, []string{
				"SELECT * FROM request_logs ORDER BY id",
				"SELECT * FROM billing_ingest_hold ORDER BY id",
				"SELECT * FROM transactions ORDER BY id",
				"SELECT * FROM wallets ORDER BY id",
			})
		}
		before := businessSnapshot()
		var findingsBefore int
		must(t, businessDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs WHERE action='billing.ingest.finding' AND JSON_UNQUOTE(JSON_EXTRACT(after_json,'$.code'))='source_history_window'`).Scan(&findingsBefore))
		for attempt := 1; attempt <= 2; attempt++ {
			if _, err := service.RunOnce(ctx); !errors.Is(err, ingest.ErrHistoryWindow) {
				t.Fatalf("history gap attempt%d did not stop: %v", attempt, err)
			}
			state, err := repository.ReadState(ctx, sourceName)
			must(t, err)
			if state.Watermark != nil || state.LastSuccess != nil || state.LastSweep != nil || businessSnapshot() != before {
				t.Fatalf("history gap wrote cursor/request/hold/funds on attempt%d: %+v", attempt, state)
			}
			var findings int
			must(t, businessDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs WHERE action='billing.ingest.finding' AND JSON_UNQUOTE(JSON_EXTRACT(after_json,'$.code'))='source_history_window'`).Scan(&findings))
			if findings != findingsBefore+attempt {
				t.Fatalf("history gap audit not observable: before=%d after=%d attempt=%d", findingsBefore, findings, attempt)
			}
		}
		existing, err := ingest.NewService(source, repository, ingest.Config{Overlap: 5 * time.Minute, PageSize: 100, HoldMaxRetry: 5, Now: func() time.Time { return now }})
		must(t, err)
		report, err := existing.RunOnce(ctx)
		must(t, err)
		if report.Inserted != 0 || report.Held != 0 || report.Duplicate != 1 || businessSnapshot() != before {
			t.Fatalf("initialized replay duplicated facts or ingested older history: %+v", report)
		}
		t.Logf("actual fork global history=%s/%s; initial state remains unset, findings+2, request/hold/funds unchanged=%s", old.Format(time.RFC3339), page.HistoryStart.ID, before)
	})
}

func abSQLSnapshot(t *testing.T, ctx context.Context, db *sql.DB, queries []string) string {
	t.Helper()
	var tables [][][]any
	for _, query := range queries {
		rows, err := db.QueryContext(ctx, query)
		must(t, err)
		columns, err := rows.Columns()
		must(t, err)
		var table [][]any
		for rows.Next() {
			values, pointers := make([]any, len(columns)), make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			must(t, rows.Scan(pointers...))
			for i, value := range values {
				if raw, ok := value.([]byte); ok {
					values[i] = string(raw)
				}
			}
			table = append(table, values)
		}
		must(t, rows.Err())
		must(t, rows.Close())
		tables = append(tables, table)
	}
	data, err := json.Marshal(tables)
	must(t, err)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
