package billing

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestImageAdapterAttestationAndChannelSize(t *testing.T) {
	legacyReceipts := imageAdapterReceipts
	t.Cleanup(func() { imageAdapterReceipts = legacyReceipts })
	imageAdapterReceipts = map[string]ImageAdapterAttestation{}
	candidate := func(channel, profile, size string) ChannelMapping {
		contract := FixedImageContract{Version: 1, State: "planned", Scope: "real", Supplier: "synthetic",
			ChannelID: channel, UpstreamModel: "upstream-image", BaseURL: "https://supplier.invalid/api/v3", CredentialFingerprint: strings.Repeat("a", 64),
			Currency: "CNY", Unit: PerImage, Operation: "generation", Size: "NOT_APPLICABLE", PriceSource: "price-sheet",
			EffectiveFrom: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), SuccessRule: "final_output", ZeroOutputRule: "hold",
			FailureRule: "hold", TimeoutRule: "hold", PartialRule: "hold", InputImageRule: "NOT_APPLICABLE"}
		capabilities := map[string]any{
			"version": 1, "operation": "generation", "request_profile": profile, "size_mode": "tiers", "default_size": size,
			"allowed_sizes": []string{size}, "custom_size": nil, "max_n": 1, "streaming": false, "quality_values": []string{},
			"style_values": []string{}, "output_formats": []string{}, "supports_watermark": false, "rules_source": "", "confirmed": false,
		}
		raw, err := json.Marshal(map[string]any{"image_contract": contract, "image_capabilities": capabilities})
		if err != nil {
			t.Fatal(err)
		}
		return ChannelMapping{Model: "public-image", ChannelName: channel, ChannelID: channel, UpstreamModel: contract.UpstreamModel, Weight: 1,
			CostRatio: FullPrice, Status: MappingDisabled, VerificationEvidence: raw}
	}
	t.Run("chat image candidate stays disabled without release receipt", func(t *testing.T) {
		m := candidate("channel-chat", "openai_chat_images", "2K")
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal(m.VerificationEvidence, &envelope); err != nil {
			t.Fatal(err)
		}
		var contract FixedImageContract
		if err := json.Unmarshal(envelope["image_contract"], &contract); err != nil {
			t.Fatal(err)
		}
		contract.BaseURL = "https://supplier.invalid/v1"
		envelope["image_contract"], _ = json.Marshal(contract)
		var capabilities map[string]json.RawMessage
		if err := json.Unmarshal(envelope["image_capabilities"], &capabilities); err != nil {
			t.Fatal(err)
		}
		capabilities["size_mode"] = json.RawMessage(`"provider_default"`)
		capabilities["default_size"] = json.RawMessage(`null`)
		capabilities["allowed_sizes"] = json.RawMessage(`[]`)
		envelope["image_capabilities"], _ = json.Marshal(capabilities)
		m.VerificationEvidence, _ = json.Marshal(envelope)
		if err := m.Validate(); err != nil {
			t.Fatal(err)
		}
		if m.ImageProtocolRunnable() {
			t.Fatal("unattested chat image candidate is runnable")
		}
		if _, err := m.ConfirmImageEvidence("fixed price", "provider default", "contract-v2"); !errors.Is(err, ErrPublicationUnavailable) {
			t.Fatalf("missing receipt must block publication: %v", err)
		}
		if _, err := m.ImageExecution(""); err == nil {
			t.Fatal("unattested chat image execution accepted")
		}
		for _, test := range []struct {
			field string
			value json.RawMessage
		}{
			{"default_size", json.RawMessage(`"1024x1024"`)},
			{"size_mode", json.RawMessage(`"choices"`)},
			{"allowed_sizes", json.RawMessage(`["1024x1024"]`)},
			{"quality_values", json.RawMessage(`["high"]`)},
			{"supports_watermark", json.RawMessage(`true`)},
		} {
			t.Run(test.field, func(t *testing.T) {
				var altered map[string]json.RawMessage
				if err := json.Unmarshal(envelope["image_capabilities"], &altered); err != nil {
					t.Fatal(err)
				}
				altered[test.field] = test.value
				raw, err := json.Marshal(altered)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := validateImageCapabilities(raw); err == nil {
					t.Fatal("unsupported chat image capability accepted")
				}
			})
		}
	})
	channelA := candidate("channel-a", "ark_images", "2K")
	channelB := candidate("channel-b", "ark_images", "4K")
	channelB.CostRatio = 15000
	if channelA.ImageProtocolRunnable() {
		t.Fatal("planned Ark declaration is runnable")
	}
	t.Run("openai_images planned declaration stays a candidate", func(t *testing.T) {
		m := candidate("channel-openai", "openai_images", "1024x1024")
		if m.ImageProtocolRunnable() {
			t.Fatal("planned openai_images declaration is runnable")
		}
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal(m.VerificationEvidence, &envelope); err != nil {
			t.Fatal(err)
		}
		var contract FixedImageContract
		if err := json.Unmarshal(envelope["image_contract"], &contract); err != nil {
			t.Fatal(err)
		}
		contract.State = "confirmed"
		envelope["image_contract"], _ = json.Marshal(contract)
		m.VerificationEvidence, _ = json.Marshal(envelope)
		// Historical confirmed mappings without a receipt remain on the legacy path.
		if !m.ImageProtocolRunnable() {
			t.Fatal("confirmed legacy openai_images mapping must stay runnable")
		}
	})
	if _, err := channelA.ConfirmImageEvidence("same price", "allowed sizes", "contract-v2"); !errors.Is(err, ErrPublicationUnavailable) {
		t.Fatalf("missing E2E receipt: %v", err)
	}
	imageAdapterReceipts["ark_images"] = ImageAdapterAttestation{ForkCommit: imageAdapterForkCommit, Evidence: strings.Repeat("e", 64)}
	t.Run("provider default keeps an omitted requested size", func(t *testing.T) {
		m := channelA
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal(m.VerificationEvidence, &envelope); err != nil {
			t.Fatal(err)
		}
		var capabilities map[string]json.RawMessage
		if err := json.Unmarshal(envelope["image_capabilities"], &capabilities); err != nil {
			t.Fatal(err)
		}
		capabilities["size_mode"] = json.RawMessage(`"provider_default"`)
		capabilities["allowed_sizes"] = json.RawMessage(`[]`)
		envelope["image_capabilities"], _ = json.Marshal(capabilities)
		m.VerificationEvidence, _ = json.Marshal(envelope)
		evidence, err := m.ConfirmImageEvidence("same price", "allowed sizes", "contract-v2")
		if err != nil {
			t.Fatal(err)
		}
		m.VerificationEvidence = evidence
		m.Status = MappingActive
		omitted, err := m.ImageExecution("")
		if err != nil || omitted.Size != "" {
			t.Fatalf("provider default was injected into the request: %+v %v", omitted, err)
		}
		explicit, err := m.ImageExecution("2K")
		if err != nil || explicit.Size != "2K" || explicit.CapabilitiesDigest != omitted.CapabilitiesDigest {
			t.Fatalf("explicit confirmed size lost its identity: %+v %v", explicit, err)
		}
		if _, err := m.ImageExecution("4K"); !errors.Is(err, ErrValidation) {
			t.Fatalf("unconfirmed size was accepted: %v", err)
		}
		contract, err := ParseFixedImageContract(evidence)
		if err != nil {
			t.Fatal(err)
		}
		fixed := FixedImageSnapshot{Contract: contract, Execution: omitted, ParametersDigest: strings.Repeat("d", 64)}
		one := int64(1)
		facts := ImageFacts{Version: 1, Operation: "generation", RequestedCount: 1, SubmittedCount: &one,
			ObservedItems: &one, OutputCount: &one, Source: "response_data", State: "complete", Submission: "responded"}
		if d := fixed.Decide(&facts, RequestSuccess, "/v1/images/generations"); d.State != ImageBillable || d.Quantity != 1 {
			t.Fatalf("omitted size disagreed with Fork facts: %+v", d)
		}
		facts.RequestedSize = "2K"
		if d := fixed.Decide(&facts, RequestSuccess, "/v1/images/generations"); d.State != ImageHold {
			t.Fatalf("mismatched requested size did not hold: %+v", d)
		}
	})
	for _, tc := range []struct {
		mapping        ChannelMapping
		size, rejected string
		cost           Price
	}{{channelA, "2K", "4K", 100000}, {channelB, "4K", "2K", 150000}} {
		m := tc.mapping
		evidence, err := m.ConfirmImageEvidence("same price", "allowed sizes", "contract-v2")
		if err != nil {
			t.Fatal(err)
		}
		m.VerificationEvidence = evidence
		m.Status = MappingActive
		if err := m.Validate(); err != nil {
			t.Fatal(err)
		}
		execution, err := m.ImageExecution("")
		if err != nil || execution.Size != tc.size || execution.Profile != "ark_images" || len(execution.CapabilitiesDigest) != 64 {
			t.Fatalf("default execution %+v, err = %v", execution, err)
		}
		if _, err := m.ImageExecution(tc.rejected); !errors.Is(err, ErrValidation) {
			t.Fatalf("cross-channel size accepted: %v", err)
		}
		if _, err := m.ImageExecution("2048x2048"); !errors.Is(err, ErrValidation) {
			t.Fatalf("pixel size substituted for an Ark tier: %v", err)
		}
		contract, err := ParseFixedImageContract(evidence)
		if err != nil {
			t.Fatal(err)
		}
		frozen := FixedImageSnapshot{UnitPrice: 500000, ProcurementPrice: 100000, CostRatio: m.CostRatio, Contract: contract, Execution: execution, ParametersDigest: strings.Repeat("d", 64)}
		_, purchase, _, err := frozen.Amounts(1)
		if err != nil || purchase != tc.cost {
			t.Fatalf("wrong channel cost: %v, %v", purchase, err)
		}
		one := int64(1)
		facts := &ImageFacts{Version: 1, Operation: "generation", RequestedSize: tc.rejected, RequestedCount: 1, SubmittedCount: &one, OutputCount: &one, ObservedItems: &one, State: "complete", Source: "response_data", Submission: "responded"}
		if d := frozen.Decide(facts, RequestSuccess, "/v1/images/generations"); d.State != ImageHold {
			t.Fatalf("changed size did not hold: %+v", d)
		}
		facts.RequestedSize = tc.size
		if d := frozen.Decide(facts, RequestSuccess, "/v1/images/generations"); d.State != ImageBillable || d.Quantity != 1 {
			t.Fatalf("matching size: %+v", d)
		}
		if _, err := m.ConfirmImageEvidence("same price", "allowed sizes", "contract-v2"); !errors.Is(err, ErrValidation) {
			t.Fatalf("confirmed mapping accepted as planned: %v", err)
		}
	}
}

func TestImageAdapterMirrorProofRejectsMissingProfile(t *testing.T) {
	execution := &ExecutionPricing{ImageProfile: "siliconflow_images"}
	proof := &ExecutionGateProof{}
	if proof.Matches(execution) {
		t.Fatal("old Fork ACK accepted for a profiled mapping")
	}
	proof.ImageProfile = "siliconflow_images"
	if !proof.Matches(execution) {
		t.Fatal("exact profile not accepted")
	}
}

// Fixed-price image candidates must not carry variable time-based sale rules.
func TestImageFixedPricePolicyCreateAndUpdate(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pricing ModelPricing
		blocked bool
	}{
		{name: "image update with sales policy", pricing: ModelPricing{Type: TypeImage, SalesPolicy: &SalesPolicy{}}, blocked: true},
		{name: "image fixed price", pricing: ModelPricing{Type: TypeImage}},
		{name: "text sales policy unaffected", pricing: ModelPricing{Type: TypeText, SalesPolicy: &SalesPolicy{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateImageFixedPricePolicy(tc.pricing)
			if tc.blocked && !errors.Is(err, ErrValidation) || !tc.blocked && err != nil {
				t.Fatalf("unexpected image sales policy result: %v", err)
			}
		})
	}
}
