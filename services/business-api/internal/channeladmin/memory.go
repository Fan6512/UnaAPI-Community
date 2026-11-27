package channeladmin

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

type memoryReceipt struct {
	hash    string
	channel *Channel
	mapping *MappingView
}

type Memory struct {
	mu             sync.Mutex
	channels       map[string]Channel
	envelopes      map[string]SecretEnvelope
	mappings       map[string]billing.ChannelMapping
	receipts       map[string]memoryReceipt
	modelRevisions map[string]uint64
}

func NewMemory() *Memory {
	return &Memory{channels: map[string]Channel{}, envelopes: map[string]SecretEnvelope{}, mappings: map[string]billing.ChannelMapping{}, receipts: map[string]memoryReceipt{}, modelRevisions: map[string]uint64{}}
}

func (m *Memory) SetModelPricingRevision(model string, revision uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.modelRevisions[model] = revision
}

func (m *Memory) ListChannels(_ context.Context, query ChannelQuery) (ChannelPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]Channel, 0)
	for _, value := range m.channels {
		if query.Status != "" && value.Status != query.Status {
			continue
		}
		if query.Provider != "" && value.Provider != query.Provider {
			continue
		}
		search := strings.ToLower(query.Search)
		if search != "" && !strings.Contains(strings.ToLower(value.Name+" "+value.Provider+" "+value.Region), search) {
			continue
		}
		items = append(items, m.projectChannel(value))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	total := int64(len(items))
	start := (query.Page - 1) * query.PageSize
	if start > len(items) {
		start = len(items)
	}
	end := start + query.PageSize
	if end > len(items) {
		end = len(items)
	}
	return ChannelPage{Items: append([]Channel(nil), items[start:end]...), Page: query.Page, PageSize: query.PageSize, Total: total}, nil
}

func (m *Memory) GetChannel(_ context.Context, id string) (Channel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value, ok := m.channels[id]
	if !ok {
		return Channel{}, ErrNotFound
	}
	return m.projectChannel(value), nil
}

func (m *Memory) GetCredentialEnvelope(_ context.Context, id string) (SecretEnvelope, CredentialMetadata, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value, ok := m.channels[id]
	if !ok {
		return SecretEnvelope{}, CredentialMetadata{}, ErrNotFound
	}
	envelope, ok := m.envelopes[id]
	if !ok || value.Credential == nil {
		return SecretEnvelope{}, CredentialMetadata{}, ErrCredentialMissing
	}
	return cloneEnvelope(envelope), *value.Credential, nil
}

func (m *Memory) ApplyChannelMutation(_ context.Context, mutation ChannelMutation) (Channel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	receiptKey := mutation.Actor.UserID + "|channel." + mutation.Kind + "|" + mutation.IdempotencyKey
	if receipt, ok := m.receipts[receiptKey]; ok {
		if receipt.hash != mutation.RequestHash || receipt.channel == nil {
			return Channel{}, ErrIdempotencyConflict
		}
		return cloneChannel(*receipt.channel), nil
	}
	var result Channel
	switch mutation.Kind {
	case "adopt":
		return Channel{}, ErrAdoptionBlocked
	case "create":
		if _, exists := m.channels[mutation.Channel.ID]; exists || mutation.Envelope == nil || mutation.Credential == nil {
			return Channel{}, ErrVersionConflict
		}
		for _, existing := range m.channels {
			if strings.EqualFold(existing.Name, mutation.Channel.Name) {
				return Channel{}, ErrValidation
			}
		}
		result = cloneChannel(mutation.Channel)
		metadata := *mutation.Credential
		result.Credential = &metadata
		m.channels[result.ID] = result
		m.envelopes[result.ID] = cloneEnvelope(*mutation.Envelope)
	case "update":
		current, ok := m.channels[mutation.Channel.ID]
		if !ok {
			return Channel{}, ErrNotFound
		}
		if current.DesiredVersion != mutation.ExpectedVersion {
			return Channel{}, ErrVersionConflict
		}
		current.Name, current.Provider, current.AdapterType, current.BaseURL, current.Region, current.Settings = mutation.Channel.Name, mutation.Channel.Provider, mutation.Channel.AdapterType, mutation.Channel.BaseURL, mutation.Channel.Region, cloneJSON(mutation.Channel.Settings)
		current.DefaultPriority, current.DefaultWeight, current.Status = mutation.Channel.DefaultPriority, mutation.Channel.DefaultWeight, mutation.Channel.Status
		current.DesiredVersion++
		current.UpdatedAt = mutation.At
		m.bumpMappings(current.ID, mutation.At)
		m.channels[current.ID] = current
		result = current
	case "credential":
		current, ok := m.channels[mutation.Channel.ID]
		if !ok {
			return Channel{}, ErrNotFound
		}
		if current.Credential == nil || current.Credential.Version != mutation.ExpectedCredentialVersion || mutation.Envelope == nil || mutation.Credential == nil {
			return Channel{}, ErrVersionConflict
		}
		metadata := *mutation.Credential
		metadata.CreatedAt = current.Credential.CreatedAt
		metadata.UpdatedAt = mutation.At
		current.Credential = &metadata
		current.DesiredVersion++
		current.UpdatedAt = mutation.At
		m.envelopes[current.ID] = cloneEnvelope(*mutation.Envelope)
		m.bumpMappings(current.ID, mutation.At)
		m.channels[current.ID] = current
		result = current
	default:
		return Channel{}, ErrValidation
	}
	result = m.projectChannel(result)
	copyValue := cloneChannel(result)
	m.receipts[receiptKey] = memoryReceipt{hash: mutation.RequestHash, channel: &copyValue}
	return result, nil
}

