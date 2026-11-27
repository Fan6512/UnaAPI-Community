package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	"testing"
	"time"
)

func TestSaveStateVerifiesExactReplayFields(t *testing.T) {
	now := time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		at      any
		id      any
		success any
		sweep   any
		swept   bool
		want    error
	}{
		{"match", now, "42", now, nil, false, nil},
		{"cursor id", now, "43", now, nil, false, ingest.ErrSourceDrift},
		{"cursor time", now.Add(time.Second), "42", now, nil, false, ingest.ErrSourceDrift},
		{"cursor nil", nil, nil, now, nil, false, ingest.ErrSourceDrift},
		{"success null", now, "42", nil, nil, false, ingest.ErrSourceDrift},
		{"success drift", now, "42", now.Add(time.Second), nil, false, ingest.ErrSourceDrift},
		{"sweep null", now, "42", now, nil, true, ingest.ErrSourceDrift},
		{"sweep drift", now, "42", now, now.Add(time.Second), true, ingest.ErrSourceDrift},
		{"sweep match", now, "42", now, now, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, m, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			m.ExpectExec("UPDATE billing_ingest_state").WillReturnResult(sqlmock.NewResult(0, 0))
			m.ExpectQuery("SELECT watermark_created_at").WillReturnRows(sqlmock.NewRows([]string{"at", "id", "overlap", "success", "sweep"}).AddRow(tc.at, tc.id, 300, tc.success, tc.sweep))
			err = New(db).SaveState(context.Background(), ingest.State{Source: "newapi", Watermark: &ingest.Cursor{CreatedAt: now, ID: "42"}}, now, tc.swept)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
			if err = m.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestSaveStatePropagatesWriteErrorsAndAvoidsReadOnChange(t *testing.T) {
	for _, mode := range []string{"update error", "rows error", "changed"} {
		t.Run(mode, func(t *testing.T) {
			db, m, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			e := m.ExpectExec("UPDATE billing_ingest_state")
			switch mode {
			case "update error":
				e.WillReturnError(sql.ErrConnDone)
			case "rows error":
				e.WillReturnResult(sqlmock.NewErrorResult(sql.ErrConnDone))
			default:
				e.WillReturnResult(sqlmock.NewResult(0, 1))
			}
			err = New(db).SaveState(context.Background(), ingest.State{Source: "newapi"}, time.Now(), false)
			if mode == "changed" && err != nil || mode != "changed" && !errors.Is(err, sql.ErrConnDone) {
				t.Fatal(err)
			}
			if err = m.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
