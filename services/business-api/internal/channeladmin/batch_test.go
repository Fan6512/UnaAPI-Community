package channeladmin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/gin-gonic/gin"
)

func batchService(t *testing.T) (*Service, *Memory) {
	t.Helper()
	repo := NewMemory()
	service, err := NewService(repo, testKeyring(t, "v1"), ConnectionTester{Policy: TargetPolicy{AllowedHosts: []string{"api.example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	return service, repo
}

func channelBatch() BatchChannelRequest {
	first, second := testChannelInput(), testChannelInput()
	first.Name, second.Name = "Provider Account One", "Provider Account Two"
	return BatchChannelRequest{Reason: "import synthetic accounts", Items: []BatchChannelItem{{ItemID: "account-1", Channel: first, Credential: "synthetic-account-one"}, {ItemID: "account-2", Channel: second, Credential: "synthetic-account-two"}}}
}

func TestBatchChannelsPreviewReplayAndAccountIsolation(t *testing.T) {
	service, repo := batchService(t)
	request := channelBatch()
	preview, err := service.PreviewBatchChannels(testActor(), request, "import-accounts-01")
	if err != nil || len(preview.Items) != 2 {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	before, _ := service.List(context.Background(), ChannelQuery{})
	if before.Total != 0 {
		t.Fatal("preview wrote channels")
	}
	encoded, _ := json.Marshal(preview)
	if strings.Contains(string(encoded), request.Items[0].Credential) || strings.Contains(string(encoded), request.Items[1].Credential) {
		t.Fatal("preview leaked credential")
	}
	request.PreviewHash = preview.PreviewHash
	first, err := service.ApplyBatchChannels(context.Background(), testActor(), request, "import-accounts-01")
	if err != nil || len(first) != 2 || first[0].Status != "applied" || first[1].Status != "applied" || first[0].Channel.ID == first[1].Channel.ID {
		t.Fatalf("apply: %+v %v", first, err)
	}
	for index, result := range first {
		envelope, metadata, err := repo.GetCredentialEnvelope(context.Background(), result.Channel.ID)
		if err != nil || metadata.SecretFingerprint != preview.Items[index].CredentialFingerprint {
			t.Fatal("account fingerprint changed")
		}
		plaintext, err := service.keyring.Open(secretbox.Sealed{KEKVersion: envelope.KEKVersion, Nonce: envelope.Nonce, Ciphertext: envelope.Ciphertext}, CredentialAAD(result.Channel.ID))
		if err != nil || string(plaintext) != request.Items[index].Credential {
			t.Fatal("account credential confused")
		}
		clear(plaintext)
		if _, err = service.keyring.Open(secretbox.Sealed{KEKVersion: envelope.KEKVersion, Nonce: envelope.Nonce, Ciphertext: envelope.Ciphertext}, CredentialAAD(first[1-index].Channel.ID)); err == nil {
			t.Fatal("cross-account envelope accepted")
		}
	}
	replay, err := service.ApplyBatchChannels(context.Background(), testActor(), request, "import-accounts-01")
	if err != nil || replay[0].Channel.ID != first[0].Channel.ID || replay[1].Channel.ID != first[1].Channel.ID {
		t.Fatal("retry duplicated accounts")
	}
	request.Items[0].Credential = "synthetic-altered"
	if _, err := service.ApplyBatchChannels(context.Background(), testActor(), request, "import-accounts-01"); !errors.Is(err, ErrVersionConflict) {
		t.Fatal("changed payload bypassed preview")
	}
	preview, _ = service.PreviewBatchChannels(testActor(), request, "import-accounts-01")
	request.PreviewHash = preview.PreviewHash
	changed, err := service.ApplyBatchChannels(context.Background(), testActor(), request, "import-accounts-01")
	if err != nil || changed[0].Code != "CHANNEL_CONFLICT" || changed[1].Status != "applied" {
		t.Fatalf("item idempotency conflict lost: %+v %v", changed, err)
	}
	page, _ := service.List(context.Background(), ChannelQuery{})
	if page.Total != 2 {
		t.Fatal("replay created extra channels")
	}
}

func TestBatchChannelsValidationAndAuthorizationBeforeWrites(t *testing.T) {
	service, _ := batchService(t)
	for _, mutate := range []func(*BatchChannelRequest){
		func(r *BatchChannelRequest) { r.Items[1].ItemID = r.Items[0].ItemID },
		func(r *BatchChannelRequest) { r.Items[1].Channel.Name = r.Items[0].Channel.Name },
		func(r *BatchChannelRequest) { r.Items[1].Credential = "" },
		func(r *BatchChannelRequest) { r.Items[1].Credential = "key-account-one\nkey-account-two" },
		func(r *BatchChannelRequest) { r.Items = nil },
		func(r *BatchChannelRequest) { r.Items = make([]BatchChannelItem, maxBatchItems+1) },
	} {
		request := channelBatch()
		mutate(&request)
		if _, err := service.ApplyBatchChannels(context.Background(), testActor(), request, "validation-batch-01"); !errors.Is(err, ErrValidation) {
			t.Fatalf("invalid batch not rejected: %v", err)
		}
	}
	actor := testActor()
	actor.Role = "user"
	if _, err := service.PreviewBatchChannels(actor, channelBatch(), "validation-batch-01"); !errors.Is(err, ErrForbidden) {
		t.Fatal("ordinary user accepted")
	}
	actor = testActor()
	actor.Assurance = "password"
	if _, err := service.ApplyBatchChannels(context.Background(), actor, channelBatch(), "validation-batch-01"); !errors.Is(err, ErrForbidden) {
		t.Fatal("step-up bypass")
	}
	page, _ := service.List(context.Background(), ChannelQuery{})
	if page.Total != 0 {
		t.Fatal("invalid batch partially applied")
	}
}

type transientBatchRepository struct {
	Repository
	failed bool
}

func (r *transientBatchRepository) ApplyChannelMutation(ctx context.Context, mutation ChannelMutation) (Channel, error) {
	if mutation.Channel.Name == "Provider Account Two" && !r.failed {
		r.failed = true
		return Channel{}, errors.New("synthetic-account-two connection detail must stay private")
	}
	return r.Repository.ApplyChannelMutation(ctx, mutation)
}

func TestBatchPartialFailureIsRedactedAndRetryable(t *testing.T) {
	service, repo := batchService(t)
	service.repo = &transientBatchRepository{Repository: repo}
	request := channelBatch()
	preview, _ := service.PreviewBatchChannels(testActor(), request, "partial-batch-01")
	request.PreviewHash = preview.PreviewHash
	results, err := service.ApplyBatchChannels(context.Background(), testActor(), request, "partial-batch-01")
	if err != nil || results[0].Status != "applied" || results[1].Code != "INTERNAL_ERROR" {
		t.Fatalf("partial result: %+v %v", results, err)
	}
	encoded, _ := json.Marshal(results)
	if strings.Contains(string(encoded), "synthetic-account") || strings.Contains(string(encoded), "connection detail") || strings.Contains(string(encoded), "ciphertext") {
		t.Fatal("partial failure leaked credential or internal error")
	}
	replay, err := service.ApplyBatchChannels(context.Background(), testActor(), request, "partial-batch-01")
	if err != nil || replay[0].Channel.ID != results[0].Channel.ID || replay[1].Status != "applied" {
		t.Fatal("retry failed to preserve completed item")
	}
	page, _ := service.List(context.Background(), ChannelQuery{})
	if page.Total != 2 {
		t.Fatal("partial retry duplicated channel")
	}
}

func TestBatchMappingsPreserveManualMappingReplayAndVersionConflict(t *testing.T) {
	service, _ := batchService(t)
	request := channelBatch()
	preview, _ := service.PreviewBatchChannels(testActor(), request, "mapping-accounts-01")
	request.PreviewHash = preview.PreviewHash
	channels, _ := service.ApplyBatchChannels(context.Background(), testActor(), request, "mapping-accounts-01")
	input := MappingInput{Model: "published-model", UpstreamModel: "manual-upstream", Priority: 10, Weight: 2, CostRatio: "1", Status: "active"}
	manual, err := service.CreateMapping(context.Background(), testActor(), channels[0].Channel.ID, input, "manual mapping", "manual-mapping-01")
	if err != nil {
		t.Fatal(err)
	}
	input.UpstreamModel = "discovered-name"
	mappings := BatchMappingRequest{Reason: "import discovered models", Items: []BatchMappingItem{{ItemID: "account-1-model", ChannelID: channels[0].Channel.ID, Mapping: input}, {ItemID: "account-2-model", ChannelID: channels[1].Channel.ID, Mapping: input}}}
	mapPreview, err := service.PreviewBatchMappings(context.Background(), testActor(), mappings, "mapping-batch-01")
	if err != nil || mapPreview.Items[0].Action != "preserve" || mapPreview.Items[1].Action != "create" {
		t.Fatalf("preview: %+v %v", mapPreview, err)
	}
	mappings.PreviewHash = mapPreview.PreviewHash
	results, err := service.ApplyBatchMappings(context.Background(), testActor(), mappings, "mapping-batch-01")
	if err != nil || results[0].Status != "preserved" || results[0].Mapping.UpstreamModel != "manual-upstream" || results[1].Status != "applied" || results[1].Mapping.Outbox.Status != "pending" {
		t.Fatalf("apply: %+v %v", results, err)
	}
	replay, err := service.ApplyBatchMappings(context.Background(), testActor(), mappings, "mapping-batch-01")
	if err != nil || replay[1].Mapping.ID != results[1].Mapping.ID {
		t.Fatal("mapping retry duplicated row")
	}
	update := BatchMappingRequest{Reason: "explicit mapping update", Items: []BatchMappingItem{{ItemID: "explicit-update", ChannelID: manual.ChannelID, MappingID: manual.ID, ExpectedVersion: manual.DesiredVersion, Mapping: input}}}
	mapPreview, _ = service.PreviewBatchMappings(context.Background(), testActor(), update, "mapping-update-01")
	update.PreviewHash = mapPreview.PreviewHash
	updated, err := service.ApplyBatchMappings(context.Background(), testActor(), update, "mapping-update-01")
	if err != nil || updated[0].Mapping.DesiredVersion != 2 {
		t.Fatalf("explicit update failed: %+v %v", updated, err)
	}
	conflict, err := service.ApplyBatchMappings(context.Background(), testActor(), update, "mapping-update-02")
	if err != nil || conflict[0].Code != "CHANNEL_CONFLICT" {
		t.Fatal("version conflict bypassed")
	}
	input.CostRatio = ""
	update.Items[0].Mapping = input
	if _, err := service.PreviewBatchMappings(context.Background(), testActor(), update, "mapping-update-03"); !errors.Is(err, ErrValidation) {
		t.Fatal("missing ratio silently defaulted")
	}
}

func TestBatchRoutesUseSingleWriteMiddlewareAndBoundBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, _ := batchService(t)
	router := gin.New()
	calls := 0
	NewHandler(service).RegisterBatchRoutes(router.Group("/admin"), func(c *gin.Context) {
		calls++
		c.AbortWithStatus(http.StatusForbidden)
	})
	for _, path := range []string{"/admin/channels/batch", "/admin/channels/batch/preview", "/admin/channels/mappings/batch", "/admin/channels/mappings/batch/preview"} {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`)))
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("write route bypass: %s %d", path, recorder.Code)
		}
	}
	if calls != 4 {
		t.Fatal("middleware invocation differs")
	}
	router = gin.New()
	NewHandler(service).RegisterBatchRoutes(router.Group("/admin"), func(c *gin.Context) { c.Next() })
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/channels/batch", strings.NewReader(`{"padding":"`+strings.Repeat("x", 2<<20)+`"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusBadRequest || recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("batch body bound missing")
	}
}
