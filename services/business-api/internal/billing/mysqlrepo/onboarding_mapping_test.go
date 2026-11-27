package mysqlrepo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

func onboardingFixture(t *testing.T) (billing.ModelPricing, channeladmin.MappingMutation, map[string]any) {
	t.Helper()
	cost, cache := billing.Price(1000000), billing.FullPrice
	pricing := billing.ModelPricing{Model: "model", Type: billing.TypeText, Unit: billing.PerToken, Status: billing.PricingActive, V1Status: billing.V1Enabled, CostInputPrice: &cost, CostOutputPrice: &cost, CostCacheHitRatio: &cache}
	mutation := channeladmin.MappingMutation{RequireOnboardingEvidence: true, ExpectedPricingRevision: 1, Mapping: billing.ChannelMapping{Model: "model", ChannelID: "channel", CostRatio: 20000}}
	evidence := map[string]any{"price_source": map[string]any{"kind": "manual_account", "reference": "synthetic", "currency": "CNY", "unit": "per_million_tokens", "channel_id": "channel", "observed_at": "2026-10-24T00:00:00Z", "input": "2.000000", "output": "2.000000"}, "compatibility_confirmed": true, "upstream_call_verified": false, "pricing_revision": 1}
	return pricing, mutation, evidence
}

func TestOnboardingMappingEvidenceAndExactCost(t *testing.T) {
	for _, name := range []string{"valid", "forged_input", "different_output", "wrong_channel", "wrong_currency", "wrong_unit", "missing_source", "wrong_kind", "empty_reference", "bad_observed", "incompatible", "false_call_claim", "missing_call_state", "wrong_revision", "missing_revision", "deprecated", "disabled", "nontext", "unit", "missing_cost", "cache_discount", "missing_cache", "negative_base", "overflow_base", "zero_mismatch", "all_zero", "all_zero_bad_ratio", "zero_input", "fractional_exact", "rounded_ratio", "max_bound", "overflow_actual", "excess_precision", "unknown_field"} {
		t.Run(name, func(t *testing.T) {
			pricing, mutation, evidence := onboardingFixture(t)
			source := evidence["price_source"].(map[string]any)
			price := func(v billing.Price) *billing.Price { return &v }
			ratio := func(v billing.Ratio) *billing.Ratio { return &v }
			wantValid := false
			switch name {
			case "valid":
				wantValid = true
			case "forged_input":
				source["input"] = "3"
			case "different_output":
				source["output"] = "4"
			case "wrong_channel":
				source["channel_id"] = "another"
			case "wrong_currency":
				source["currency"] = "USD"
			case "wrong_unit":
				source["unit"] = "per_token"
			case "missing_source":
				delete(evidence, "price_source")
			case "wrong_kind":
				source["kind"] = "unknown"
			case "empty_reference":
				source["reference"] = " "
			case "bad_observed":
				source["observed_at"] = "yesterday"
			case "incompatible":
				evidence["compatibility_confirmed"] = false
			case "false_call_claim":
				evidence["upstream_call_verified"] = true
			case "missing_call_state":
				delete(evidence, "upstream_call_verified")
			case "wrong_revision":
				evidence["pricing_revision"] = 2
			case "missing_revision":
				delete(evidence, "pricing_revision")
			case "deprecated":
				pricing.Status = billing.PricingDeprecated
			case "disabled":
				pricing.V1Status = billing.V1Candidate
			case "nontext":
				pricing.Type = billing.TypeImage
			case "unit":
				pricing.Unit = billing.PerImage
			case "missing_cost":
				pricing.CostInputPrice = nil
			case "cache_discount":
				pricing.CostCacheHitRatio = ratio(5000)
			case "missing_cache":
				pricing.CostCacheHitRatio = nil
			case "negative_base":
				pricing.CostInputPrice = price(-1)
			case "overflow_base":
				pricing.CostInputPrice = price(billing.Price(1 << 62))
			case "zero_mismatch":
				pricing.CostInputPrice = price(0)
			case "all_zero", "all_zero_bad_ratio":
				pricing.CostInputPrice, pricing.CostOutputPrice = price(0), price(0)
				source["input"], source["output"] = "0", "0"
				if name == "all_zero" {
					mutation.Mapping.CostRatio = billing.FullPrice
					wantValid = true
				}
			case "zero_input":
				pricing.CostInputPrice = price(0)
				source["input"] = "0"
				wantValid = true
			case "fractional_exact":
				mutation.Mapping.CostRatio = 15000
				source["input"], source["output"] = "1.5", "1.500000"
				wantValid = true
			case "rounded_ratio":
				pricing.CostInputPrice, pricing.CostOutputPrice = price(3000000), price(3000000)
				mutation.Mapping.CostRatio = 6667
			case "max_bound":
				pricing.CostInputPrice, pricing.CostOutputPrice = price(billing.MaxUnitPrice), price(billing.MaxUnitPrice)
				source["input"], source["output"] = "9999.999999", "9999.999999"
				mutation.Mapping.CostRatio = billing.FullPrice
				wantValid = true
			case "overflow_actual":
				source["input"] = "9999999999999999999999999"
			case "excess_precision":
				source["input"] = "2.0000001"
			case "unknown_field":
				evidence["untrusted"] = true
			}
			mutation.Mapping.VerificationEvidence, _ = json.Marshal(evidence)
			err := validateOnboardingMapping(pricing, mutation)
			if (err == nil) != wantValid || err != nil && !errors.Is(err, channeladmin.ErrValidation) {
				t.Fatalf("validation=%v wantValid=%v", err, wantValid)
			}
		})
	}
}

