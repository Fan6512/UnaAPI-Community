package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

func decimal(value string) *string { return &value }

func TestAdminPriceRevisionPreservesExecutionPricingContract(t *testing.T) {
	ctx := context.Background()
	repo := NewMemory()
	service, _ := NewAdminPricingService(repo)
	actor := PricingActor{UserID: "admin", Role: "admin", Assurance: "step_up"}
	input := adminPricingTestInput("immutable-text")
	created, err := service.Create(ctx, actor, input, "create fixture", "immutable-create-0001")
	if err != nil {
		t.Fatal(err)
	}
	changed := input
	changed.Type, changed.Unit = TypeImage, PerImage
	changed.InputPrice, changed.OutputPrice = nil, nil
	changed.CostInputPrice, changed.CostOutputPrice = nil, nil
	changed.UnitPrice, changed.CostUnitPrice = decimal("1"), decimal("0.4")
	if _, err = service.Update(ctx, actor, input.Model, created.Revision, changed, "convert fixture", "immutable-convert-001"); !errors.Is(err, ErrStateTransition) {
		t.Fatalf("conversion error=%v", err)
	}
	current, _ := service.Get(ctx, input.Model)
	if current.Revision != created.Revision || current.Type != TypeText || !current.Serving {
		t.Fatalf("failed conversion changed state: %+v", current)
	}
	input.InputPrice = decimal("3")
	updated, err := service.Update(ctx, actor, input.Model, created.Revision, input, "valid price revision", "immutable-update-0001")
	if err != nil || updated.Revision != created.Revision+1 || !updated.Serving {
		t.Fatalf("ordinary revision=%+v err=%v", updated, err)
	}
}

func TestAdminImageUpdateRejectsSalesPolicy(t *testing.T) {
	ctx := context.Background()
	service, _ := NewAdminPricingService(NewMemory())
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	input := adminPricingTestInput("image-update-fixed-policy")
	input.Type, input.Unit = TypeImage, PerImage
	input.InputPrice, input.OutputPrice, input.CostInputPrice, input.CostOutputPrice = nil, nil, nil, nil
	input.UnitPrice, input.CostUnitPrice = decimal("0.5"), decimal("0.1")
	created, err := service.Create(ctx, actor, input, "fixed image policy", "image-policy-create-0001")
	if err != nil {
		t.Fatal(err)
	}
	input.SalesPolicy = &SalesPolicy{}
	if _, err = service.Update(ctx, actor, input.Model, created.Revision, input, "attempt image discount", "image-policy-update-001"); !errors.Is(err, ErrValidation) {
		t.Fatalf("image policy was not rejected: %v", err)
	}
	unchanged, err := service.Get(ctx, input.Model)
	if err != nil || unchanged.Revision != created.Revision || unchanged.SalesPolicy != nil {
		t.Fatalf("rejected policy mutated price revision: %+v err=%v", unchanged, err)
	}
	input.SalesPolicy = nil
	updated, err := service.Update(ctx, actor, input.Model, created.Revision, input, "valid image update", "image-policy-update-002")
	if err != nil || updated.Revision != created.Revision+1 {
		t.Fatalf("valid fixed-price update failed: %+v err=%v", updated, err)
	}
}

type servingVerifier struct{ calls int }

func (v *servingVerifier) VerifyUpstreamModel(context.Context, string, string) (string, error) {
	v.calls++
	return "channel", nil
}

type configurationVerifier struct {
	configurationCalls int
	discoveryCalls     int
	err                error
}

func (v *configurationVerifier) ValidateUpstreamModelConfiguration(context.Context, string, string) (string, error) {
	v.configurationCalls++
	return "channel", v.err
}

func (v *configurationVerifier) VerifyUpstreamModel(context.Context, string, string) (string, error) {
	v.discoveryCalls++
	return "", errors.New("discovery unavailable")
}

func manualAdmissionTestInput() ManualAdmissionInput {
	return ManualAdmissionInput{ChannelID: "channel-1", UpstreamModel: "provider/manual-model", Weight: 1, CostRatio: "1", MaxContext: 128000, APIFormat: "openai"}
}

