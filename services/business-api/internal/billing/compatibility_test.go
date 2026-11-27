package billing

import (
	"errors"
	"testing"
)

func validCompatibilityCheck() CompatibilityCheck {
	return CompatibilityCheck{Model: "una-text", Key: CompatibilityKey{
		ChannelID: "channel-1", AdapterProtocol: "openai", CapabilityClass: CapabilityTextOnly, RequestType: RequestChat,
		BillingUnit: PerToken, LogSchemaVersion: "billing.v1",
	}, State: CompatibilityCandidate, EvidenceRef: "docs/aegis/evidence/canary.json"}
}

func TestCompatibilityKeyFailsClosedForComplexOrUnverifiedCapabilities(t *testing.T) {
	key := validCompatibilityCheck().Key
	if !key.AutomaticallyCanary() {
		t.Fatal("text-only chat must be eligible for controlled canary")
	}
	for _, class := range []CapabilityClass{CapabilityVision, CapabilityToolCalling, CapabilityVisionToolCall, CapabilityUnverified} {
		key.CapabilityClass = class
		if err := key.Validate(); err != nil {
			t.Fatalf("capability class %q must remain a valid persisted contract", class)
		}
		if key.AutomaticallyCanary() {
			t.Fatalf("capability class %q must not be automatically canaried", class)
		}
	}
}

func TestCompatibilityKeyRequiresAllPropagationDimensions(t *testing.T) {
	check := validCompatibilityCheck()
	if err := check.Validate(); err != nil {
		t.Fatalf("valid check rejected: %v", err)
	}
	check.Key.LogSchemaVersion = ""
	if !errors.Is(check.Validate(), ErrValidation) {
		t.Fatalf("missing log schema must be rejected")
	}
}

func TestCompatibilityStateMachineRequiresCanary(t *testing.T) {
	if !CanTransitionCompatibility(CompatibilityCandidate, CompatibilityCanary) {
		t.Fatal("candidate must enter canary")
	}
	if CanTransitionCompatibility(CompatibilityCandidate, CompatibilityEnabled) {
		t.Fatal("candidate must not skip canary")
	}
	if !CanTransitionCompatibility(CompatibilityCanary, CompatibilityEnabled) {
		t.Fatal("canary must be promotable")
	}
	if !CanTransitionCompatibility(CompatibilityFailed, CompatibilityCandidate) {
		t.Fatal("failed checks must be retryable through candidate")
	}
}

func TestCompatibilityServicePersistsAndTransitionsWithMemory(t *testing.T) {
	store := NewMemory()
	service, err := NewCompatibilityService(store)
	if err != nil {
		t.Fatal(err)
	}
	actor := CompatibilityActor{UserID: "admin-1", Role: "admin", Assurance: "step_up"}
	created, err := service.Create(nil, actor, validCompatibilityCheck())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.State != CompatibilityCandidate || len(created.ID) != 32 {
		t.Fatalf("unexpected created check: %+v", created)
	}
	if _, err := service.Transition(nil, actor, created.ID, CompatibilityCandidate, CompatibilityEnabled, "跳过 canary"); !errors.Is(err, ErrValidation) {
		t.Fatalf("skip canary should fail: %v", err)
	}
	canary, err := service.Transition(nil, actor, created.ID, CompatibilityCandidate, CompatibilityCanary, "受控 canary")
	if err != nil || canary.State != CompatibilityCanary {
		t.Fatalf("candidate to canary: %+v %v", canary, err)
	}
	enabled, err := service.Transition(nil, actor, created.ID, CompatibilityCanary, CompatibilityEnabled, "canary 通过")
	if err != nil || enabled.State != CompatibilityEnabled {
		t.Fatalf("canary to enabled: %+v %v", enabled, err)
	}
}