// 重放已提交 receipt 不读取后来发生变化的模型事实，避免响应丢失后被新状态挡住。
func TestOnboardingMappingReceiptPrecedesCurrentPricing(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	saved := channeladmin.MappingView{ID: "mapping", Model: "model", DesiredVersion: 1}
	response, _ := json.Marshal(saved)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO admin_command_receipts").WillReturnError(&mysqlDriver.MySQLError{Number: 1062})
	mock.ExpectRollback()
	mock.ExpectQuery("SELECT request_hash,outcome,response_json FROM admin_command_receipts").WithArgs("actor", "channel.mapping.create", "key").WillReturnRows(sqlmock.NewRows([]string{"request_hash", "outcome", "response_json"}).AddRow("hash", "succeeded", response))
	got, err := New(db).ApplyMappingMutation(context.Background(), channeladmin.MappingMutation{Create: true, RequireOnboardingEvidence: true, ExpectedPricingRevision: 1, Actor: channeladmin.Actor{UserID: "actor"}, IdempotencyKey: "key", RequestHash: "hash"})
	if err != nil || got.ID != saved.ID {
		t.Fatalf("replay=%+v err=%v", got, err)
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestOnboardingPersistsDisabledImageMappingOnExistingPrice(t *testing.T) {
	for _, strict := range []bool{false, true} {
		t.Run(fmt.Sprintf("onboarding=%t", strict), func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			now := pricingMutationForRepository().At
			// The second account has its own supplier URL, upstream ID, and tiers.
			evidence := strings.ReplaceAll(imageCandidateEvidence, "channel-id", "channel-b")
			evidence = strings.ReplaceAll(evidence, "synthetic.invalid", "second.invalid")
			evidence = strings.ReplaceAll(evidence, "2K", "4K")
			evidence = `{"pricing_revision":3,` + evidence[1:]
			mutation := channeladmin.MappingMutation{
				Create: true, RequireOnboardingEvidence: strict, ExpectedPricingRevision: 3,
				Actor: channeladmin.Actor{UserID: "actor"}, RequestHash: "hash", IdempotencyKey: "key", At: now,
				Mapping: billing.ChannelMapping{ID: "mapping-b", ChannelID: "channel-b", ChannelName: "channel b",
					Model: "img", UpstreamModel: "upstream", Priority: 50, Weight: 1, Status: billing.MappingDisabled,
					CostRatio: 20000, VerificationEvidence: json.RawMessage(evidence)},
			}
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO admin_command_receipts").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("SELECT model,revision FROM model_pricing").WithArgs("img", "img").WillReturnRows(sqlmock.NewRows([]string{"model", "revision"}).AddRow("img", 3))
			mock.ExpectQuery("SELECT active_price_operation_id").WithArgs("img").WillReturnRows(sqlmock.NewRows([]string{"active_price_operation_id"}).AddRow(nil))
			mock.ExpectQuery("SELECT .* FROM model_pricing WHERE model").WithArgs("img").
				WillReturnRows(sqlmock.NewRows(pricingColumnNames).AddRow("pricing", "img", "Image", "una", "image", "per_image", nil, nil, "0.8", "1", nil, nil, "0.3", nil, "enabled", "active", true, now, now, nil))
			mock.ExpectQuery("SELECT name FROM upstream_channels").WithArgs("channel-b").WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("channel b"))
			mock.ExpectQuery("SELECT classification FROM channel_mirror_state").WithArgs("channel-b").
				WillReturnRows(sqlmock.NewRows([]string{"classification"}).AddRow("ready"))
			mock.ExpectQuery("SELECT c.provider,cc.secret_fingerprint,c.base_url").WithArgs("channel-b").
				WillReturnRows(sqlmock.NewRows([]string{"provider", "fingerprint", "url"}).AddRow("una", imageFixtureFingerprint, "https://second.invalid"))
			mock.ExpectExec("INSERT INTO channel_mappings").WithArgs("mapping-b", "channel-b", "img", "channel b", "upstream", 50, 1, "2.0000", "disabled", evidence, now, now).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("INSERT INTO audit_logs").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("UPDATE admin_command_receipts").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			got, err := New(db).ApplyMappingMutation(context.Background(), mutation)
			if err != nil || got.ChannelID != "channel-b" || got.Status != "disabled" || string(got.VerificationEvidence) != evidence || got.Outbox.Status != "" {
				t.Fatalf("mapping=%+v err=%v", got, err)
			}
			if err = mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}

		})
	}
}