func TestManualTextAdmissionAndRecoveryUseConfigurationWithoutDiscovery(t *testing.T) {
	ctx := context.Background()
	repo := NewMemory()
	verifier := &configurationVerifier{}
	service, _ := NewAdminPricingService(repo, verifier)
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	admission := manualAdmissionTestInput()
	admission.VerificationEvidence = json.RawMessage(`{"upstream_call_verified":true,"operator_note":"manual"}`)
	created, err := service.CreateAndEnable(ctx, actor, adminPricingTestInput("una-manual"), admission, "手工配置模型", "manual-create-00000001")
	if err != nil {
		t.Fatal(err)
	}
	if created.V1Status != V1Enabled || created.ConfigurationState != "configured_pending_sync" || created.CallVerificationState != "not_run" {
		t.Fatalf("incorrect configuration receipt: %+v", created)
	}
	mappings, err := repo.ListMappingsByModel(ctx, created.Model)
	if err != nil || len(mappings) != 1 {
		t.Fatalf("mappings=%+v err=%v", mappings, err)
	}
	var evidence map[string]any
	if json.Unmarshal(mappings[0].VerificationEvidence, &evidence) != nil || evidence["configuration_validated"] != true || evidence["upstream_call_verified"] != false || evidence["operator_note"] != "manual" {
		t.Fatalf("incorrect evidence: %s", mappings[0].VerificationEvidence)
	}
	replayed, err := service.CreateAndEnable(ctx, actor, adminPricingTestInput("una-manual"), admission, "手工配置模型", "manual-create-00000001")
	if err != nil || replayed.ID != created.ID {
		t.Fatalf("replay=%+v err=%v", replayed, err)
	}
	admission.UpstreamModel = "provider/different-model"
	if _, err := service.CreateAndEnable(ctx, actor, adminPricingTestInput("una-manual"), admission, "手工配置模型", "manual-create-00000001"); !errors.Is(err, ErrPricingIdempotencyConflict) {
		t.Fatalf("changed admission replayed: %v", err)
	}
	stopped, err := service.SetServing(ctx, actor, created.Model, created.Revision, false, "下架模型", "manual-stop-000000001")
	if err != nil {
		t.Fatal(err)
	}
	before := verifier.configurationCalls
	recovered, err := service.SetServing(ctx, actor, created.Model, stopped.Data.Revision, true, "恢复手工模型", "manual-recover-000001")
	if err != nil || !recovered.Data.Serving || verifier.configurationCalls != before+1 || verifier.discoveryCalls != 0 {
		t.Fatalf("recovery=%+v configuration=%d discovery=%d err=%v", recovered, verifier.configurationCalls, verifier.discoveryCalls, err)
	}
	if _, err := service.SetServing(ctx, actor, created.Model, stopped.Data.Revision, true, "恢复手工模型", "manual-recover-000001"); err != nil || verifier.configurationCalls != before+1 {
		t.Fatalf("replay repeated configuration validation: %v", err)
	}
}

func TestManualAdmissionConfigurationFailureLeavesPricingUnchanged(t *testing.T) {
	ctx := context.Background()
	repo := NewMemory()
	denied := errors.New("configuration rejected")
	verifier := &configurationVerifier{err: denied}
	service, _ := NewAdminPricingService(repo, verifier)
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	if _, err := service.CreateAndEnable(ctx, actor, adminPricingTestInput("una-rejected"), manualAdmissionTestInput(), "拒绝无效配置", "manual-denied-0000001"); !errors.Is(err, denied) {
		t.Fatalf("want configuration rejection, got %v", err)
	}
	if _, err := repo.GetAdminPricing(ctx, "una-rejected"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rejected configuration created pricing: %v", err)
	}
	verifier.err = nil
	created, err := service.CreateAndEnable(ctx, actor, adminPricingTestInput("una-recovery-rejected"), manualAdmissionTestInput(), "配置恢复模型", "manual-denied-create1")
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := service.SetServing(ctx, actor, created.Model, created.Revision, false, "下架模型", "manual-denied-stop001")
	if err != nil {
		t.Fatal(err)
	}
	verifier.err = denied
	if _, err := service.SetServing(ctx, actor, created.Model, stopped.Data.Revision, true, "拒绝恢复配置", "manual-denied-start01"); !errors.Is(err, denied) {
		t.Fatalf("recovery bypassed validation: %v", err)
	}
	current, err := repo.GetAdminPricing(ctx, created.Model)
	if err != nil || current.Pricing.Serving || current.Revision != stopped.Data.Revision {
		t.Fatalf("failed recovery mutated pricing: %+v %v", current, err)
	}
}

