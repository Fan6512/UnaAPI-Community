package channeladmin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestMappingPricingRevisionAndReplay(t *testing.T) {
	for _, update := range []bool{false, true} {
		t.Run(map[bool]string{false: "create", true: "update"}[update], func(t *testing.T) {
			ctx := context.Background()
			repo := NewMemory()
			service, err := NewService(repo, testKeyring(t, "v1"), ConnectionTester{Policy: TargetPolicy{AllowedHosts: []string{"api.example.com"}}})
			if err != nil {
				t.Fatal(err)
			}
			channel, err := service.Create(ctx, testActor(), testChannelInput(), "secret", "create channel", "revision-channel")
			if err != nil {
				t.Fatal(err)
			}
			input := MappingInput{Model: "revision-model", UpstreamModel: "upstream", Weight: 1, CostRatio: "1", Status: "active"}
			var mappingID string
			if update {
				mapping, createErr := service.CreateMapping(ctx, testActor(), channel.ID, input, "legacy create", "revision-legacy")
				if createErr != nil {
					t.Fatal(createErr)
				}
				mappingID = mapping.ID
			}
			apply := func(value MappingInput) (MappingView, error) {
				if update {
					return service.UpdateMapping(ctx, testActor(), channel.ID, mappingID, 1, value, "map model", "revision-command")
				}
				return service.CreateMapping(ctx, testActor(), channel.ID, value, "map model", "revision-command")
			}
			input.ExpectedPricingRevision = 1
			repo.SetModelPricingRevision(input.Model, 2)
			before, _ := repo.ListChannelMappings(ctx, channel.ID)
			receipts := len(repo.receipts)
			if _, err = apply(input); !errors.Is(err, ErrPricingRevisionConflict) {
				t.Fatalf("stale pricing accepted: %v", err)
			}
			after, _ := repo.ListChannelMappings(ctx, channel.ID)
			if !reflect.DeepEqual(before, after) || len(repo.receipts) != receipts {
				t.Fatal("stale pricing changed mapping or receipts")
			}
			input.ExpectedPricingRevision = 2
			created, err := apply(input)
			if err != nil {
				t.Fatal(err)
			}
			repo.SetModelPricingRevision(input.Model, 3)
			replayed, err := apply(input)
			if err != nil || !reflect.DeepEqual(created, replayed) {
				t.Fatalf("replay after repricing: %+v %v", replayed, err)
			}
			input.ExpectedPricingRevision = 3
			if _, err = apply(input); !errors.Is(err, ErrIdempotencyConflict) {
				t.Fatalf("changed revision reused receipt: %v", err)
			}
		})
	}
}

func TestLegacyMappingInputHashRemainsCompatible(t *testing.T) {
	input := MappingInput{Model: "legacy", UpstreamModel: "upstream", Weight: 1, CostRatio: "1", Status: "active"}
	legacy := json.RawMessage(`{"model":"legacy","upstream_model":"upstream","priority":0,"weight":1,"cost_ratio":"1","status":"active","verification_evidence":null}`)
	got, err := mutationHash("channel.mapping.create", map[string]any{"channel_id": "channel", "input": input})
	if err != nil {
		t.Fatal(err)
	}
	want, err := mutationHash("channel.mapping.create", map[string]any{"channel_id": "channel", "input": legacy})
	if err != nil || got != want {
		t.Fatalf("legacy request hash changed: %s != %s: %v", got, want, err)
	}
}

func TestPricingRevisionConflictHTTPCode(t *testing.T) {
	if !errors.Is(ErrPricingRevisionConflict, ErrVersionConflict) {
		t.Fatal("pricing conflict lost version-conflict compatibility")
	}
	for _, item := range []struct {
		err  error
		code string
	}{
		{ErrPricingRevisionConflict, "PRICING_REVISION_CONFLICT"},
		{ErrRoutingConflict, "CHANNEL_ROUTING_CONFLICT"},
		{ErrVersionConflict, "CHANNEL_CONFLICT"},
		{ErrIdempotencyConflict, "CHANNEL_CONFLICT"},
	} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		writeError(ctx, item.err)
		var body struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if recorder.Code != http.StatusConflict || body.Code != item.code {
			t.Fatalf("conflict response: status=%d code=%s", recorder.Code, body.Code)
		}
	}
}
