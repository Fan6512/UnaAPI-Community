package channeladmin

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

func TestMappingConsistentChannelRouting(t *testing.T) {
	ctx := context.Background()
	repo := NewMemory()
	service, err := NewService(repo, testKeyring(t, "v1"), ConnectionTester{Policy: TargetPolicy{AllowedHosts: []string{"api.example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	channel, err := service.Create(ctx, testActor(), testChannelInput(), "secret", "create channel", "routing-channel")
	if err != nil {
		t.Fatal(err)
	}
	input := MappingInput{Model: "first", UpstreamModel: "first", Priority: 10, Weight: 2, CostRatio: "1", Status: "active", RequireConsistentRouting: true}
	first, err := service.CreateMapping(ctx, testActor(), channel.ID, input, "first routing", "routing-first")
	if err != nil {
		t.Fatal(err)
	}
	// Updating the only mapping excludes itself, so its first pair may change.
	input.Priority = 20
	first, err = service.UpdateMapping(ctx, testActor(), channel.ID, first.ID, 1, input, "update own routing", "routing-first-update")
	if err != nil {
		t.Fatal(err)
	}
	input.Model, input.UpstreamModel = "second", "second"
	second, err := service.CreateMapping(ctx, testActor(), channel.ID, input, "same routing", "routing-second")
	if err != nil {
		t.Fatal(err)
	}
	stored := repo.mappings[first.ID]
	stored.Status = billing.MappingDisabled
	repo.mappings[first.ID] = stored
	before, _ := repo.ListChannelMappings(ctx, channel.ID)
	receipts := len(repo.receipts)
	for _, priority := range []bool{false, true} {
		changed := input
		changed.Model, changed.UpstreamModel = "third", "third"
		if priority {
			changed.Priority++
		} else {
			changed.Weight++
		}
		if _, err = service.CreateMapping(ctx, testActor(), channel.ID, changed, "reject route change", "routing-reject"); !errors.Is(err, ErrRoutingConflict) {
			t.Fatalf("different routing accepted: %v", err)
		}
		changed.Model, changed.UpstreamModel = input.Model, input.UpstreamModel
		if _, err = service.UpdateMapping(ctx, testActor(), channel.ID, second.ID, 1, changed, "reject route change", "routing-reject-update"); !errors.Is(err, ErrRoutingConflict) {
			t.Fatalf("disabled sibling ignored: %v", err)
		}
	}
	after, _ := repo.ListChannelMappings(ctx, channel.ID)
	if !reflect.DeepEqual(before, after) || len(repo.receipts) != receipts {
		t.Fatal("routing rejection changed mappings or receipts")
	}
	input.RequireConsistentRouting = false
	if _, err = service.CreateMapping(ctx, testActor(), channel.ID, input, "same routing", "routing-second"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("guard omitted from command hash: %v", err)
	}
	input.Model, input.UpstreamModel, input.Priority = "legacy", "legacy", 99
	if _, err = service.CreateMapping(ctx, testActor(), channel.ID, input, "legacy routing", "routing-legacy"); err != nil {
		t.Fatalf("legacy false guard changed: %v", err)
	}
}