func TestManualAdmissionCustomProtocolRetainsDiscoveryGate(t *testing.T) {
	repo := NewMemory()
	verifier := &configurationVerifier{}
	service, _ := NewAdminPricingService(repo, verifier)
	input := manualAdmissionTestInput()
	input.APIFormat = "custom"
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	if _, err := service.CreateAndEnable(context.Background(), actor, adminPricingTestInput("una-custom"), input, "非标准协议模型", "manual-custom-0000001"); err == nil || verifier.configurationCalls != 0 || verifier.discoveryCalls != 1 {
		t.Fatalf("custom protocol bypassed discovery: config=%d discovery=%d err=%v", verifier.configurationCalls, verifier.discoveryCalls, err)
	}
}

func TestManualTextAdmissionFailsClosedWithoutConfigurationValidator(t *testing.T) {
	repo := NewMemory()
	verifier := &servingVerifier{}
	service, _ := NewAdminPricingService(repo, verifier)
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	if _, err := service.CreateAndEnable(context.Background(), actor, adminPricingTestInput("una-missing-validator"), manualAdmissionTestInput(), "缺少配置校验", "manual-no-validator01"); !errors.Is(err, ErrPublicationUnavailable) || verifier.calls != 0 {
		t.Fatalf("standard admission fell back to discovery: calls=%d err=%v", verifier.calls, err)
	}
}

func adminPricingTestInput(model string) AdminPricingInput {
	return AdminPricingInput{
		Model: model, DisplayName: "示例模型", Provider: "una", Type: TypeText, Unit: PerToken,
		InputPrice: decimal("1.000000"), OutputPrice: decimal("2.000000"), CacheHitRatio: "0.5000",
		CostInputPrice: decimal("0.400000"), CostOutputPrice: decimal("0.800000"), CostCacheHitRatio: decimal("0.2500"), Status: PricingActive,
	}
}

func TestAdminPricingServiceRevisionAndIdempotency(t *testing.T) {
	repo := NewMemory()
	service, err := NewAdminPricingService(repo)
	if err != nil {
		t.Fatal(err)
	}
	service.now = func() time.Time { return time.Date(2026, 7, 20, 8, 0, 0, 0, time.UTC) }
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}

	created, err := service.Create(context.Background(), actor, adminPricingTestInput("una-text"), "首次建立价格", "idem-create-00000001")
	if err != nil {
		t.Fatal(err)
	}
	if created.Revision != 1 || created.InputMargin == nil || *created.InputMargin != "0.600000" {
		t.Fatalf("unexpected create: %+v", created)
	}
	if !created.Serving {
		t.Fatalf("new pricing should default to serving: %+v", created)
	}

	replay, err := service.Create(context.Background(), actor, adminPricingTestInput("una-text"), "首次建立价格", "idem-create-00000001")
	if err != nil || replay.Revision != created.Revision || replay.ID != created.ID {
		t.Fatalf("unexpected replay: %+v %v", replay, err)
	}

	changed := adminPricingTestInput("una-text")
	changed.DisplayName = "已更新模型"
	if _, err := service.Create(context.Background(), actor, changed, "首次建立价格", "idem-create-00000001"); !errors.Is(err, ErrPricingIdempotencyConflict) {
		t.Fatalf("expected idempotency conflict, got %v", err)
	}

	updated, err := service.Update(context.Background(), actor, "una-text", 1, changed, "调整展示名称", "idem-update-00000001")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != 2 || updated.DisplayName != "已更新模型" {
		t.Fatalf("unexpected update: %+v", updated)
	}

	if _, err := service.Update(context.Background(), actor, "una-text", 1, changed, "过期修订测试", "idem-update-00000002"); !errors.Is(err, ErrPricingRevisionConflict) {
		t.Fatalf("expected revision conflict, got %v", err)
	}
	revisions, err := service.Revisions(context.Background(), "una-text", 20)
	if err != nil || len(revisions) != 2 || revisions[0].Revision != 2 {
		t.Fatalf("unexpected revisions: %+v %v", revisions, err)
	}
}

