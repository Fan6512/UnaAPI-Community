package mysqlrepo

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/go-sql-driver/mysql"
)

func TestImageConfirmationLocksCandidateAndFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		revision, mappingVersion uint64
		fingerprint              string
		want                     error
	}{
		{"price CAS", 2, 1, imageFixtureFingerprint, channeladmin.ErrPricingRevisionConflict},
		{"mapping CAS", 1, 2, imageFixtureFingerprint, channeladmin.ErrVersionConflict},
		{"credential fingerprint changed", 1, 1, "different", channeladmin.ErrValidation},
		{"missing E2E receipt", 1, 1, imageFixtureFingerprint, billing.ErrPublicationUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			now := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
			input := channeladmin.ImageConfirmation{Model: "image-model", ChannelID: "channel-id", ExpectedVersion: 1, ExpectedPricingRevision: 1,
				ExpectedChannelVersion: 3, ExpectedCredentialVersion: 4, ProcurementPrice: "0.100000", PriceSource: "synthetic",
				RulesSource: "fixed price", CapabilitySource: "size documentation", ContractVersion: "v1",
				EffectiveFrom: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), AllAllowedSizesConfirmed: true, Reason: "review"}
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO admin_command_receipts").WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectQuery("SELECT .* FROM model_pricing .*FOR UPDATE").WithArgs(input.Model).
				WillReturnRows(sqlmock.NewRows(make([]string, 21)).AddRow("price", input.Model, "Image Model", "una", "image", "per_image",
					nil, nil, "0.500000", "1.0000", nil, nil, "0.100000", nil, "candidate", "active", false, now, now, nil, tc.revision))
			if tc.revision == 1 {
				mock.ExpectQuery("SELECT EXISTS.*model_pricing_revisions").WillReturnRows(sqlmock.NewRows([]string{"frozen"}).AddRow(false))
				mock.ExpectQuery("FROM upstream_channels c JOIN channel_credentials .*FOR UPDATE").WithArgs(input.ChannelID).
					WillReturnRows(sqlmock.NewRows(make([]string, 8)).AddRow("name", "una", "https://synthetic.invalid", "openai-compatible", "active", 3, tc.fingerprint, 4))
				mock.ExpectQuery("FROM channel_mappings WHERE id=.*FOR UPDATE").WithArgs("original-mapping").
					WillReturnRows(sqlmock.NewRows(make([]string, 15)).AddRow("original-mapping", input.ChannelID, input.Model, "name", nil,
						"upstream", 100, 1, "1.0000", "disabled", tc.mappingVersion, nil, imageCandidateEvidence, now, now))
			}
			if tc.want == billing.ErrPublicationUnavailable {
				mock.ExpectQuery("SELECT EXISTS.*FROM channel_mappings").WithArgs(input.Model, "original-mapping").
					WillReturnRows(sqlmock.NewRows([]string{"competing"}).AddRow(false))
			}
			mock.ExpectRollback()
			_, err = New(db).ConfirmImageCandidate(context.Background(), channeladmin.Actor{UserID: "admin"}, "original-mapping", input, "idem-123", "hash", now)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestImageConfirmationReplaysOneReceipt(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO admin_command_receipts").WillReturnError(&mysql.MySQLError{Number: 1062})
	mock.ExpectRollback()
	mock.ExpectQuery("SELECT request_hash,outcome,response_json FROM admin_command_receipts").
		WithArgs("admin", "channel.mapping.confirm_image", "same-key").
		WillReturnRows(sqlmock.NewRows([]string{"hash", "outcome", "result"}).AddRow("same-hash", "succeeded", `{"id":"original-mapping","desired_version":2,"model_state":"enabled","serving":false}`))
	view, err := New(db).ConfirmImageCandidate(context.Background(), channeladmin.Actor{UserID: "admin"}, "original-mapping", channeladmin.ImageConfirmation{}, "same-key", "same-hash", time.Now())
	if err != nil || view.ID != "original-mapping" || view.DesiredVersion != 2 || view.Serving == nil || *view.Serving {
		t.Fatalf("unexpected replay: %+v %v", view, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
