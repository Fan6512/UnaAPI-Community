package isolation

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
)

func TestP22StoredV2ImageReplaysOriginalSnapshotAfterCatalogChanges(t *testing.T) {
	f := newP22FixturePrice(t, "0.000003", nil)
	mappings, err := f.repo.ListMappingsByModel(f.ctx, f.input.Model)
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, `UPDATE channel_mappings SET newapi_channel_id=7 WHERE id=?`, mappings[0].ID)
	must(t, err)
	key, err := billing.NewID()
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, `INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id) VALUES(?,?,'synthetic',?,'77')`, key, f.actor.UserID, key)
	must(t, err)
	physical, actual, requested := uint64(7), int64(3), int64(4)
	now := time.Now().UTC().Add(3 * time.Second).Truncate(time.Second)
	row := ingest.RawRow{ID: "p22-stored-v2", CreatedAt: now, TokenID: "77", PublicModel: f.input.Model, UpstreamModel: "sensenova-u1.5-lite", ChannelID: &physical, RequestID: "p22-v2-request", RequestPath: "/v1/images/generations", ImageCount: &requested, Status: billing.RequestSuccess, ImageFacts: &billing.ImageFacts{Version: 1, Operation: "generation", RequestedCount: requested, OutputCount: &actual, ObservedItems: &actual, State: "complete", Source: "response_data", Submission: "responded"}}
	fixed, err := ingestmysql.New(f.db).ResolveFixedImage(f.ctx, row)
	must(t, err)
	parsed, err := ingest.ParseLogRow(row)
	must(t, err)
	id, err := billing.NewID()
	must(t, err)
	legacy, err := ingest.BuildFixedImageRequestLog(id, parsed, ingest.Attribution{UserID: f.actor.UserID, APIKeyID: key}, fixed)
	must(t, err)
	_, inserted, err := f.repo.InsertIdempotent(f.ctx, legacy)
	must(t, err)
	if !inserted {
		t.Fatal("original V2 not persisted")
	}
	before, err := f.repo.GetAdminRequest(f.ctx, id)
	must(t, err)
	original, err := json.Marshal(before.ImageBillingSnapshot)
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, `UPDATE model_pricing SET unit_price=99,status='deprecated',revision=revision+1 WHERE model=?`, f.input.Model)
	must(t, err)
	_, err = f.db.ExecContext(f.ctx, `DELETE FROM model_capabilities WHERE model=?`, f.input.Model)
	must(t, err)
	worker, err := ingest.NewService(p2ImageSource{[]ingest.RawRow{row}}, ingestmysql.New(f.db), ingest.Config{Overlap: time.Second, PageSize: 100, HoldMaxRetry: 1, Now: func() time.Time { return now.Add(time.Second) }})
	must(t, err)
	report, err := worker.RunOnce(f.ctx)
	must(t, err)
	if report.Duplicate != 1 || report.Inserted != 0 || report.Held != 0 {
		t.Fatalf("stored V2 must replay old snapshot independently of changed catalog: %+v", report)
	}
	after, err := f.repo.GetAdminRequest(f.ctx, id)
	must(t, err)
	replayed, err := json.Marshal(after.ImageBillingSnapshot)
	must(t, err)
	if !bytes.Equal(original, replayed) || after.Cost != 9 || after.UpstreamCost == nil || *after.UpstreamCost != 300000 || after.ImageBillingSnapshot.Version != 2 || after.RequestPriceSnapshot != nil {
		t.Fatalf("legacy V2 changed or acquired new sales identity: %+v", after)
	}
}

func TestP22OrdinaryTextHoldRetainsBackoffAndFiniteRetryBudget(t *testing.T) {
	for _, budget := range []int{1, 4} {
		t.Run(map[int]string{1: "finite_budget", 4: "backoff"}[budget], func(t *testing.T) {
			f := newP22Fixture(t)
			now := time.Now().UTC().Truncate(time.Second)
			prompt, completion := int64(1), int64(1)
			row := ingest.RawRow{ID: "p22-ordinary-text-hold", CreatedAt: now, TokenID: "ordinary-unattributed", UpstreamModel: "ordinary-text", RequestPath: "/v1/chat/completions", PromptTokens: &prompt, CompletionTokens: &completion, Status: billing.RequestSuccess}
			worker, err := ingest.NewService(p2ImageSource{[]ingest.RawRow{row}}, ingestmysql.New(f.db), ingest.Config{Overlap: time.Second, PageSize: 100, HoldMaxRetry: budget, Now: func() time.Time { return now }})
			must(t, err)
			report, err := worker.RunOnce(f.ctx)
			must(t, err)
			if report.Held != 1 || report.Inserted != 0 {
				t.Fatalf("ordinary hold fixture: %+v", report)
			}
			resolved, deferred, err := worker.RetryHeld(f.ctx, 100)
			must(t, err)
			if resolved != 0 || deferred != 1 {
				t.Fatalf("ordinary text retry result=%d/%d", resolved, deferred)
			}
			var attempts int
			var dead, next sql.NullTime
			var payload []byte
			must(t, f.db.QueryRowContext(f.ctx, `SELECT attempt_count,dead_lettered_at,next_retry_at,redacted_payload FROM billing_ingest_hold WHERE newapi_log_id=?`, row.ID).Scan(&attempts, &dead, &next, &payload))
			original, err := ingest.RedactLogRow(row)
			must(t, err)
			var before, after any
			must(t, json.Unmarshal(original, &before))
			must(t, json.Unmarshal(payload, &after))
			canonicalBefore, _ := json.Marshal(before)
			canonicalAfter, _ := json.Marshal(after)
			if attempts != 1 || !bytes.Equal(canonicalBefore, canonicalAfter) {
				t.Fatalf("ordinary retry changed facts/attempt count=%d", attempts)
			}
			if budget == 1 && !dead.Valid || budget == 4 && (dead.Valid || !next.Valid || !next.Time.After(now)) {
				t.Fatalf("ordinary budget/backoff changed: budget=%d dead=%+v next=%+v", budget, dead, next)
			}
			candidates, err := ingestmysql.New(f.db).ListRetryableHolds(f.ctx, now, 100)
			must(t, err)
			if len(candidates) != 0 {
				t.Fatal("ordinary text bypassed budget/backoff")
			}
		})
	}
}
