package mysqlrepo

import (
	"context"
	"database/sql"
	"database/sql/driver"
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

func TestResolvedSourceTypeDriftRollsBackWithoutReplacingHistory(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC().Truncate(time.Second)
	log := billing.RequestLog{ID: "stored", NewAPILogID: "42", UserID: "user", APIKeyID: "key", NewAPITokenID: "123", Model: "model", UpstreamModel: "upstream", RequestType: billing.RequestOther, Status: billing.RequestSuccess, CreatedAt: now}
	mock.ExpectQuery(`SELECT .* FROM request_logs WHERE id=\? OR newapi_log_id=\? ORDER BY id LIMIT 1`).WithArgs("42", "42").WillReturnError(sql.ErrNoRows)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id,redacted_payload,resolved_at FROM billing_ingest_hold").WithArgs("42").WillReturnError(sql.ErrNoRows)
	mock.ExpectExec("INSERT INTO request_logs").WillReturnError(&mysql.MySQLError{Number: 1062})
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT request_price_snapshot FROM request_logs WHERE newapi_log_id=BINARY ? FOR UPDATE`)).WithArgs("42").WillReturnRows(sqlmock.NewRows([]string{"request_price_snapshot"}).AddRow(nil))
	mock.ExpectQuery("SELECT COALESCE\\(newapi_token_id").WithArgs("42").WillReturnRows(sqlmock.NewRows([]string{"token", "upstream", "channel", "prompt", "cached", "completion", "image", "quota", "latency", "status", "error", "created", "type", "image_snapshot"}).AddRow("123", "upstream", nil, nil, nil, nil, nil, nil, 0, "success", "", now, "chat", nil))
	mock.ExpectRollback()
	if _, err := New(db).StoreResolved(context.Background(), log, now); !errors.Is(err, ingest.ErrSourceDrift) {
		t.Fatalf("type conflict lost: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestHeldSourceConflictCannotResolveOrInsertNewUsage(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC().Truncate(time.Second)
	raw := ingest.RawRow{ID: "42", TokenID: "123", UpstreamModel: "upstream", RequestPath: "/v1/chat/completions", Status: billing.RequestSuccess, CreatedAt: now}
	payload, _ := ingest.RedactLogRow(raw)
	log := billing.RequestLog{ID: "stored", NewAPILogID: "42", UserID: "user", APIKeyID: "key", NewAPITokenID: "123", Model: "model", UpstreamModel: "changed", RequestType: billing.RequestChat, Status: billing.RequestSuccess, CreatedAt: now}
	mock.ExpectQuery(`SELECT .* FROM request_logs WHERE id=\? OR newapi_log_id=\? ORDER BY id LIMIT 1`).WithArgs("42", "42").WillReturnError(sql.ErrNoRows)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id,redacted_payload,resolved_at").WithArgs("42").WillReturnRows(sqlmock.NewRows([]string{"id", "payload", "resolved"}).AddRow("hold", []byte(payload), nil))
	mock.ExpectRollback()
	if _, err := New(db).StoreResolved(context.Background(), log, now); !errors.Is(err, ingest.ErrSourceDrift) {
		t.Fatalf("hold overwritten: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	log.UpstreamModel = "upstream"
	channel := uint64(9)
	log.ChannelID = &channel
	if !heldFactMatches(payload, log) {
		t.Fatal("catalog-resolved channel falsely changed absent source channel")
	}
}

type sourceFailureJSON struct{}

func (sourceFailureJSON) Match(v driver.Value) bool {
	b, ok := v.([]byte)
	if !ok {
		return false
	}
	var doc struct {
		Code      string        `json:"code"`
		Severity  string        `json:"severity"`
		Candidate ingest.RawRow `json:"candidate"`
	}
	return json.Unmarshal(b, &doc) == nil && doc.Code == "source_drift" && doc.Severity == "critical" && doc.Candidate.ID == "42" && doc.Candidate.TokenID == "123"
}

func TestSourceFailureAuditPersistsCandidateAndReturnsWriteFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		row := ingest.RawRow{ID: "42", TokenID: "123", CreatedAt: now}
		write := mock.ExpectExec("INSERT INTO audit_logs").WithArgs(nil, nil, "billing.ingest.finding", "billing", "newapi", nil, nil, "succeeded", nil, sqlmock.AnyArg(), sourceFailureJSON{}, nil, nil, now)
		if fail {
			write.WillReturnError(sql.ErrConnDone)
		} else {
			write.WillReturnResult(sqlmock.NewResult(1, 1))
		}
		err = New(db).RecordSourceFailure(context.Background(), "source_drift", &row, now)
		if fail != errors.Is(err, sql.ErrConnDone) || (!fail && err != nil) {
			t.Fatalf("audit err=%v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
}

func TestResolveStoredRequestLogLookupOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		dbErr error
		found bool
	}{
		{name: "first new log", dbErr: sql.ErrNoRows},
		{name: "repeated log", found: true},
		{name: "database failure", dbErr: sql.ErrConnDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			at := time.Date(2026, 11, 2, 1, 0, 0, 0, time.UTC)
			row := ingest.RawRow{ID: "42", TokenID: "123", UpstreamModel: "upstream", Status: billing.RequestSuccess, CreatedAt: at}
			q := mock.ExpectQuery(`SELECT .* FROM request_logs WHERE id=\? OR newapi_log_id=\? ORDER BY id LIMIT 1`).WithArgs("42", "42")
			if tc.dbErr != nil {
				q.WillReturnError(tc.dbErr)
			} else {
				columns := []string{"id", "newapi_log_id", "user_id", "api_key_id", "token", "model", "upstream", "channel", "channel_name", "provider", "type", "prompt", "cached", "uncached", "completion", "images", "input", "cached_input", "output", "unit", "cost", "upstream_cost", "margin", "quota", "billed", "billed_at", "latency", "status", "error_code", "error_message", "hash", "created_at", "image_snapshot", "request_snapshot"}
				q.WillReturnRows(sqlmock.NewRows(columns).AddRow("stored", "42", "user", "key", "123", "model", "upstream", nil, nil, nil, "other", nil, nil, nil, nil, nil, nil, nil, nil, nil, "0.000000", nil, nil, nil, false, nil, 0, "success", nil, nil, nil, at, nil, nil))
			}
			log, found, err := New(db).ResolveStoredRequestLog(context.Background(), row)
			if tc.name == "database failure" {
				if !errors.Is(err, sql.ErrConnDone) || errors.Is(err, billing.ErrNotFound) {
					t.Fatalf("database failure lost: %v", err)
				}
			} else if err != nil || found != tc.found || (found && log.NewAPILogID != row.ID) {
				t.Fatalf("found=%v err=%v", found, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestResolveMappingNullableOwnerAndDatabaseError(t *testing.T) {
	for _, tc := range []struct {
		name  string
		owner any
		dbErr error
		want  string
	}{
		{name: "legacy nullable owner"},
		{name: "owned mapping", owner: "owner", want: "owner"},
		{name: "database failure", dbErr: sql.ErrConnDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			q := mock.ExpectQuery("SELECT model,channel_name,newapi_channel_id").WithArgs("upstream")
			if tc.dbErr != nil {
				q.WillReturnError(tc.dbErr)
			} else {
				q.WillReturnRows(sqlmock.NewRows([]string{"model", "channel_name", "newapi_channel_id", "cost_ratio", "id", "desired_version", "channel_id"}).AddRow("model", "channel", 9, "1.0000", "mapping", 1, tc.owner))
			}
			got, err := New(db).resolveMapping(context.Background(), "upstream", nil)
			if tc.dbErr != nil {
				if !errors.Is(err, tc.dbErr) {
					t.Fatalf("database failure lost: %v", err)
				}
			} else if err != nil || got.OwnerChannelID != tc.want || got.Version != 1 {
				t.Fatalf("mapping=%+v err=%v", got, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
