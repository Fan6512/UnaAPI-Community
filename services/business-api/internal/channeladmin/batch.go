package channeladmin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

const maxBatchItems = 100

// Each item remains an independent existing command, including its audit and outbox.
// shortcut: no cross-item transaction; retry the same batch key after partial success.
type BatchChannelItem struct {
	ItemID     string       `json:"item_id"`
	Channel    ChannelInput `json:"channel"`
	Credential string       `json:"credential"`
}

type BatchChannelRequest struct {
	Reason      string             `json:"reason"`
	PreviewHash string             `json:"preview_hash,omitempty"`
	Items       []BatchChannelItem `json:"items"`
}

type BatchChannelPreviewItem struct {
	ItemID                string `json:"item_id"`
	Name                  string `json:"name"`
	Provider              string `json:"provider"`
	CredentialFingerprint string `json:"credential_fingerprint"`
}

type BatchChannelPreview struct {
	PreviewHash string                    `json:"preview_hash"`
	Items       []BatchChannelPreviewItem `json:"items"`
}

type BatchChannelResult struct {
	ItemID  string   `json:"item_id"`
	Status  string   `json:"status"`
	Channel *Channel `json:"channel,omitempty"`
	Code    string   `json:"code,omitempty"`
}

type BatchMappingItem struct {
	ItemID          string       `json:"item_id"`
	ChannelID       string       `json:"channel_id"`
	MappingID       string       `json:"mapping_id,omitempty"`
	ExpectedVersion uint64       `json:"expected_version,omitempty"`
	Mapping         MappingInput `json:"mapping"`
}

type BatchMappingRequest struct {
	Reason      string             `json:"reason"`
	PreviewHash string             `json:"preview_hash,omitempty"`
	Items       []BatchMappingItem `json:"items"`
}

type BatchMappingPreviewItem struct {
	ItemID        string `json:"item_id"`
	ChannelID     string `json:"channel_id"`
	Model         string `json:"model"`
	UpstreamModel string `json:"upstream_model"`
	Action        string `json:"action"`
}

type BatchMappingPreview struct {
	PreviewHash string                    `json:"preview_hash"`
	Items       []BatchMappingPreviewItem `json:"items"`
}

type BatchMappingResult struct {
	ItemID  string       `json:"item_id"`
	Status  string       `json:"status"`
	Mapping *MappingView `json:"mapping,omitempty"`
	Code    string       `json:"code,omitempty"`
}

func (s *Service) PreviewBatchChannels(actor Actor, request BatchChannelRequest, key string) (BatchChannelPreview, error) {
	if err := validateBatch(actor, request.Reason, key, len(request.Items)); err != nil {
		return BatchChannelPreview{}, err
	}
	preview := BatchChannelPreview{Items: make([]BatchChannelPreviewItem, 0, len(request.Items))}
	seenIDs, seenNames := map[string]bool{}, map[string]bool{}
	inputs := make([]any, 0, len(request.Items))
	for _, item := range request.Items {
		input, err := s.normalizeInput(item.Channel)
		credential := strings.TrimSpace(item.Credential)
		name := strings.ToLower(input.Name)
		if err != nil {
			return BatchChannelPreview{}, err
		}
		if !uniqueBatchItem(item.ItemID, seenIDs) || seenNames[name] || len(credential) == 0 || len(credential) > maxSecretLength || strings.ContainsAny(credential, "\r\n") {
			return BatchChannelPreview{}, ErrValidation
		}
		seenNames[name] = true
		sum := sha256.Sum256([]byte(credential))
		fingerprint := hex.EncodeToString(sum[:])
		preview.Items = append(preview.Items, BatchChannelPreviewItem{ItemID: item.ItemID, Name: input.Name, Provider: input.Provider, CredentialFingerprint: fingerprint})
		inputs = append(inputs, struct {
			ItemID      string       `json:"item_id"`
			Channel     ChannelInput `json:"channel"`
			Fingerprint string       `json:"credential_fingerprint"`
		}{item.ItemID, input, fingerprint})
	}
	hash, err := mutationHash("channel.batch.preview", map[string]any{"items": inputs, "reason": strings.TrimSpace(request.Reason)})
	preview.PreviewHash = hash
	return preview, err
}

func (s *Service) ApplyBatchChannels(ctx context.Context, actor Actor, request BatchChannelRequest, key string) ([]BatchChannelResult, error) {
	preview, err := s.PreviewBatchChannels(actor, request, key)
	if err != nil {
		return nil, err
	}
	if request.PreviewHash != preview.PreviewHash {
		return nil, ErrVersionConflict
	}
	results := make([]BatchChannelResult, 0, len(request.Items))
	for _, item := range request.Items {
		channel, err := s.Create(ctx, actor, item.Channel, item.Credential, request.Reason, batchItemKey(key, item.ItemID))
		result := BatchChannelResult{ItemID: item.ItemID, Status: "applied"}
		if err != nil {
			result.Status, result.Code = "failed", batchErrorCode(err)
		} else {
			result.Channel = &channel
		}
		results = append(results, result)
	}
	return results, nil
}

