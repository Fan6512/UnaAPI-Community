package mysqlrepo

import (
	"context"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"strings"
	"testing"
)

func TestEnabledMetadataRevisionFansOutAtomicallyAndReplaysConvergence(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "confirmed", true: "outbox_failure_rolls_back"}[fail], func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mutation := pricingMutationForRepository()
			mutation.Create = false
			mutation.ExpectedRevision = 1
			mutation.Pricing.V1Status = billing.V1Enabled
			mutation.Pricing.Serving = true
			// 元数据仍沿现 fanout；已开放售价变更由独立受控 operation 拥有。
			mutation.Pricing.DisplayName = "Una Text Edited"
			costIn, costOut := billing.Price(400000), billing.Price(800000)
			mutation.Pricing.CostInputPrice, mutation.Pricing.CostOutputPrice = &costIn, &costOut
			at := mutation.At
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO admin_command_receipts").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("SELECT .* FROM model_pricing").WithArgs("una-text").WillReturnRows(sqlmock.NewRows(strings.Split(pricingColumnsWithRevision, ",")).AddRow(mutation.Pricing.ID, "una-text", "Una Text", "una", "text", "per_token", "1.000000", "2.000000", nil, "1.0000", "0.400000", "0.800000", nil, nil, "enabled", "active", true, at, at, nil, 1))
			mock.ExpectQuery("SELECT active_price_operation_id FROM model_pricing WHERE model=\\?").WithArgs("una-text").WillReturnRows(sqlmock.NewRows([]string{"active_price_operation_id"}).AddRow(nil))
			mock.ExpectExec("UPDATE model_pricing SET").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("SELECT c.id FROM upstream_channels").WithArgs("una-text").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("channel-a").AddRow("channel-b"))
			mock.ExpectQuery("SELECT id,newapi_channel_id,desired_version FROM channel_mappings").WithArgs("una-text").WillReturnRows(sqlmock.NewRows([]string{"id", "newapi_channel_id", "desired_version"}).AddRow("map-a", 10, 2).AddRow("map-b", 20, 3))
			for _, id := range []string{"channel-a", "channel-b"} {
				mock.ExpectQuery("SELECT classification FROM channel_mirror_state").WithArgs(id).WillReturnRows(sqlmock.NewRows([]string{"classification"}).AddRow("ready"))
			}
			for i, id := range []string{"map-a", "map-b"} {
				mock.ExpectExec("UPDATE channel_mappings SET desired_version").WithArgs(at, id, uint64(i+2)).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("UPDATE upstream_channels SET synced_version=NULL").WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 1))
				if fail && i == 1 {
					mock.ExpectExec("INSERT INTO outbox_events").WillReturnError(errors.New("injected outbox failure"))
					break
				}
				mock.ExpectExec("INSERT INTO outbox_events").WillReturnResult(sqlmock.NewResult(0, 1))
			}
			if fail {
				mock.ExpectRollback()
			} else {
				mock.ExpectExec("INSERT INTO model_pricing_revisions").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("INSERT INTO audit_logs").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("UPDATE admin_command_receipts SET outcome").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
				mock.ExpectQuery("SELECT m.id,m.newapi_channel_id,o.status").WillReturnRows(sqlmock.NewRows([]string{"id", "newapi_channel_id", "status"}).AddRow("map-a", 10, "completed").AddRow("map-b", 20, "completed"))
				mock.ExpectExec("UPDATE admin_command_receipts SET response_json").WillReturnResult(sqlmock.NewResult(0, 1))
			}
			result, err := New(db).ApplyPricingMutation(context.Background(), mutation)
			if (err != nil) != fail {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if !fail && (result.Revision != 2 || result.ServingResult == nil || result.ServingResult.Converging || len(result.ServingResult.Mappings) != 2) {
				t.Fatalf("unconfirmed: %+v", result)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExecutionPricingContractCannotBeRemovedByPriceRevision(t *testing.T) {
	for _, state := range []struct {
		name, admission string
		serving         bool
		mappings        int
	}{
		{"enabled_serving", "enabled", true, 0},
		{"enabled_stopped_retains_old_operations", "enabled", false, 0},
		{"candidate_serving", "candidate", true, 0},
		{"candidate_with_mapping", "candidate", false, 1},
	} {
		t.Run(state.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mutation := pricingMutationForRepository()
			mutation.Create, mutation.ExpectedRevision = false, 1
			mutation.Pricing.Type, mutation.Pricing.Unit = billing.TypeImage, billing.PerImage
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO admin_command_receipts").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("SELECT .* FROM model_pricing .*FOR UPDATE").WithArgs("una-text").WillReturnRows(sqlmock.NewRows(strings.Split(pricingColumnsWithRevision, ",")).AddRow(mutation.Pricing.ID, "una-text", "Una Text", "una", "text", "per_token", "1.000000", "2.000000", nil, "1.0000", "0.400000", "0.800000", nil, nil, state.admission, "active", state.serving, mutation.At, mutation.At, nil, 1))
			mock.ExpectQuery("SELECT active_price_operation_id FROM model_pricing WHERE model=\\?").WithArgs("una-text").WillReturnRows(sqlmock.NewRows([]string{"active_price_operation_id"}).AddRow(nil))
			mock.ExpectRollback()
			if _, err := New(db).ApplyPricingMutation(context.Background(), mutation); !errors.Is(err, billing.ErrStateTransition) {
				t.Fatalf("conversion error=%v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
