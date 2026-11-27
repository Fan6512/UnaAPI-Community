package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

func price(v billing.Price) *billing.Price { return &v }

func count(v int64) *int64 { return &v }

func validLog(newapiLogID string) billing.RequestLog {
	return billing.RequestLog{
		NewAPILogID: newapiLogID, UserID: "user-a", APIKeyID: "key-a",
		Model: "deepseek-v3", RequestType: billing.RequestChat, Status: billing.RequestSuccess,
		PromptTokens: count(100), CachedPromptTokens: count(20), CompletionTokens: count(10),
		InputPriceSnapshot: price(1_000_000), OutputPriceSnapshot: price(4_000_000),
		Cost: 120, CreatedAt: time.Now().UTC(),
	}
}

var logColumnNames = []string{"id", "newapi_log_id", "user_id", "api_key_id", "newapi_token_id", "model", "upstream_model", "channel_id", "channel_name", "provider", "request_type", "prompt_tokens", "cached_prompt_tokens", "uncached_prompt_tokens", "completion_tokens", "image_count", "input_price_snapshot", "cached_input_price_snapshot", "output_price_snapshot", "unit_price_snapshot", "cost", "upstream_cost", "gross_margin", "newapi_quota", "is_billed", "billed_at", "latency_ms", "status", "error_code", "error_message", "prompt_hash", "created_at", "image_billing_snapshot", "request_price_snapshot"}

func storedLogRow(id, newapiLogID, costDecimal string, at time.Time) *sqlmock.Rows {
	return sqlmock.NewRows(logColumnNames).AddRow(
		id, newapiLogID, "user-a", "key-a", nil, "deepseek-v3", nil, nil, nil, nil, "chat",
		100, 20, nil, 10, nil,
		"1.000000", nil, "4.000000", nil,
		costDecimal, nil, nil, nil,
		false, nil, 0, "success", nil, nil, nil, at, nil, nil,
	)
}

