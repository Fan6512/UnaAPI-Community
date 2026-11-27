package mysqlrepo

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
)

func TestMappingPricingRevisionRejectsUnderModelLock(t *testing.T) {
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
				mock.ExpectQuery("SELECT model FROM channel_mappings WHERE id").WithArgs("mapping").WillReturnRows(sqlmock.NewRows([]string{"model"}).AddRow("old-model"))
			}
			oldModel := "model"
			if !create {
				oldModel = "old-model"
			}
			mock.ExpectQuery(`SELECT model,revision FROM model_pricing WHERE model IN \(\?,\?\) ORDER BY model FOR SHARE`).WithArgs(oldModel, "model").WillReturnRows(sqlmock.NewRows([]string{"model", "revision"}).AddRow("model", 2))
			mock.ExpectQuery("SELECT active_price_operation_id FROM model_pricing WHERE model=").WithArgs("model").WillReturnRows(sqlmock.NewRows([]string{"active_price_operation_id"}).AddRow(nil))
			mock.ExpectRollback()
			_, err = New(db).ApplyMappingMutation(context.Background(), channeladmin.MappingMutation{
				Create: create, ExpectedPricingRevision: 1,
				Mapping: billing.ChannelMapping{ID: "mapping", ChannelID: "channel", Model: "model"},
			})
			if !errors.Is(err, channeladmin.ErrPricingRevisionConflict) {
				t.Fatalf("expected pricing CAS rejection: %v", err)
			}
			if err = mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
