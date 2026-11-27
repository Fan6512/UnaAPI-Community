package mysqlrepo

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestModelAvailabilitySQLReadinessContract(t *testing.T) {
	for _, required := range []string{"m.status='active'", "c.status='active'", "m.newapi_channel_id>0", "m.synced_version=m.desired_version", "c.synced_version=c.desired_version", "p.input_price IS NOT NULL AND p.output_price IS NOT NULL", "p.unit_price IS NOT NULL", "p.status='active' AND p.v1_status='enabled'"} {
		if !strings.Contains(modelAvailabilitySQL, required) {
			t.Fatalf("missing readiness predicate %q", required)
		}
	}
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(regexp.QuoteMeta(modelAvailabilitySQL)).WillReturnRows(sqlmock.NewRows([]string{"model", "serving", "priced", "synced"}).AddRow("configured", true, true, true).AddRow("paused", false, true, true).AddRow("no-price", true, false, true).AddRow("no-channel", true, true, false))
	items, err := New(db).ListModelAvailability(context.Background())
	if err != nil || len(items) != 4 || !items[0].HasSyncedChannel || items[1].Serving || items[2].HasPricing || items[3].HasSyncedChannel {
		t.Fatalf("wrong readiness facts: %+v %v", items, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