func TestServingMutationHashUsesOnlyClientControlledInput(t *testing.T) {
	disabled := false
	first := PricingMutation{
		Pricing:          ModelPricing{ID: "first", Model: "una-hash", DisplayName: "before", Serving: true, UpdatedAt: time.Now()},
		ExpectedRevision: 4,
		Reason:           "紧急下架",
		Serving:          &disabled,
	}
	second := first
	second.Pricing = ModelPricing{ID: "second", Model: "una-hash", DisplayName: "after", Serving: false, UpdatedAt: time.Now().Add(time.Hour)}
	firstHash, err := hashPricingMutation(first)
	if err != nil {
		t.Fatal(err)
	}
	secondHash, err := hashPricingMutation(second)
	if err != nil {
		t.Fatal(err)
	}
	if firstHash != secondHash {
		t.Fatalf("stored pricing state changed serving request hash: first=%s second=%s", firstHash, secondHash)
	}
	second.Reason = "不同原因"
	differentHash, err := hashPricingMutation(second)
	if err != nil {
		t.Fatal(err)
	}
	if differentHash == firstHash {
		t.Fatal("different client request produced the same serving hash")
	}
}

func TestAdminPricingServiceRejectsOperatorWrite(t *testing.T) {
	service, _ := NewAdminPricingService(NewMemory())
	_, err := service.Create(context.Background(), PricingActor{UserID: "operator", Role: "operator", Assurance: "step_up"}, adminPricingTestInput("una-text"), "无权写入", "idem-operator-000001")
	if !errors.Is(err, ErrAdminPricingForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
}

func TestAdminPricingServiceRecoveryVerifiesMappingsBeforeServing(t *testing.T) {
	repo := NewMemory()
	verifier := &servingVerifier{}
	service, err := NewAdminPricingService(repo, verifier)
	if err != nil {
		t.Fatal(err)
	}
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	if _, err := service.Create(context.Background(), actor, adminPricingTestInput("una-recovery"), "建立恢复测试", "idem-recovery-create-0001"); err != nil {
		t.Fatal(err)
	}
	ratio, err := ParseRatio("1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateMapping(context.Background(), ChannelMapping{ChannelID: "channel-1", Model: "una-recovery", ChannelName: "测试通道", UpstreamModel: "upstream-model", Weight: 1, CostRatio: ratio, Status: MappingActive}); err != nil {
		t.Fatal(err)
	}
	updated, err := service.SetServing(context.Background(), actor, "una-recovery", 1, true, "恢复并校验连通性", "idem-recovery-enable-0001")
	if err != nil {
		t.Fatal(err)
	}
	if !updated.Data.Serving || updated.State != "applied" || updated.Converging || len(updated.Mappings) != 1 || !updated.Mappings[0].Pushed || verifier.calls != 1 {
		t.Fatalf("expected serving recovery after one connectivity check, view=%+v calls=%d", updated, verifier.calls)
	}
	replayed, err := service.SetServing(context.Background(), actor, "una-recovery", 1, true, "恢复并校验连通性", "idem-recovery-enable-0001")
	if err != nil || replayed.Data.Revision != updated.Data.Revision || verifier.calls != 1 {
		t.Fatalf("recovery replay should bypass connectivity check, view=%+v calls=%d err=%v", replayed, verifier.calls, err)
	}
}

func TestAdminPricingConcurrentRevisionAllowsOneWinner(t *testing.T) {
	repo := NewMemory()
	service, _ := NewAdminPricingService(repo)
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	if _, err := service.Create(context.Background(), actor, adminPricingTestInput("una-race"), "建立并发基线", "idem-race-create-0001"); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for index := 0; index < 2; index++ {
		index := index
		go func() {
			<-start
			input := adminPricingTestInput("una-race")
			input.DisplayName = "并发修订"
			_, err := service.Update(context.Background(), actor, "una-race", 1, input, "并发价格修订", fmt.Sprintf("idem-race-update-%04d", index))
			results <- err
		}()
	}
	close(start)
	var succeeded, conflicted int
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrPricingRevisionConflict):
			conflicted++
		default:
			t.Fatalf("unexpected concurrent result: %v", err)
		}
	}
	if succeeded != 1 || conflicted != 1 {
		t.Fatalf("expected one success and one conflict, got success=%d conflict=%d", succeeded, conflicted)
	}
	current, err := service.Get(context.Background(), "una-race")
	if err != nil || current.Revision != 2 {
		t.Fatalf("unexpected current revision: %+v %v", current, err)
	}
}