func (s *Service) PreviewBatchMappings(ctx context.Context, actor Actor, request BatchMappingRequest, key string) (BatchMappingPreview, error) {
	if err := validateBatch(actor, request.Reason, key, len(request.Items)); err != nil {
		return BatchMappingPreview{}, err
	}
	preview := BatchMappingPreview{Items: make([]BatchMappingPreviewItem, 0, len(request.Items))}
	seenIDs, seenModels := map[string]bool{}, map[string]bool{}
	for _, item := range request.Items {
		model, upstream := strings.TrimSpace(item.Mapping.Model), strings.TrimSpace(item.Mapping.UpstreamModel)
		ratio, err := billing.ParseRatio(strings.TrimSpace(item.Mapping.CostRatio))
		mapping := billing.ChannelMapping{Model: model, ChannelID: item.ChannelID, ChannelName: "preview", VerificationEvidence: item.Mapping.VerificationEvidence, UpstreamModel: upstream, Priority: item.Mapping.Priority, Weight: item.Mapping.Weight, CostRatio: ratio, Status: billing.MappingStatus(item.Mapping.Status)}
		if mapping.Status == "" {
			mapping.Status = billing.MappingActive
		}
		if err != nil || ratio <= 0 || mapping.Validate() != nil || !uniqueBatchItem(item.ItemID, seenIDs) || !validID(item.ChannelID) || seenModels[item.ChannelID+":"+model] || (item.MappingID != "" && (!validID(item.MappingID) || item.ExpectedVersion == 0)) || (item.MappingID == "" && item.ExpectedVersion != 0) || (len(item.Mapping.VerificationEvidence) > 0 && !validJSONObject(item.Mapping.VerificationEvidence)) {
			return BatchMappingPreview{}, ErrValidation
		}
		seenModels[item.ChannelID+":"+model] = true
		existing, err := s.ListMappings(ctx, item.ChannelID)
		if err != nil {
			return BatchMappingPreview{}, err
		}
		action := "create"
		if item.MappingID != "" {
			action = "update"
		} else {
			for _, current := range existing {
				if current.Model == model {
					action = "preserve"
				}
			}
		}
		preview.Items = append(preview.Items, BatchMappingPreviewItem{ItemID: item.ItemID, ChannelID: item.ChannelID, Model: model, UpstreamModel: upstream, Action: action})
	}
	// Bind submitted inputs, not changing repository state, so safe retries keep the same hash.
	hash, err := mutationHash("channel.mapping.batch.preview", map[string]any{"items": request.Items, "reason": strings.TrimSpace(request.Reason)})
	preview.PreviewHash = hash
	return preview, err
}

func (s *Service) ApplyBatchMappings(ctx context.Context, actor Actor, request BatchMappingRequest, key string) ([]BatchMappingResult, error) {
	preview, err := s.PreviewBatchMappings(ctx, actor, request, key)
	if err != nil {
		return nil, err
	}
	if request.PreviewHash != preview.PreviewHash {
		return nil, ErrVersionConflict
	}
	results := make([]BatchMappingResult, 0, len(request.Items))
	for _, item := range request.Items {
		result := BatchMappingResult{ItemID: item.ItemID, Status: "applied"}
		var value MappingView
		var err error
		if item.MappingID != "" {
			value, err = s.UpdateMapping(ctx, actor, item.ChannelID, item.MappingID, item.ExpectedVersion, item.Mapping, request.Reason, batchItemKey(key, item.ItemID))
		} else {
			value, err = s.CreateMapping(ctx, actor, item.ChannelID, item.Mapping, request.Reason, batchItemKey(key, item.ItemID))
			// An existing manual mapping is never implicitly updated by discovery/import.
			if errors.Is(err, ErrValidation) {
				existing, loadErr := s.ListMappings(ctx, item.ChannelID)
				if loadErr == nil {
					for _, current := range existing {
						if current.Model == strings.TrimSpace(item.Mapping.Model) {
							value, err, result.Status = current, nil, "preserved"
							break
						}
					}
				}
			}
		}
		if err != nil {
			result.Status, result.Code = "failed", batchErrorCode(err)
		} else {
			result.Mapping = &value
		}
		results = append(results, result)
	}
	return results, nil
}

func validateBatch(actor Actor, reason, key string, size int) error {
	if err := validateWrite(actor, reason, key); err != nil {
		return err
	}
	if size < 1 || size > maxBatchItems {
		return ErrValidation
	}
	return nil
}

func uniqueBatchItem(id string, seen map[string]bool) bool {
	if len(id) < 1 || len(id) > 64 || !validSlug(id) || seen[id] {
		return false
	}
	seen[id] = true
	return true
}

func batchItemKey(key, itemID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(key) + ":" + itemID))
	return "batch:" + hex.EncodeToString(sum[:])
}

func batchErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrValidation), errors.Is(err, ErrInvalidTarget):
		return "VALIDATION_ERROR"
	case errors.Is(err, ErrTargetForbidden):
		return "CHANNEL_TARGET_FORBIDDEN"
	case errors.Is(err, ErrVersionConflict), errors.Is(err, ErrIdempotencyConflict):
		return "CHANNEL_CONFLICT"
	case errors.Is(err, ErrNotFound):
		return "CHANNEL_NOT_FOUND"
	case errors.Is(err, ErrLegacyReadOnly):
		return "CHANNEL_LEGACY_READ_ONLY"
	default:
		return "INTERNAL_ERROR"
	}
}
