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
	mysqlDriver "github.com/go-sql-driver/mysql"
)

func pricingMutationForRepository() billing.PricingMutation {
	input, output := billing.Price(1_000_000), billing.Price(2_000_000)
	return billing.PricingMutation{
		Create:  true,
		Pricing: billing.ModelPricing{ID: "11111111111111111111111111111111", Model: "una-text", DisplayName: "Una Text", Provider: "una", Type: billing.TypeText, Unit: billing.PerToken, InputPrice: &input, OutputPrice: &output, CacheHitRatio: billing.FullPrice, V1Status: billing.V1Candidate, Status: billing.PricingActive},
		Actor:   billing.PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up", RequestID: "req-1", IP: "127.0.0.1"},
		Reason:  "建立价格", IdempotencyKey: "idem-create-00000001", RequestHash: "hash", At: time.Date(2026, 7, 20, 8, 0, 0, 0, time.UTC),
	}
}

func TestApplyPricingMutationRollsBackWhenAuditFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	mutation := pricingMutationForRepository()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO admin_command_receipts")).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT .* FROM model_pricing").WithArgs("una-text").WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO model_pricing")).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO model_pricing_revisions")).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO audit_logs")).WillReturnError(errors.New("audit unavailable"))
	mock.ExpectRollback()

	if _, err := repo.ApplyPricingMutation(context.Background(), mutation); err == nil {
		t.Fatal("expected audit failure")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyPricingMutationReplaysSuccessfulReceipt(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	mutation := pricingMutationForRepository()
	expected := billing.VersionedModelPricing{Pricing: mutation.Pricing, Revision: 1}
	payload, _ := json.Marshal(expected)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO admin_command_receipts")).WillReturnError(&mysqlDriver.MySQLError{Number: 1062, Message: "duplicate"})
	mock.ExpectRollback()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT request_hash,outcome,response_json FROM admin_command_receipts")).WithArgs(mutation.Actor.UserID, "billing.model.create", mutation.IdempotencyKey).WillReturnRows(sqlmock.NewRows([]string{"request_hash", "outcome", "response_json"}).AddRow(mutation.RequestHash, "succeeded", payload))

	result, err := repo.ApplyPricingMutation(context.Background(), mutation)
	if err != nil {
		t.Fatal(err)
	}
	if result.Revision != 1 || result.Pricing.Model != "una-text" {
		t.Fatalf("unexpected replay: %+v", result)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestServingReceiptNoChangeRequiresExactStoredResponse(t *testing.T) {
	for _, matched := range []int{0, 1} {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		result := billing.VersionedModelPricing{Revision: 2}
		response, _ := json.Marshal(result)
		mock.ExpectExec("UPDATE admin_command_receipts SET response_json").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM admin_command_receipts WHERE id=? AND outcome='succeeded' AND response_json=CAST(? AS JSON)")).WithArgs("receipt", string(response)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(matched))
		err = New(db).updatePricingReceiptResponse(context.Background(), "receipt", result)
		if (err == nil) != (matched == 1) {
			t.Fatal("zero changed rows was not verified against exact stored receipt")
		}
		if err = mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
}

func TestServingMirrorResultReportsPerMappingConvergence(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)

	mock.ExpectQuery("SELECT m.id,m.newapi_channel_id,o.status FROM outbox_events").
		WithArgs("receipt-1").
		WillReturnRows(sqlmock.NewRows([]string{"id", "newapi_channel_id", "status"}).
			AddRow("mapping-a", 41, "completed").
			AddRow("mapping-b", nil, "retry"))

	result, err := repo.servingMirrorResult(context.Background(), "receipt-1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "partially_applied" || !result.Converging || len(result.Mappings) != 2 {
		t.Fatalf("unexpected convergence result: %+v", result)
	}
	if !result.Mappings[0].Pushed || result.Mappings[0].NewAPIChannelID == nil || *result.Mappings[0].NewAPIChannelID != 41 || result.Mappings[0].ErrorCode != "" {
		t.Fatalf("unexpected completed mapping: %+v", result.Mappings[0])
	}
	if result.Mappings[1].Pushed || result.Mappings[1].NewAPIChannelID != nil || result.Mappings[1].ErrorCode != "MIRROR_PENDING" {
		t.Fatalf("unexpected pending mapping: %+v", result.Mappings[1])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyPricingMutationReplaysConvergingServingReceipt(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	mutation := pricingMutationForRepository()
	mutation.Create = false
	serving := false
	mutation.Serving = &serving
	mutation.ExpectedRevision = 1
	expected := billing.VersionedModelPricing{
		Pricing:  mutation.Pricing,
		Revision: 2,
		ServingResult: &billing.ServingResult{
			State:      "partially_applied",
			Mappings:   []billing.ServingMappingResult{{MappingID: "mapping-a", ErrorCode: "MIRROR_PENDING"}},
			Converging: true,
		},
	}
	payload, _ := json.Marshal(expected)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO admin_command_receipts")).WillReturnError(&mysqlDriver.MySQLError{Number: 1062, Message: "duplicate"})
	mock.ExpectRollback()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT request_hash,outcome,response_json FROM admin_command_receipts")).
		WithArgs(mutation.Actor.UserID, "billing.model.takedown", mutation.IdempotencyKey).
		WillReturnRows(sqlmock.NewRows([]string{"request_hash", "outcome", "response_json"}).AddRow(mutation.RequestHash, "succeeded", payload))

	result, err := repo.ApplyPricingMutation(context.Background(), mutation)
	var convergence *billing.ServingConvergenceError
	if !errors.As(err, &convergence) || convergence.Pending != 1 {
		t.Fatalf("expected replayed convergence error, result=%+v err=%v", result, err)
	}
	if result.ServingResult == nil || !result.ServingResult.Converging {
		t.Fatalf("expected stored convergence result, got %+v", result)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

const imageFixtureFingerprint = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const imageCandidateEvidence = `{"image_contract":{"version":1,"state":"planned","scope":"real","supplier":"una","upstream_model":"upstream","channel_id":"channel-id","base_url":"https://synthetic.invalid","credential_fingerprint":"` + imageFixtureFingerprint + `","currency":"CNY","unit":"per_image","operation":"generation","size":"NOT_APPLICABLE","all_allowed_sizes_confirmed":false,"price_source":"synthetic","rules_source":"","contract_version":"","effective_from":"2026-01-01T00:00:00Z","success_rule":"final_output","zero_output_rule":"hold","failure_rule":"hold","timeout_rule":"hold","partial_rule":"hold","input_image_rule":"NOT_APPLICABLE"},"image_capabilities":{"version":1,"operation":"generation","request_profile":"ark_images","size_mode":"tiers","default_size":"2K","allowed_sizes":["2K"],"custom_size":null,"max_n":1,"streaming":false,"quality_values":[],"style_values":[],"output_formats":[],"supports_watermark":false,"rules_source":"","confirmed":false}}`

func TestImageCandidatePricingAndMappingCommitTogether(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mutation := pricingMutationForRepository()
	cost := billing.Price(200000)
	mutation.Pricing.Type, mutation.Pricing.Unit = billing.TypeImage, billing.PerImage
	mutation.Pricing.UnitPrice, mutation.Pricing.CostUnitPrice = &cost, &cost
	mutation.Pricing.InputPrice, mutation.Pricing.OutputPrice = nil, nil

	mutation.ImageCandidateMapping = &billing.ChannelMapping{
		Model: mutation.Pricing.Model, ChannelID: "channel-id", ChannelName: "name", UpstreamModel: "upstream",
		Priority: 100, Weight: 1, CostRatio: billing.FullPrice, Status: billing.MappingDisabled, VerificationEvidence: json.RawMessage(imageCandidateEvidence),
	}
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO admin_command_receipts").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT .* FROM model_pricing").WithArgs(mutation.Pricing.Model).WillReturnError(sql.ErrNoRows)
	mock.ExpectExec("INSERT INTO model_pricing").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE model_pricing SET serving=FALSE").WithArgs(mutation.Pricing.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT name FROM upstream_channels").WithArgs("channel-id").WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("name"))
	mock.ExpectQuery("SELECT classification FROM channel_mirror_state").WithArgs("channel-id").WillReturnRows(sqlmock.NewRows([]string{"classification"}).AddRow("ready"))
	mock.ExpectQuery("SELECT COUNT").WithArgs("channel-id", "", 100, 1).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery("SELECT c.provider,cc.secret_fingerprint,c.base_url").WithArgs("channel-id").
		WillReturnRows(sqlmock.NewRows([]string{"provider", "fingerprint", "url"}).AddRow("una", imageFixtureFingerprint, "https://synthetic.invalid"))
	mock.ExpectExec("INSERT INTO channel_mappings").WithArgs(sqlmock.AnyArg(), "channel-id", mutation.Pricing.Model, "name", "upstream", 100, 1, "1.0000", "disabled", imageCandidateEvidence, mutation.At, mutation.At).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO model_pricing_revisions").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO audit_logs").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE admin_command_receipts").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	result, err := New(db).ApplyPricingMutation(context.Background(), mutation)
	if err != nil || result.Pricing.Serving || result.Pricing.V1Status != billing.V1Candidate || result.Revision != 1 {
		t.Fatalf("unexpected candidate result: %+v err=%v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
