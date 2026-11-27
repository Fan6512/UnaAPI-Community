package isolation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
	"time"
)

type p2ImageSource struct{ rows []ingest.RawRow }

func (s p2ImageSource) ListBillingLogs(_ context.Context, _ ingest.PageRequest) (ingest.Page, error) {
	c, _ := ingest.SourceCursor(s.rows[0])
	return ingest.Page{Rows: s.rows, HistoryKnown: true, HistoryStart: &c}, nil
}

func TestP2ImageFactsHoldPersistenceAndDrift(t *testing.T) {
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
	name := fmt.Sprintf("una_p2_%d", time.Now().UnixNano())
	_, err = admin.ExecContext(ctx, "CREATE DATABASE "+name)
	must(t, err)
	db, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/"+name+"?multiStatements=true&parseTime=true&loc=UTC")
	must(t, err)
	defer db.Close()
	files, err := filepath.Glob("../../migrations/*.sql")
	must(t, err)
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("migrations missing")
	}
	for _, f := range files {
		raw, e := os.ReadFile(f)
		must(t, e)
		_, e = db.ExecContext(ctx, string(raw))
		must(t, e)
	}
	now := time.Now().UTC().Truncate(time.Second)
	zero, one := int64(0), int64(1)
	channel, changedChannel := uint64(7), uint64(8)
	rows := []ingest.RawRow{}
	for i, state := range []string{"complete", "missing", "incomplete", "conflict", "unknown"} {
		f := &billing.ImageFacts{Version: 1, Operation: "generation", RequestedCount: 2, State: state, Source: "none", Submission: "unknown"}
		status := billing.RequestSuccess
		if state == "complete" {
			f.OutputCount = &zero
			f.Source = "response_data"
			f.Submission = "responded"
		}
		if state == "incomplete" {
			f.OutputCount = &one
			f.Source = "response_data"
			f.Reason = "invalid_payload"
		}
		if state == "conflict" {
			f.OutputCount = &one
			f.DeclaredCount = &zero
			f.Source = "response_data"
			f.Reason = "count_mismatch"
		}
		if state == "unknown" {
			status = billing.RequestTimeout
			f.Reason = "submit_unknown"
		}
		rows = append(rows, ingest.RawRow{ID: fmt.Sprintf("p2-%d", i), CreatedAt: now, TokenID: "1", UpstreamModel: "sensenova-u1.5-lite", PublicModel: "una-image", RequestID: fmt.Sprintf("request-%d", i), ChannelID: &channel, RequestPath: "/v1/images/generations", Status: status, ImageFacts: f})
	}
	repo := ingestmysql.New(db)
	service, err := ingest.NewService(p2ImageSource{rows}, repo, ingest.Config{Overlap: time.Second, PageSize: 100, HoldMaxRetry: 3, Now: func() time.Time { return now }})
	must(t, err)
	for i := 0; i < 2; i++ {
		report, e := service.RunOnce(ctx)
		must(t, e)
		if report.Held != len(rows) || report.Inserted != 0 {
			t.Fatalf("%+v", report)
		}
	}
	resolved, deferred, err := service.RetryHeld(ctx, 100)
	must(t, err)
	if resolved != 0 || deferred != 0 {
		t.Fatalf("resolved=%d deferred=%d", resolved, deferred)
	}
	var holds, logs, txs int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM billing_ingest_hold").Scan(&holds))
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM request_logs").Scan(&logs))
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions").Scan(&txs))
	if holds != len(rows) || logs != 0 || txs != 0 {
		t.Fatalf("hold=%d log=%d tx=%d", holds, logs, txs)
	}
	for pass := 0; pass < 5; pass++ {
		resolved, deferred, err := service.RetryHeld(ctx, 100)
		must(t, err)
		if resolved != 0 || deferred != 0 {
			t.Fatal("pending hold entered retry queue")
		}
	}
	var pending, untouched int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM billing_ingest_hold WHERE reason_code='image_contract_pending' AND next_retry_at IS NULL").Scan(&pending))
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM billing_ingest_hold WHERE attempt_count=0 AND dead_lettered_at IS NULL").Scan(&untouched))
	if pending != len(rows) || untouched != len(rows) {
		t.Fatal("pending holds consumed retry budget")
	}
	// Legacy reason and a pre-existing dead letter must remain protected too.
	_, err = db.ExecContext(ctx, "UPDATE billing_ingest_hold SET reason_code='capabilities_missing',attempt_count=2,dead_lettered_at=CASE WHEN newapi_log_id='p2-1' THEN ? ELSE NULL END", now)
	must(t, err)
	legacy, err := repo.ListRetryableHolds(ctx, now.Add(time.Hour), 100)
	must(t, err)
	if len(legacy) != 0 {
		t.Fatal("legacy image hold retried")
	}
	_, err = db.ExecContext(ctx, `INSERT INTO billing_ingest_hold(id,newapi_log_id,reason_code,redacted_payload,attempt_count,created_at) SELECT 'p2-space','p2-space','capabilities_missing',JSON_SET(redacted_payload,'$.id','p2-space','$.image_facts',NULL,'$.request_path',' /v1/images/generations '),2,created_at FROM billing_ingest_hold WHERE newapi_log_id='p2-0'`)
	must(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO billing_ingest_hold(id,newapi_log_id,reason_code,redacted_payload,attempt_count,created_at) SELECT 'p2-case','p2-case','capabilities_missing',JSON_SET(redacted_payload,'$.id','p2-case','$.image_facts',NULL,'$.request_path','/V1/images/generations'),2,created_at FROM billing_ingest_hold WHERE newapi_log_id='p2-0'`)
	must(t, err)
	for index, space := range []string{"\t", "\n", "\u0085", "\u00a0", "\u2003", "\u3000"} {
		id := fmt.Sprintf("p2-space-%d", index)
		_, err = db.ExecContext(ctx, `INSERT INTO billing_ingest_hold(id,newapi_log_id,reason_code,redacted_payload,attempt_count,created_at) SELECT ?,?,'malformed',JSON_SET(redacted_payload,'$.id',?,'$.image_facts',NULL,'$.request_path',?),2,created_at FROM billing_ingest_hold WHERE newapi_log_id='p2-0'`, id, id, id, space+"/v1/images/generations"+space)
		must(t, err)
	}
	legacy, err = repo.ListRetryableHolds(ctx, now.Add(time.Hour), 100)
	must(t, err)
	if len(legacy) != 1 || legacy[0].NewAPILogID != "p2-case" {
		t.Fatalf("SQL operation normalization differs: %+v", legacy)
	}
	var legacyID string
	must(t, db.QueryRowContext(ctx, "SELECT id FROM billing_ingest_hold WHERE newapi_log_id='p2-0'").Scan(&legacyID))
	must(t, repo.MarkHoldRetry(ctx, legacyID, ingest.HoldMalformed, now, 3, time.Minute))
	var attempts int
	must(t, db.QueryRowContext(ctx, "SELECT attempt_count FROM billing_ingest_hold WHERE id=?", legacyID).Scan(&attempts))
	if attempts != 2 {
		t.Fatal("direct retry consumed legacy image budget")
	}
	var payload []byte
	must(t, db.QueryRowContext(ctx, "SELECT redacted_payload FROM billing_ingest_hold WHERE newapi_log_id='p2-0'").Scan(&payload))
	restored, err := ingest.DecodeRedactedLogRow(payload)
	must(t, err)
	if restored.ImageFacts.OutputCount == nil || *restored.ImageFacts.OutputCount != 0 || restored.PublicModel != "una-image" || restored.RequestID != "request-0" {
		t.Fatal("facts lost")
	}
	for _, mutate := range []func(*ingest.RawRow){func(r *ingest.RawRow) { r.ImageFacts.OutputCount = &one }, func(r *ingest.RawRow) { r.PublicModel = "changed" }, func(r *ingest.RawRow) { r.RequestID = "changed" }, func(r *ingest.RawRow) { r.ChannelID = &changedChannel }} {
		candidate, err := ingest.DecodeRedactedLogRow(payload)
		must(t, err)
		mutate(&candidate)
		changed, err := ingest.RedactLogRow(candidate)
		must(t, err)
		if _, err := repo.StoreHold(ctx, candidate, ingest.HoldCapabilitiesMissing, changed, now); !errors.Is(err, ingest.ErrSourceDrift) {
			t.Fatalf("drift accepted: %v", err)
		}
	}
	var after []byte
	must(t, db.QueryRowContext(ctx, "SELECT redacted_payload FROM billing_ingest_hold WHERE newapi_log_id='p2-0'").Scan(&after))
	if string(after) != string(payload) {
		t.Fatal("original hold overwritten")
	}
	t.Logf("facts preserved in MySQL; %d holds, 0 RequestLogs, 0 wallet transactions; retries never settle; database=%s", holds, name)
}