func TestApplyDeclaredImageMappingPatch(t *testing.T) {
	confirmed := strings.NewReplacer(
		`"state":"planned"`, `"state":"confirmed"`,
		`"all_allowed_sizes_confirmed":false`, `"all_allowed_sizes_confirmed":true`,
		`"rules_source":""`, `"rules_source":"synthetic"`,
		`"contract_version":""`, `"contract_version":"v1"`,
		`"confirmed":false`, `"confirmed":true`, "ark_images", "openai_images",
	).Replace(imageCandidateEvidence)
	for _, tc := range []struct {
		name, evidence, supplier, url, fingerprint string
		active, ratioChanged                       bool
		want                                       error
	}{
		{name: "disabled maintenance", evidence: imageCandidateEvidence, supplier: "una", url: "https://synthetic.invalid", fingerprint: imageFixtureFingerprint},
		{name: "cannot confirm even while disabled", evidence: confirmed, want: billing.ErrImagePricingFrozen},
		{name: "cannot confirm and activate", evidence: confirmed, active: true, want: billing.ErrImagePricingFrozen},
		{name: "cannot remove declaration", evidence: `{}`, want: billing.ErrImagePricingFrozen},
		{name: "cannot replace cost ratio", evidence: imageCandidateEvidence, ratioChanged: true, want: billing.ErrImagePricingFrozen},
		{name: "cannot replace price revision evidence", evidence: `{"pricing_revision":2,` + imageCandidateEvidence[1:], want: billing.ErrImagePricingFrozen},
		{name: "cannot replace supplier", evidence: strings.Replace(imageCandidateEvidence, `"supplier":"una"`, `"supplier":"other"`, 1), want: billing.ErrImagePricingFrozen},
		{name: "cannot replace URL", evidence: strings.Replace(imageCandidateEvidence, "synthetic.invalid", "other.invalid", 1), want: billing.ErrImagePricingFrozen},
		{name: "cannot replace upstream", evidence: strings.Replace(imageCandidateEvidence, `"upstream_model":"upstream"`, `"upstream_model":"other"`, 1), want: billing.ErrImagePricingFrozen},
		{name: "cannot replace fingerprint", evidence: strings.Replace(imageCandidateEvidence, imageFixtureFingerprint, strings.Repeat("b", 64), 1), want: billing.ErrImagePricingFrozen},
		{name: "rechecks channel identity with no client onboarding flag", evidence: imageCandidateEvidence, supplier: "una", url: "https://changed.invalid", fingerprint: imageFixtureFingerprint, want: channeladmin.ErrValidation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			now := pricingMutationForRepository().At
			m := billing.ChannelMapping{ID: "mapping", ChannelID: "channel-id", ChannelName: "channel",
				Model: "img", UpstreamModel: "upstream", Priority: 99, Weight: 1, Status: billing.MappingDisabled,
				CostRatio: billing.FullPrice, VerificationEvidence: json.RawMessage(tc.evidence)}
			if tc.active {
				m.Status = billing.MappingActive
			}
			if tc.ratioChanged {
				m.CostRatio = 20000
			}
			if tc.name == "cannot replace upstream" {
				m.UpstreamModel = "other"
			}
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO admin_command_receipts").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("SELECT model FROM channel_mappings WHERE id=").WithArgs("mapping").WillReturnRows(sqlmock.NewRows([]string{"model"}).AddRow("img"))
			mock.ExpectQuery("SELECT model,revision FROM model_pricing").WithArgs("img", "img").WillReturnRows(sqlmock.NewRows([]string{"model", "revision"}).AddRow("img", 3))
			mock.ExpectQuery("SELECT active_price_operation_id").WithArgs("img").WillReturnRows(sqlmock.NewRows([]string{"active_price_operation_id"}).AddRow(nil))
			mock.ExpectQuery("SELECT name FROM upstream_channels").WithArgs("channel-id").WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("channel"))
			mock.ExpectQuery("SELECT .* FROM channel_mappings WHERE id=.*FOR UPDATE").WithArgs("mapping").
				WillReturnRows(sqlmock.NewRows(strings.Split(mappingColumns, ",")).AddRow("mapping", "channel-id", "img", "channel", nil, "upstream", 100, 1, "1.0000", "disabled", 1, nil, imageCandidateEvidence, now, now))
			mock.ExpectQuery("SELECT classification FROM channel_mirror_state").WithArgs("channel-id").WillReturnRows(sqlmock.NewRows([]string{"classification"}).AddRow("ready"))
			if tc.supplier != "" {
				mock.ExpectQuery("SELECT .* FROM model_pricing WHERE model").WithArgs("img").
					WillReturnRows(sqlmock.NewRows(pricingColumnNames).AddRow("pricing", "img", "Image", "una", "image", "per_image", nil, nil, "0.8", "1", nil, nil, "0.3", nil, "candidate", "active", false, now, now, nil))
				mock.ExpectQuery("SELECT c.provider,cc.secret_fingerprint,c.base_url").WithArgs("channel-id").
					WillReturnRows(sqlmock.NewRows([]string{"provider", "fingerprint", "url"}).AddRow(tc.supplier, tc.fingerprint, tc.url))
			}
			if tc.want != nil {
				mock.ExpectRollback()
			} else {
				mock.ExpectExec("UPDATE channel_mappings SET model=").WithArgs("img", "channel", "upstream", 99, 1, "1.0000", "disabled", tc.evidence, now, "mapping", 1).
					WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("INSERT INTO audit_logs").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("UPDATE admin_command_receipts").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}
			got, err := New(db).ApplyMappingMutation(context.Background(), channeladmin.MappingMutation{
				Mapping: m, ExpectedVersion: 1, Actor: channeladmin.Actor{UserID: "actor"},
				RequestHash: "hash", IdempotencyKey: "key", At: now,
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("error=%v, want %v", err, tc.want)
			}
			if err == nil && (got.DesiredVersion != 2 || got.Status != "disabled" || got.Outbox.Status != "") {
				t.Fatalf("unexpected saved candidate: %+v", got)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestChannelUpdateAndCredentialRotationSkipCandidateMirrorVersion(t *testing.T) {
	for _, kind := range []string{"update", "credential"} {
		t.Run(kind, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			at := pricingMutationForRepository().At
			ch := channeladmin.Channel{ID: "channel-id", Name: "renamed", Provider: "una", AdapterType: "openai-compatible",
				BaseURL: "https://synthetic.invalid", Settings: json.RawMessage(`{}`), Status: "active", DefaultWeight: 1}
			mutation := channeladmin.ChannelMutation{Kind: kind, Channel: ch, ExpectedVersion: 2, At: at,
				Actor: channeladmin.Actor{UserID: "actor"}, RequestHash: "hash", IdempotencyKey: "key",
				ExpectedCredentialVersion: 2, Envelope: &channeladmin.SecretEnvelope{}, Credential: &channeladmin.CredentialMetadata{}}
			models := func() *sqlmock.Rows {
				return sqlmock.NewRows([]string{"model"}).AddRow("active-model").AddRow("candidate-model")
			}
			readChannel := func(name string, version int, locked bool) {
				query := "SELECT id,name,provider,adapter_type,base_url,.* FROM upstream_channels WHERE id="
				if locked {
					query += ".* FOR UPDATE"
				}
				mock.ExpectQuery(query).WithArgs(ch.ID).WillReturnRows(sqlmock.NewRows(make([]string, 15)).
					AddRow(ch.ID, name, ch.Provider, ch.AdapterType, ch.BaseURL, "", `{}`, 0, 1, "active", version, nil, nil, at, at))
				mock.ExpectQuery("SELECT channel_id,secret_kek_version,secret_fingerprint,version").WithArgs(ch.ID).
					WillReturnRows(sqlmock.NewRows(make([]string, 7)).AddRow(ch.ID, "v1", imageFixtureFingerprint, version, nil, at, at))
				mock.ExpectQuery("SELECT COUNT.* FROM channel_mappings WHERE channel_id=").WithArgs(ch.ID).
					WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
			}
			mock.ExpectQuery("SELECT DISTINCT model FROM channel_mappings").WithArgs(ch.ID).WillReturnRows(models())
			mock.ExpectBegin()
			for _, model := range []string{"active-model", "candidate-model"} {
				mock.ExpectQuery("SELECT model FROM model_pricing").WithArgs(model).WillReturnRows(sqlmock.NewRows([]string{"model"}).AddRow(model))
				mock.ExpectQuery("SELECT active_price_operation_id").WithArgs(model).WillReturnRows(sqlmock.NewRows([]string{"active_price_operation_id"}).AddRow(nil))
			}
			mock.ExpectExec("INSERT INTO admin_command_receipts").WillReturnResult(sqlmock.NewResult(0, 1))
			readChannel("original", 2, true)
			mock.ExpectQuery("SELECT DISTINCT model FROM channel_mappings").WithArgs(ch.ID).WillReturnRows(models())
			if kind == "credential" {
				mock.ExpectQuery("SELECT version FROM channel_credentials").WithArgs(ch.ID).WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(2))
			}
			mock.ExpectQuery(regexp.QuoteMeta("SELECT m.id,m.desired_version,NOT " + imageConfigurationOnlySQL + " FROM channel_mappings m WHERE m.channel_id=? ORDER BY m.id FOR UPDATE")).
				WithArgs(ch.ID).WillReturnRows(sqlmock.NewRows([]string{"id", "desired_version", "mirror"}).AddRow("active-mapping", 8, true).AddRow("candidate-mapping", 3, false))
			mock.ExpectQuery("SELECT classification FROM channel_mirror_state").WithArgs(ch.ID).WillReturnRows(sqlmock.NewRows([]string{"classification"}).AddRow("ready"))
			name := ch.Name
			if kind == "credential" {
				mock.ExpectExec("UPDATE channel_credentials SET").WillReturnResult(sqlmock.NewResult(0, 1))
				name = "original"
			}
			mock.ExpectExec("UPDATE upstream_channels SET").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(regexp.QuoteMeta("UPDATE channel_mappings m SET channel_name=?,desired_version=desired_version+IF("+imageConfigurationOnlySQL+",0,1),updated_at=? WHERE m.channel_id=?")).
				WithArgs(name, at, ch.ID).WillReturnResult(sqlmock.NewResult(0, 2))
			mock.ExpectExec("INSERT INTO outbox_events").WithArgs(sqlmock.AnyArg(), "active-mapping", []byte(`{"desired_version":9,"mapping_id":"active-mapping"}`), at, at).
				WillReturnResult(sqlmock.NewResult(0, 1))
			readChannel(name, 3, false)
			mock.ExpectExec("INSERT INTO audit_logs").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("UPDATE admin_command_receipts").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			result, err := New(db).ApplyChannelMutation(context.Background(), mutation)
			if err != nil || result.DesiredVersion != 3 {
				t.Fatalf("channel=%+v err=%v", result, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
