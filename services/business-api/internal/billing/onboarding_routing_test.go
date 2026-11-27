package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestManualAdmissionRoutingFlagKeepsLegacyJSON(t *testing.T) {
	admission := manualAdmissionTestInput()
	encoded, err := json.Marshal(admission)
	if err != nil {
		t.Fatal(err)
	}
	legacy := []byte(`{"upstream_model":"provider/manual-model","channel_id":"channel-1","newapi_channel_id":null,"priority":0,"weight":1,"cost_ratio":"1","verification_evidence":null,"supports_vision":false,"supports_function_calling":false,"supports_json_mode":false,"supports_thinking":false,"supports_streaming":false,"max_context":128000,"api_format":"openai"}`)
	if !bytes.Equal(encoded, legacy) {
		t.Fatalf("legacy admission receipt input changed: %s", encoded)
	}
	admission.RequireConsistentRouting = true
	guarded, err := json.Marshal(admission)
	if err != nil || bytes.Equal(guarded, legacy) {
		t.Fatalf("routing flag missing from receipt input: %s %v", guarded, err)
	}
}

func TestOnboardingRoutingRequiresManagedChannelIdentity(t *testing.T) {
	ctx := context.Background()
	repo := NewMemory()
	service, err := NewAdminPricingService(repo, &configurationVerifier{})
	if err != nil {
		t.Fatal(err)
	}
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	input := adminPricingTestInput("route-no-parent")
	created, err := service.Create(ctx, actor, input, "candidate fixture", "route-no-parent-create")
	if err != nil {
		t.Fatal(err)
	}
	current, err := repo.GetAdminPricing(ctx, input.Model)
	if err != nil {
		t.Fatal(err)
	}
	enabled := current.Pricing
	enabled.V1Status = V1Enabled
	err = repo.EnableCandidate(ctx, AdmissionEnableCommand{
		RequireConsistentRouting: true,
		Pricing:                  enabled, Capabilities: ModelCapabilities{Model: input.Model, MaxContext: 1000, APIFormat: "openai"},
		Mapping: ChannelMapping{Model: input.Model, ChannelName: "unknown-parent", UpstreamModel: "upstream", Weight: 1, CostRatio: FullPrice, Status: MappingActive}, OperatorID: actor.UserID,
	})
	if !errors.Is(err, ErrOnboardingRoutingConflict) {
		t.Fatalf("unknown channel identity accepted: %v", err)
	}
	after, err := repo.GetAdminPricing(ctx, input.Model)
	if err != nil || after.Pricing.V1Status != V1Candidate || after.Revision != created.Revision || len(repo.mappings) != 0 || len(repo.capabilities) != 0 {
		t.Fatalf("unknown channel rejection changed candidate: %+v %v", after, err)
	}
}

func TestOnboardingRoutingConflictKeepsCandidateAndReplay(t *testing.T) {
	ctx := context.Background()
	repo := NewMemory()
	service, err := NewAdminPricingService(repo, &configurationVerifier{})
	if err != nil {
		t.Fatal(err)
	}
	actor := PricingActor{UserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Role: "admin", Assurance: "step_up"}
	admission := manualAdmissionTestInput()
	admission.RequireConsistentRouting, admission.Priority, admission.Weight = true, 10, 2
	first, err := service.CreateAndEnable(ctx, actor, adminPricingTestInput("route-first"), admission, "first route", "route-first-command")
	if err != nil || first.V1Status != V1Enabled {
		t.Fatalf("first mapping failed: %+v %v", first, err)
	}
	if _, err = service.CreateAndEnable(ctx, actor, adminPricingTestInput("route-second"), admission, "same route", "route-second-command"); err != nil {
		t.Fatal(err)
	}
	// Disabled mappings still contribute to channel-global routing constraints.
	for id, mapping := range repo.mappings {
		mapping.Status = MappingDisabled
		repo.mappings[id] = mapping
	}
	before, _ := json.Marshal(repo.mappings)
	admission.Priority++
	for retry := 0; retry < 2; retry++ {
		if _, err = service.CreateAndEnable(ctx, actor, adminPricingTestInput("route-rejected"), admission, "conflicting route", "route-rejected-command"); !errors.Is(err, ErrOnboardingRoutingConflict) {
			t.Fatalf("routing conflict lost: %v", err)
		}
		candidate, getErr := repo.GetAdminPricing(ctx, "route-rejected")
		if getErr != nil || candidate.Pricing.V1Status != V1Candidate || candidate.Revision != 1 {
			t.Fatalf("candidate not recoverable: %+v %v", candidate, getErr)
		}
		if len(repo.pricingReceipts) != 3 || len(repo.pricingHistory["route-rejected"]) != 1 {
			t.Fatal("retry created duplicate pricing or receipt")
		}
		if _, exists := repo.capabilities["route-rejected"]; exists {
			t.Fatal("rejected enable wrote capabilities")
		}
		after, _ := json.Marshal(repo.mappings)
		if string(before) != string(after) {
			t.Fatal("rejected enable changed mappings")
		}
	}
	changed := admission
	changed.RequireConsistentRouting = false
	if _, err = service.CreateAndEnable(ctx, actor, adminPricingTestInput("route-rejected"), changed, "conflicting route", "route-rejected-command"); !errors.Is(err, ErrPricingIdempotencyConflict) {
		t.Fatalf("guard omitted from receipt hash: %v", err)
	}
	// Simulate operator resolving the channel conflict, then resume the original request.
	for id, mapping := range repo.mappings {
		mapping.Priority = admission.Priority
		repo.mappings[id] = mapping
	}
	recovered, err := service.CreateAndEnable(ctx, actor, adminPricingTestInput("route-rejected"), admission, "conflicting route", "route-rejected-command")
	if err != nil || recovered.V1Status != V1Enabled || len(repo.mappings) != 3 || len(repo.pricingReceipts) != 3 {
		t.Fatalf("candidate recovery failed: %+v %v", recovered, err)
	}
	if _, err = service.CreateAndEnable(ctx, actor, adminPricingTestInput("route-rejected"), admission, "conflicting route", "route-rejected-command"); err != nil || len(repo.mappings) != 3 {
		t.Fatalf("enabled replay duplicated mapping: %v", err)
	}
}

func TestOnboardingRoutingConflictHTTPReportsSavedCandidate(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	writeAdminPricingError(ctx, ErrOnboardingRoutingConflict)
	var response struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusConflict || response.Code != "ONBOARDING_ROUTING_CONFLICT" || response.Message != "模型草稿已保存，渠道优先级或权重与已有模型不一致，发布未完成" {
		t.Fatalf("incorrect saved-candidate response: %s", recorder.Body.String())
	}
}
