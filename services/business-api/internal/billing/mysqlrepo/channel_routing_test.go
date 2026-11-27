package mysqlrepo

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
)

func TestMappingRoutingGuardRollsBackBeforeWrites(t *testing.T) {
	for _, create := range []bool{false, true} {
		t.Run(map[bool]string{false: "update", true: "create"}[create], func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO admin_command_receipts").WillReturnResult(sqlmock.NewResult(1, 1))
			if !create {
				mock.ExpectQuery("SELECT model FROM channel_mappings WHERE id").WithArgs("mapping").WillReturnRows(sqlmock.NewRows([]string{"model"}).AddRow("model"))
			}
			mock.ExpectQuery("SELECT model,revision FROM model_pricing .*FOR SHARE").WithArgs("model", "model").WillReturnRows(sqlmock.NewRows([]string{"model", "revision"}).AddRow("model", 1))
			mock.ExpectQuery("SELECT active_price_operation_id FROM model_pricing WHERE model=").WithArgs("model").WillReturnRows(sqlmock.NewRows([]string{"active_price_operation_id"}).AddRow(nil))
			if create {
				mock.ExpectQuery("SELECT .* FROM model_pricing WHERE model=").WithArgs("model").WillReturnRows(legacyTextPricingRows("model"))
			}
			mock.ExpectQuery("SELECT name FROM upstream_channels .*FOR UPDATE").WithArgs("channel").WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("channel"))
			excludedID := ""
			if !create {
				excludedID = "mapping"
			}
			mock.ExpectQuery(`SELECT COUNT\(\*\) FROM channel_mappings WHERE channel_id=\? AND id<>\? AND \(priority<>\? OR weight<>\?\)`).WithArgs("channel", excludedID, int64(10), int64(2)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
			mock.ExpectRollback()
			_, err = New(db).ApplyMappingMutation(context.Background(), channeladmin.MappingMutation{Create: create, RequireConsistentRouting: true, Mapping: billing.ChannelMapping{ID: "mapping", Model: "model", ChannelID: "channel", Priority: 10, Weight: 2}})
			if !errors.Is(err, channeladmin.ErrRoutingConflict) {
				t.Fatalf("routing conflict not rejected: %v", err)
			}
			if err = mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConsistentChannelRoutingQueryFailureFailsClosed(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	source := errors.New("routing lookup unavailable")
	mock.ExpectQuery("SELECT COUNT.*FROM channel_mappings").WithArgs("channel", "", int64(10), int64(2)).WillReturnError(source)
	if err = requireConsistentChannelRoutingTx(context.Background(), tx, "channel", "", 10, 2); !errors.Is(err, source) {
		t.Fatalf("missing route data accepted: %v", err)
	}
	mock.ExpectRollback()
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
