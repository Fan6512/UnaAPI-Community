package channeladmin

import (
	"context"
	"errors"
	"testing"
)

func TestOnboardingEvidenceMemoryFailsClosed(t *testing.T) {
	repo := NewMemory()
	service, err := NewService(repo, testKeyring(t, "v1"), ConnectionTester{Policy: TargetPolicy{AllowedHosts: []string{"api.example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	channel, err := service.Create(ctx, testActor(), testChannelInput(), "synthetic", "create", "onboarding-channel")
	if err != nil {
		t.Fatal(err)
	}
	input := MappingInput{RequireOnboardingEvidence: true, Model: "model", UpstreamModel: "upstream", Weight: 1, CostRatio: "1", Status: "active"}
	before := len(repo.receipts)
	if _, err = service.CreateMapping(ctx, testActor(), channel.ID, input, "onboarding", "onboarding-mapping"); !errors.Is(err, ErrValidation) {
		t.Fatalf("missing price facts accepted: %v", err)
	}
	if len(repo.mappings) != 0 || len(repo.receipts) != before {
		t.Fatal("failed closed request changed memory facts")
	}
	// false 省略保持旧请求合同；开关必须参与 hash，不能借旧 receipt 绕过。
	input.RequireOnboardingEvidence = false
	if _, err = service.CreateMapping(ctx, testActor(), channel.ID, input, "onboarding", "onboarding-mapping"); err != nil {
		t.Fatal(err)
	}
	input.RequireOnboardingEvidence = true
	if _, err = service.CreateMapping(ctx, testActor(), channel.ID, input, "onboarding", "onboarding-mapping"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed guard reused legacy receipt: %v", err)
	}
}