// A replayed /api/log pull hits the newapi_log_id unique key; the stored fact
// must be returned untouched and no UPDATE may run.
func TestInsertIdempotentReturnsStoredRowOnDuplicate(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now().UTC()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO request_logs(")).WillReturnError(&mysqlDriver.MySQLError{Number: 1062})
	mock.ExpectQuery(regexp.QuoteMeta("FROM request_logs WHERE newapi_log_id=? LIMIT 1")).WithArgs("newapi-1").WillReturnRows(storedLogRow("stored-id", "newapi-1", "0.000120", at))

	replay := validLog("newapi-1")
	replay.Cost = 999_999
	stored, inserted, err := New(db).InsertIdempotent(context.Background(), replay)
	if err != nil {
		t.Fatal(err)
	}
	if inserted {
		t.Fatal("duplicate must report inserted=false")
	}
	if stored.ID != "stored-id" || stored.Cost != 120 {
		t.Fatalf("replay must return the original fact: %+v", stored)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMarkBilledIsSingleShotCAS(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now().UTC()
	update := regexp.QuoteMeta("UPDATE request_logs SET is_billed=TRUE,billed_at=? WHERE id=? AND is_billed=FALSE")

	mock.ExpectExec(update).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := New(db).MarkBilled(context.Background(), "log-1", at); err != nil {
		t.Fatal(err)
	}

	// Second settlement attempt: zero rows affected, row still exists.
	mock.ExpectExec(update).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta("FROM request_logs WHERE id=? LIMIT 1")).WithArgs("log-1").WillReturnRows(storedLogRow("log-1", "newapi-1", "0.000120", at))
	if err := New(db).MarkBilled(context.Background(), "log-1", at); !errors.Is(err, billing.ErrAlreadyBilled) {
		t.Fatalf("expected ErrAlreadyBilled, got %v", err)
	}

	// Unknown row: zero rows affected and no stored row.
	mock.ExpectExec(update).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta("FROM request_logs WHERE id=? LIMIT 1")).WithArgs("missing").WillReturnError(sql.ErrNoRows)
	if err := New(db).MarkBilled(context.Background(), "missing", at); !errors.Is(err, billing.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMarkMappingSyncedRejectsStaleConfirmation(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now().UTC()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE channel_mappings SET synced_version=? WHERE id=? AND desired_version=?")).WithArgs(uint64(1), "map-1", uint64(1)).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta("FROM channel_mappings WHERE id=? LIMIT 1")).WithArgs("map-1").WillReturnRows(sqlmock.NewRows([]string{"id", "model", "channel_name", "newapi_channel_id", "upstream_model", "priority", "weight", "cost_ratio", "status", "desired_version", "synced_version", "verification_evidence", "created_at", "updated_at"}).
		AddRow("map-1", "deepseek-v3", "chinamobile-primary", nil, "upstream-deepseek-v3", 10, 1, "1.0000", "active", 2, nil, nil, at, at))
	if err := New(db).MarkMappingSynced(context.Background(), "map-1", 1); !errors.Is(err, billing.ErrVersionConflict) {
		t.Fatalf("stale confirmation must conflict, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

var pricingColumnNames = []string{"id", "model", "display_name", "provider", "type", "pricing_unit", "input_price", "output_price", "unit_price", "cache_hit_ratio", "cost_input_price", "cost_output_price", "cost_unit_price", "cost_cache_hit_ratio", "v1_status", "status", "serving", "created_at", "updated_at", "sales_policy"}

func TestUpsertPricingRejectsInvalidV1TransitionInsideTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now().UTC()
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("FROM model_pricing WHERE model=? LIMIT 1 FOR UPDATE")).WithArgs("deepseek-v3").WillReturnRows(sqlmock.NewRows(pricingColumnNames).
		AddRow("pricing-1", "deepseek-v3", "DeepSeek V3", "chinamobile", "text", "per_token", "1.000000", "4.000000", nil, "1.0000", nil, nil, nil, nil, "enabled", "active", true, at, at, nil))
	mock.ExpectQuery("SELECT active_price_operation_id FROM model_pricing WHERE model=").WithArgs("deepseek-v3").WillReturnRows(sqlmock.NewRows([]string{"active_price_operation_id"}).AddRow(nil))
	mock.ExpectRollback()

	demoted := billing.ModelPricing{
		Model: "deepseek-v3", DisplayName: "DeepSeek V3", Provider: "chinamobile",
		Type: billing.TypeText, Unit: billing.PerToken,
		InputPrice: price(1_000_000), OutputPrice: price(4_000_000),
		CacheHitRatio: billing.FullPrice, V1Status: billing.V1Candidate, Status: billing.PricingActive,
	}
	if _, err := New(db).UpsertPricing(context.Background(), demoted); !errors.Is(err, billing.ErrStateTransition) {
		t.Fatalf("enabled -> candidate must be rejected, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpsertPricingRejectsInitialEnabledInsert(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("FROM model_pricing WHERE model=? LIMIT 1 FOR UPDATE")).WithArgs("deepseek-v3").WillReturnRows(sqlmock.NewRows(pricingColumnNames))
	mock.ExpectRollback()

	pricing := billing.ModelPricing{
		Model: "deepseek-v3", DisplayName: "DeepSeek V3", Provider: "chinamobile",
		Type: billing.TypeText, Unit: billing.PerToken,
		InputPrice: price(1_000_000), OutputPrice: price(4_000_000),
		CacheHitRatio: billing.FullPrice, V1Status: billing.V1Enabled, Status: billing.PricingActive,
	}
	if _, err := New(db).UpsertPricing(context.Background(), pricing); !errors.Is(err, billing.ErrStateTransition) {
		t.Fatalf("initial enabled insert must be rejected, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestListUnbilledIsOldestFirstFairSettlementQueue(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now().UTC()
	query := "WITH ranked AS (SELECT " + logColumns + ",ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY created_at ASC,id ASC) AS user_rank FROM request_logs WHERE is_billed=FALSE) SELECT " + logColumns + " FROM ranked WHERE user_rank=1 ORDER BY user_id ASC LIMIT ?"
	mock.ExpectQuery(regexp.QuoteMeta(query)).WithArgs(50).WillReturnRows(storedLogRow("log-1", "newapi-1", "0.000120", at))
	page, err := New(db).ListUnbilled(context.Background(), 50)
	if err != nil || len(page) != 1 || page[0].IsBilled {
		t.Fatalf("unexpected unbilled page: %+v %v", page, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestListByUserScopesOwnershipWithStableCursor(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now().UTC()
	query := "FROM request_logs WHERE user_id=? AND (created_at<? OR (created_at=? AND id<?)) ORDER BY created_at DESC,id DESC LIMIT ?"
	mock.ExpectQuery(regexp.QuoteMeta(query)).WithArgs("user-a", at, at, "cursor-id", 20).WillReturnRows(storedLogRow("log-1", "newapi-1", "0.000120", at.Add(-time.Second)))
	page, err := New(db).ListByUser(context.Background(), "user-a", 20, &billing.LogCursor{CreatedAt: at, ID: "cursor-id"})
	if err != nil || len(page) != 1 || page[0].UserID != "user-a" || page[0].Cost != 120 {
		t.Fatalf("unexpected page: %+v %v", page, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
