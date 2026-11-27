package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	"github.com/go-sql-driver/mysql"
)

func TestIMG002RejectsInconsistentAcceptanceImageIdentity(t *testing.T) {
	at := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		mutate func(*billing.FixedImageSnapshot)
	}{
		{"pricing_id", func(s *billing.FixedImageSnapshot) { s.PricingID = "other" }},
		{"revision", func(s *billing.FixedImageSnapshot) { s.Revision++ }},
		{"unit_price", func(s *billing.FixedImageSnapshot) { s.UnitPrice++ }},
		{"missing_publication", func(s *billing.FixedImageSnapshot) { s.PublishedAt = time.Time{} }},
		{"publication_after_acceptance", func(s *billing.FixedImageSnapshot) { s.PublishedAt = at.Add(time.Microsecond) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			unit := "0.300000"
			fixed := &billing.FixedImageSnapshot{PricingID: "price-1", Revision: 1, Model: "model-1", UnitPrice: 300000, PublishedAt: at.Add(-time.Second)}
			tc.mutate(fixed)
			snapshot := billing.MirrorExecutionSnapshot{Version: 1, MappingID: "mapping-1", MappingVersion: 1, Accepting: true, GateGeneration: 1, Pricing: billing.AdminPricingView{ID: "price-1", Revision: 1, Model: "model-1", Type: billing.TypeImage, UnitPrice: &unit}, FixedImage: fixed}
			raw, err := json.Marshal(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectQuery("SELECT id FROM channel_mirror_operations").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("accept-1"))
			mock.ExpectQuery("SELECT mapping_id,mapping_version,status,remote_channel_id,confirmed_at,execution_snapshot").WithArgs("accept-1").WillReturnRows(sqlmock.NewRows([]string{"mapping_id", "mapping_version", "status", "remote_channel_id", "confirmed_at", "execution_snapshot"}).AddRow("mapping-1", 1, "applied", 1, at.Add(time.Hour), raw))
			channel := uint64(1)
			row := ingest.ParsedRow{Raw: ingest.RawRow{ChannelID: &channel, RequestPriceIdentity: &billing.RequestPriceIdentity{Version: 1, RequestID: "request-1", AcceptedAt: at, PublicModel: "model-1", PricingID: "price-1", PricingRevision: 1, AcceptanceOperationID: "accept-1", GateGeneration: 1}, ExecutionIdentity: &billing.ExecutionIdentity{OperationID: "exec-1", MappingID: "mapping-1", MappingVersion: 1}}}
			_, err = New(db).resolvePricedRequest(context.Background(), "log-1", row, ingest.Attribution{})
			if !errors.Is(err, ingest.ErrPricingMissing) {
				t.Fatalf("err=%v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestInsertRequestLogRepeatedSourceIDDoesNotCreateSecondRow(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	createdAt := time.Date(2026, 10, 14, 1, 2, 3, 0, time.UTC)
	log := billing.RequestLog{NewAPILogID: "00000000000000000001", CreatedAt: createdAt}
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO request_logs").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO request_logs").WillReturnError(&mysql.MySQLError{Number: 1062, Message: "duplicate"})
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT request_price_snapshot FROM request_logs WHERE newapi_log_id=BINARY ? FOR UPDATE`)).WithArgs(log.NewAPILogID).WillReturnRows(sqlmock.NewRows([]string{"request_price_snapshot"}).AddRow(nil))
	mock.ExpectQuery("SELECT COALESCE\\(newapi_token_id").WithArgs(log.NewAPILogID).WillReturnRows(
		sqlmock.NewRows([]string{"token_id", "upstream", "channel_id", "prompt", "cached", "completion", "image", "quota", "latency", "status", "error_code", "created_at", "request_type", "image_snapshot"}).
			AddRow("", "", nil, nil, nil, nil, nil, nil, 0, "", "", createdAt, "", nil),
	)
	mock.ExpectRollback()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := insertRequestLog(context.Background(), tx, log)
	if err != nil || !first {
		t.Fatalf("first log insert: inserted=%v err=%v", first, err)
	}
	second, err := insertRequestLog(context.Background(), tx, log)
	if err != nil || second {
		t.Fatalf("repeated log ID inserted again: inserted=%v err=%v", second, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSaveStateUnchangedRowsDistinguishesReplayMissingAndReadFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		readErr error
		want    error
	}{
		{name: "same-second replay"},
		{name: "missing state", readErr: sql.ErrNoRows, want: billing.ErrNotFound},
		{name: "read failure", readErr: sql.ErrConnDone, want: sql.ErrConnDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			now := time.Now().UTC().Truncate(time.Second)
			mock.ExpectExec("UPDATE billing_ingest_state").WithArgs(nil, nil, now, false, now, "newapi", now, nil, nil, nil).WillReturnResult(sqlmock.NewResult(0, 0))
			query := mock.ExpectQuery("SELECT watermark_created_at").WithArgs("newapi")
			if tc.readErr != nil {
				query.WillReturnError(tc.readErr)
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"watermark_created_at", "watermark_id", "overlap_seconds", "last_success_at", "last_sweep_at"}).AddRow(nil, nil, 300, now, nil))
			}
			err = New(db).SaveState(context.Background(), ingest.State{Source: "newapi"}, now, false)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
			if err = mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestReadStateIsQueryOnlyAndReturnsPersistedWatermark(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	watermark := time.Date(2026, 9, 1, 1, 0, 0, 0, time.UTC)
	lastSuccess := watermark.Add(time.Second)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT watermark_created_at,watermark_id,overlap_seconds,last_success_at,last_sweep_at FROM billing_ingest_state WHERE source=?")).
		WithArgs("newapi").
		WillReturnRows(sqlmock.NewRows([]string{"watermark_created_at", "watermark_id", "overlap_seconds", "last_success_at", "last_sweep_at"}).
			AddRow(watermark, "log-42", 300, lastSuccess, nil))

	state, err := New(db).ReadState(context.Background(), "newapi")
	if err != nil {
		t.Fatal(err)
	}
	if state.Watermark == nil || state.Watermark.ID != "log-42" || state.LastSuccess == nil {
		t.Fatalf("unexpected state: %+v", state)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestReadStateMapsMissingRowToNotFound(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("SELECT watermark_created_at").WithArgs("newapi").WillReturnError(sql.ErrNoRows)

	_, err = New(db).ReadState(context.Background(), "newapi")
	if !errors.Is(err, billing.ErrNotFound) {
		t.Fatalf("expected billing.ErrNotFound, got %v", err)
	}
}

func TestResolvePricingIgnoresCurrentAdmissionState(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectQuery(regexp.QuoteMeta("WHERE model=? LIMIT 1")).
		WithArgs("model-x").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "model", "display_name", "provider", "type", "pricing_unit",
			"input_price", "output_price", "unit_price", "cache_hit_ratio",
			"cost_input_price", "cost_output_price", "cost_unit_price", "cost_cache_hit_ratio",
			"v1_status", "status", "sales_policy",
		}).AddRow(
			"pricing-1", "model-x", "Model X", "provider", "text", "per_token",
			"1.000000", "2.000000", nil, "1.0000", nil, nil, nil, nil,
			string(billing.V1Unsupported), string(billing.PricingActive), nil,
		))

	value, err := New(db).resolvePricing(context.Background(), "model-x")
	if err != nil {
		t.Fatalf("unsupported pricing must remain resolvable for settlement: %v", err)
	}
	if value.V1Status != billing.V1Unsupported {
		t.Fatalf("expected unsupported status to be preserved, got %q", value.V1Status)
	}
	if value.InputPrice == nil || value.InputPrice.String() != "1.000000" {
		t.Fatalf("expected input price snapshot, got %#v", value.InputPrice)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