func TestImageCapabilityCandidatePersistsWithoutAdmission(t *testing.T) {
	ctx := context.Background()
	repo := NewMemory()
	verifier := &configurationVerifier{}
	service, _ := NewAdminPricingService(repo, verifier)
	actor := PricingActor{UserID: "admin", Role: "admin", Assurance: "step_up"}
	admission := manualAdmissionTestInput()
	input := adminPricingTestInput("image-config-candidate")
	input.Type, input.Unit = TypeImage, PerImage
	input.InputPrice, input.OutputPrice, input.CostInputPrice, input.CostOutputPrice, input.CostCacheHitRatio = nil, nil, nil, nil, nil
	input.UnitPrice, input.CostUnitPrice = decimal("0.7"), decimal("0.3")

	contract := FixedImageContract{
		Version: 1, State: "planned", Scope: "real", Supplier: input.Provider,
		UpstreamModel: admission.UpstreamModel, ChannelID: admission.ChannelID, BaseURL: "https://synthetic.invalid",
		CredentialFingerprint: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Currency:              "CNY", Unit: PerImage, Operation: "generation", Size: "NOT_APPLICABLE", PriceSource: "synthetic",
		EffectiveFrom: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), SuccessRule: "final_output",
		ZeroOutputRule: "hold", FailureRule: "hold", TimeoutRule: "hold", PartialRule: "hold", InputImageRule: "NOT_APPLICABLE",
	}
	validCapabilities := json.RawMessage(`{"version":1,"operation":"generation","request_profile":"ark_images","size_mode":"tiers","default_size":"2K","allowed_sizes":["2K","4K"],"custom_size":null,"max_n":1,"streaming":false,"quality_values":[],"style_values":[],"output_formats":[],"supports_watermark":false,"rules_source":"","confirmed":false}`)
	invalidCapabilities := json.RawMessage(`{"version":1,"max_n":2}`)
	evidence, _ := json.Marshal(map[string]any{"image_contract": contract, "image_capabilities": invalidCapabilities})
	admission.VerificationEvidence = evidence
	if _, err := service.CreateAndEnable(ctx, actor, input, admission, "configure image", "image-config-0001"); !errors.Is(err, ErrValidation) {
		t.Fatalf("malformed declaration: %v", err)
	}
	if _, err := repo.GetAdminPricing(ctx, input.Model); !errors.Is(err, ErrNotFound) {
		t.Fatalf("malformed declaration wrote pricing: %v", err)
	}
	evidence, _ = json.Marshal(map[string]any{"image_contract": contract, "image_capabilities": validCapabilities})
	admission.VerificationEvidence = evidence
	for i := 0; i < 2; i++ {
		view, err := service.CreateAndEnable(ctx, actor, input, admission, "configure image", "image-config-0001")
		if err != nil || view.V1Status != V1Candidate || view.Serving || view.Revision != 1 {
			t.Fatalf("candidate=%+v err=%v", view, err)
		}
	}
	mappings, err := repo.ListMappingsByModel(ctx, input.Model)
	if err != nil || len(mappings) != 1 || mappings[0].Status != MappingDisabled || mappings[0].SyncedVersion != nil {
		t.Fatalf("candidate mappings=%+v err=%v", mappings, err)
	}
	var stored map[string]json.RawMessage
	if err := json.Unmarshal(mappings[0].VerificationEvidence, &stored); err != nil ||
		string(stored["image_capabilities"]) != string(validCapabilities) || string(stored["upstream_call_verified"]) != "false" {
		t.Fatalf("stored evidence=%s, err=%v", mappings[0].VerificationEvidence, err)
	}
	if _, err := ParseFixedImageContract(mappings[0].VerificationEvidence); !errors.Is(err, ErrValidation) || verifier.discoveryCalls != 0 {
		t.Fatalf("candidate accepted by live contract or called discovery: %v, %d", err, verifier.discoveryCalls)
	}
}