func (m *Memory) ListChannelMappings(_ context.Context, channelID string) ([]MappingView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.channels[channelID]; !ok {
		return nil, ErrNotFound
	}
	values := make([]MappingView, 0)
	for _, mapping := range m.mappings {
		if mapping.ChannelID == channelID {
			values = append(values, projectMemoryMapping(mapping))
		}
	}
	sort.Slice(values, func(i, j int) bool {
		if values[i].Priority == values[j].Priority {
			return values[i].Model < values[j].Model
		}
		return values[i].Priority < values[j].Priority
	})
	return values, nil
}

func (m *Memory) ApplyMappingMutation(_ context.Context, mutation MappingMutation) (MappingView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	scope := "update"
	if mutation.Create {
		scope = "create"
	}
	receiptKey := mutation.Actor.UserID + "|channel.mapping." + scope + "|" + mutation.IdempotencyKey
	if receipt, ok := m.receipts[receiptKey]; ok {
		if receipt.hash != mutation.RequestHash || receipt.mapping == nil {
			return MappingView{}, ErrIdempotencyConflict
		}
		return cloneMappingView(*receipt.mapping), nil
	}
	if mutation.ExpectedPricingRevision != 0 && m.modelRevisions[mutation.Mapping.Model] != mutation.ExpectedPricingRevision {
		return MappingView{}, ErrPricingRevisionConflict
	}
	// 内存仓库没有成本事实；带严格上架合同的首次写入必须拒绝，已确认 receipt 仍可重放。
	if mutation.RequireOnboardingEvidence {
		return MappingView{}, ErrValidation
	}
	channel, ok := m.channels[mutation.Mapping.ChannelID]
	if !ok {
		return MappingView{}, ErrNotFound
	}
	result := mutation.Mapping
	if mutation.RequireConsistentRouting {
		for id, existing := range m.mappings {
			if existing.ChannelID == result.ChannelID && (mutation.Create || id != result.ID) && (existing.Priority != result.Priority || existing.Weight != result.Weight) {
				return MappingView{}, ErrRoutingConflict
			}
		}
	}
	if mutation.Create {
		if _, exists := m.mappings[result.ID]; exists {
			return MappingView{}, ErrValidation
		}
		for _, existing := range m.mappings {
			if existing.ChannelID == result.ChannelID && existing.Model == result.Model {
				return MappingView{}, ErrValidation
			}
		}
		result.ChannelName, result.DesiredVersion, result.SyncedVersion, result.CreatedAt, result.UpdatedAt = channel.Name, 1, nil, mutation.At, mutation.At
	} else {
		current, exists := m.mappings[result.ID]
		if !exists || current.ChannelID != result.ChannelID {
			return MappingView{}, ErrNotFound
		}
		if current.DesiredVersion != mutation.ExpectedVersion {
			return MappingView{}, ErrVersionConflict
		}
		result.ChannelName, result.NewAPIChannelID, result.DesiredVersion, result.SyncedVersion, result.CreatedAt, result.UpdatedAt = channel.Name, current.NewAPIChannelID, current.DesiredVersion+1, current.SyncedVersion, current.CreatedAt, mutation.At
	}
	m.mappings[result.ID] = result
	view := projectMemoryMapping(result)
	copyValue := cloneMappingView(view)
	m.receipts[receiptKey] = memoryReceipt{hash: mutation.RequestHash, mapping: &copyValue}
	return view, nil
}

func (m *Memory) projectChannel(value Channel) Channel {
	value = cloneChannel(value)
	value.MappingCount = 0
	value.Outbox = OutboxSummary{}
	for _, mapping := range m.mappings {
		if mapping.ChannelID != value.ID {
			continue
		}
		value.MappingCount++
		if mapping.SyncedVersion == nil || *mapping.SyncedVersion != mapping.DesiredVersion {
			value.Outbox.Status = "pending"
		}
	}
	return value
}

func (m *Memory) bumpMappings(channelID string, at time.Time) {
	for id, mapping := range m.mappings {
		if mapping.ChannelID != channelID {
			continue
		}
		mapping.DesiredVersion++
		mapping.UpdatedAt = at
		m.mappings[id] = mapping
	}
}

func projectMemoryMapping(value billing.ChannelMapping) MappingView {
	return MappingView{ID: value.ID, ChannelID: value.ChannelID, Model: value.Model, ChannelName: value.ChannelName, NewAPIChannelID: value.NewAPIChannelID, UpstreamModel: value.UpstreamModel, Priority: value.Priority, Weight: value.Weight, CostRatio: value.CostRatio.String(), Status: string(value.Status), DesiredVersion: value.DesiredVersion, SyncedVersion: value.SyncedVersion, VerificationEvidence: cloneJSON(value.VerificationEvidence), Outbox: OutboxSummary{Status: "pending"}, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt}
}

func cloneEnvelope(value SecretEnvelope) SecretEnvelope {
	return SecretEnvelope{KEKVersion: value.KEKVersion, Nonce: append([]byte(nil), value.Nonce...), Ciphertext: append([]byte(nil), value.Ciphertext...)}
}
func cloneJSON(value json.RawMessage) json.RawMessage { return append(json.RawMessage(nil), value...) }
func cloneChannel(value Channel) Channel {
	value.Settings = cloneJSON(value.Settings)
	if value.Credential != nil {
		meta := *value.Credential
		value.Credential = &meta
	}
	return value
}
func cloneMappingView(value MappingView) MappingView {
	value.VerificationEvidence = cloneJSON(value.VerificationEvidence)
	return value
}