func TestNewExplicitImageProfilesRequireDedicatedConfirmation(t *testing.T) {
	for _, profile := range []string{"openai_images", "openai_chat_images", "ark_images", "siliconflow_images"} {
		t.Run(profile, func(t *testing.T) {
			ctx := context.Background()
			repo := NewMemory()
			service, _ := NewAdminPricingService(repo, &configurationVerifier{})
			actor := PricingActor{UserID: "admin", Role: "admin", Assurance: "step_up"}
			admission := manualAdmissionTestInput()
			input := adminPricingTestInput("image-" + profile)
			input.Type, input.Unit = TypeImage, PerImage
			input.InputPrice, input.OutputPrice, input.CostInputPrice, input.CostOutputPrice, input.CostCacheHitRatio = nil, nil, nil, nil, nil
			input.UnitPrice, input.CostUnitPrice = decimal("0.7"), decimal("0.3")
			contract := FixedImageContract{
				Version: 1, State: "confirmed", Scope: "real", Supplier: input.Provider, BaseURL: "https://synthetic.invalid",
				UpstreamModel: admission.UpstreamModel, ChannelID: admission.ChannelID, CredentialFingerprint: fmt.Sprintf("%064x", 1),
				Currency: "CNY", Unit: PerImage, Operation: "generation", Size: "NOT_APPLICABLE", AllAllowedSizesConfirmed: true,
				PriceSource: "price sheet", RulesSource: "rules", ContractVersion: "v1", EffectiveFrom: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
				SuccessRule: "final_output", ZeroOutputRule: "hold", FailureRule: "hold", TimeoutRule: "hold", PartialRule: "hold", InputImageRule: "NOT_APPLICABLE",
			}
			legacy := contract
			legacy.PriceSource = " \u3000 "
			oldEvidence, _ := json.Marshal(map[string]any{"image_contract": legacy})
			if _, err := ParseFixedImageContract(oldEvidence); err != nil {
				t.Fatalf("historical contract parsing changed: %v", err)
			}
			admission.VerificationEvidence = oldEvidence
			if _, err := service.CreateAndEnable(ctx, actor, input, admission, "configure image", "image-review-000001"); !errors.Is(err, ErrValidation) {
				t.Fatalf("new contract with whitespace passed: %v", err)
			}
			if _, err := repo.GetAdminPricing(ctx, input.Model); !errors.Is(err, ErrNotFound) {
				t.Fatalf("invalid price candidate persisted: %v", err)
			}

			capabilities := json.RawMessage(fmt.Sprintf(`{"version":1,"operation":"generation","request_profile":%q,"size_mode":"provider_default","default_size":null,"allowed_sizes":[],"custom_size":null,"max_n":1,"streaming":false,"quality_values":[],"style_values":[],"output_formats":[],"supports_watermark":false,"rules_source":"rules","confirmed":true}`, profile))
			evidence, _ := json.Marshal(map[string]any{"image_contract": contract, "image_capabilities": capabilities})
			admission.VerificationEvidence = evidence
			if _, err := service.CreateAndEnable(ctx, actor, input, admission, "configure image", "image-review-000002"); !errors.Is(err, ErrValidation) {
				t.Fatalf("new explicit confirmed declaration bypassed review: %v", err)
			}
			if _, err := repo.GetAdminPricing(ctx, input.Model); !errors.Is(err, ErrNotFound) {
				t.Fatalf("rejected declaration persisted: %v", err)
			}
			planned := contract
			planned.State = "planned"
			admission.VerificationEvidence, _ = json.Marshal(map[string]any{"image_contract": planned, "image_capabilities": capabilities})
			view, err := service.CreateAndEnable(ctx, actor, input, admission, "configure image", "image-review-000003")
			if err != nil || view.V1Status != V1Candidate || view.Serving {
				t.Fatalf("view=%+v err=%v", view, err)
			}
			mappings, err := repo.ListMappingsByModel(ctx, input.Model)
			if err != nil || len(mappings) != 1 || mappings[0].Status != MappingDisabled || mappings[0].ImageProtocolRunnable() {
				t.Fatalf("maps=%+v err=%v", mappings, err)
			}

			// Simulate a previously enabled row and a discovery verifier that would succeed.
			mapping := mappings[0]
			mapping.Status = MappingActive
			repo.mappings[mapping.ID] = mapping
			pricing := repo.pricing[input.Model]
			pricing.V1Status = V1Enabled
			repo.pricing[input.Model] = pricing
			verifier := &servingVerifier{}
			service, _ = NewAdminPricingService(repo, verifier)
			if _, err := service.SetServing(ctx, actor, input.Model, view.Revision, true, "enable image", "image-serving-00001"); !errors.Is(err, ErrPublicationUnavailable) || verifier.calls != 0 {
				t.Fatalf("unsupported mapping reached discovery or serving: calls=%d err=%v", verifier.calls, err)
			}

			mapping.VerificationEvidence, _ = json.Marshal(map[string]any{"image_contract": contract})
			repo.mappings[mapping.ID] = mapping
			serving, err := service.SetServing(ctx, actor, input.Model, view.Revision, true, "enable image", "image-serving-00002")
			if err != nil || !serving.Data.Serving || verifier.calls != 1 {
				t.Fatalf("legacy route changed: calls=%d serving=%+v err=%v", verifier.calls, serving, err)
			}
		})
	}
}
