package billing

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"
)

// Memory implements every billing repository interface with the same
// contract semantics as mysqlrepo. It exists for tests and is never wired
// as a production store.
type Memory struct {
	mu              sync.Mutex
	pricing         map[string]ModelPricing      // by model
	capabilities    map[string]ModelCapabilities // by model
	mappings        map[string]ChannelMapping    // by id
	logs            map[string]RequestLog        // by id
	logsByNewAPI    map[string]string            // newapi_log_id -> id
	pricingRevision map[string]uint64
	pricingHistory  map[string][]ModelPricingRevision
	pricingReceipts map[string]memoryPricingReceipt
	compatibility   map[string]CompatibilityCheck
	imagePublished  map[string]bool
}

func NewMemory() *Memory {
	return &Memory{
		pricing:         make(map[string]ModelPricing),
		capabilities:    make(map[string]ModelCapabilities),
		mappings:        make(map[string]ChannelMapping),
		logs:            make(map[string]RequestLog),
		logsByNewAPI:    make(map[string]string),
		pricingRevision: make(map[string]uint64),
		pricingHistory:  make(map[string][]ModelPricingRevision),
		pricingReceipts: make(map[string]memoryPricingReceipt),
		compatibility:   make(map[string]CompatibilityCheck),
		imagePublished:  make(map[string]bool),
	}
}

func (m *Memory) ListCompatibility(_ context.Context, query CompatibilityQuery) ([]CompatibilityCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]CompatibilityCheck, 0)
	for _, check := range m.compatibility {
		if query.Model != "" && check.Model != query.Model || query.State != "" && check.State != query.State {
			continue
		}
		items = append(items, check)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	if len(items) > query.Limit {
		items = items[:query.Limit]
	}
	return items, nil
}

func (m *Memory) GetCompatibility(_ context.Context, id string) (CompatibilityCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value, ok := m.compatibility[id]
	if !ok {
		return CompatibilityCheck{}, ErrNotFound
	}
	return value, nil
}

func (m *Memory) CreateCompatibility(_ context.Context, check CompatibilityCheck) (CompatibilityCheck, error) {
	if err := check.Validate(); err != nil {
		return CompatibilityCheck{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.compatibility {
		if existing.Model == check.Model && existing.Key.String() == check.Key.String() {
			return CompatibilityCheck{}, ErrValidation
		}
	}
	if check.ID == "" {
		id, err := NewID()
		if err != nil {
			return CompatibilityCheck{}, err
		}
		check.ID = id
	}
	if check.State == "" {
		check.State = CompatibilityCandidate
	}
	if check.CreatedAt.IsZero() {
		check.CreatedAt = time.Now().UTC()
	}
	check.UpdatedAt = check.CreatedAt
	m.compatibility[check.ID] = check
	return check, nil
}

func (m *Memory) TransitionCompatibility(_ context.Context, id string, from, to CompatibilityState, reason string) (CompatibilityCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	check, ok := m.compatibility[id]
	if !ok {
		return CompatibilityCheck{}, ErrNotFound
	}
	if check.State != from || !CanTransitionCompatibility(from, to) {
		return CompatibilityCheck{}, ErrCompatibilityTransition
	}
	check.State, check.Reason, check.UpdatedAt = to, strings.TrimSpace(reason), time.Now().UTC()
	m.compatibility[id] = check
	return check, nil
}

func (m *Memory) RecordCompatibilityReview(_ context.Context, id string, state CompatibilityState, evidenceRef, reason string) (CompatibilityCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	check, ok := m.compatibility[id]
	if !ok {
		return CompatibilityCheck{}, ErrNotFound
	}
	if check.State != state || strings.TrimSpace(evidenceRef) == "" || len(evidenceRef) > 500 {
		return CompatibilityCheck{}, ErrCompatibilityTransition
	}
	check.EvidenceRef, check.Reason, check.UpdatedAt = strings.TrimSpace(evidenceRef), strings.TrimSpace(reason), time.Now().UTC()
	m.compatibility[id] = check
	return check, nil
}

func (m *Memory) UpsertPricing(_ context.Context, pricing ModelPricing) (ModelPricing, error) {
	if err := pricing.Validate(); err != nil {
		return ModelPricing{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	existing, ok := m.pricing[pricing.Model]
	if ok {
		p := pricing
		p.ID = existing.ID
		if existing.Type == TypeImage && (existing.V1Status == V1Enabled || m.imagePublished[existing.Model]) && !ImagePriceIdentityEqual(existing, p) {
			return ModelPricing{}, ErrImagePricingFrozen
		}
		if !CanTransitionV1(existing.V1Status, pricing.V1Status) {
			return ModelPricing{}, ErrStateTransition
		}
		if err := ValidateExecutionPricingTransition(existing, pricing); err != nil {
			return ModelPricing{}, err
		}
		pricing.ID = existing.ID
		pricing.CreatedAt = existing.CreatedAt
	} else {
		pricing.Serving = true
		if pricing.ID == "" {
			id, err := NewID()
			if err != nil {
				return ModelPricing{}, err
			}
			pricing.ID = id
		}
		pricing.CreatedAt = now
	}
	pricing.UpdatedAt = now
	m.pricing[pricing.Model] = pricing
	if ok {
		m.pricingRevision[pricing.Model]++
	} else {
		m.pricingRevision[pricing.Model] = 1
	}
	return pricing, nil
}

func (m *Memory) GetPricingByModel(_ context.Context, model string) (ModelPricing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pricing, ok := m.pricing[model]
	if !ok {
		return ModelPricing{}, ErrNotFound
	}
	return pricing, nil
}

func (m *Memory) GetEnabledPricing(_ context.Context, model string) (ModelPricing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pricing, ok := m.pricing[model]
	if !ok || pricing.Status != PricingActive || pricing.V1Status != V1Enabled || !pricing.Serving || !m.hasActiveMappingLocked(model) {
		return ModelPricing{}, ErrNotFound
	}
	return pricing, nil
}

func (m *Memory) ListEnabledPricing(_ context.Context) ([]ModelPricing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ModelPricing, 0)
	for _, pricing := range m.pricing {
		if pricing.Status == PricingActive && pricing.V1Status == V1Enabled && pricing.Serving && m.hasActiveMappingLocked(pricing.Model) {
			out = append(out, pricing)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out, nil
}

func (m *Memory) hasActiveMappingLocked(model string) bool {
	for _, mapping := range m.mappings {
		if mapping.Model == model && mapping.Status == MappingActive {
			return true
		}
	}
	return false
}

func (m *Memory) UpsertCapabilities(_ context.Context, capabilities ModelCapabilities) (ModelCapabilities, error) {
	if err := capabilities.Validate(); err != nil {
		return ModelCapabilities{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.capabilities[capabilities.Model]
	if ok {
		capabilities.ID = existing.ID
	} else if capabilities.ID == "" {
		id, err := NewID()
		if err != nil {
			return ModelCapabilities{}, err
		}
		capabilities.ID = id
	}
	capabilities.UpdatedAt = time.Now().UTC()
	m.capabilities[capabilities.Model] = capabilities
	return capabilities, nil
}

func (m *Memory) GetCapabilitiesByModel(_ context.Context, model string) (ModelCapabilities, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	capabilities, ok := m.capabilities[model]
	if !ok {
		return ModelCapabilities{}, ErrNotFound
	}
	return capabilities, nil
}

func (m *Memory) CreateMapping(_ context.Context, mapping ChannelMapping) (ChannelMapping, error) {
	if err := mapping.Validate(); err != nil {
		return ChannelMapping{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.mappings {
		if existing.Model == mapping.Model && existing.ChannelName == mapping.ChannelName {
			return ChannelMapping{}, ErrValidation
		}
	}
	if mapping.ID == "" {
		id, err := NewID()
		if err != nil {
			return ChannelMapping{}, err
		}
		mapping.ID = id
	}
	now := time.Now().UTC()
	mapping.DesiredVersion = 1
	mapping.SyncedVersion = nil
	mapping.CreatedAt = now
	mapping.UpdatedAt = now
	m.mappings[mapping.ID] = mapping
	return mapping, nil
}

func (m *Memory) UpdateMappingDesired(_ context.Context, mapping ChannelMapping) (ChannelMapping, error) {
	if err := mapping.Validate(); err != nil {
		return ChannelMapping{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.mappings[mapping.ID]
	if !ok {
		return ChannelMapping{}, ErrNotFound
	}
	if p := m.pricing[existing.Model]; p.Type == TypeImage && (p.V1Status == V1Enabled || m.imagePublished[p.Model]) && (existing.Model != mapping.Model || existing.ChannelID != mapping.ChannelID || existing.UpstreamModel != mapping.UpstreamModel || existing.CostRatio != mapping.CostRatio) {
		return ChannelMapping{}, ErrImagePricingFrozen
	}
	if existing.DesiredVersion != mapping.DesiredVersion {
		return ChannelMapping{}, ErrVersionConflict
	}
	mapping.DesiredVersion = existing.DesiredVersion + 1
	mapping.SyncedVersion = existing.SyncedVersion
	mapping.CreatedAt = existing.CreatedAt
	mapping.UpdatedAt = time.Now().UTC()
	m.mappings[mapping.ID] = mapping
	return mapping, nil
}

func (m *Memory) GetMappingByID(_ context.Context, id string) (ChannelMapping, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mapping, ok := m.mappings[id]
	if !ok {
		return ChannelMapping{}, ErrNotFound
	}
	return mapping, nil
}

func (m *Memory) ConfirmMappingSync(_ context.Context, id string, version uint64, channelID uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mapping, ok := m.mappings[id]
	if !ok {
		return ErrNotFound
	}
	if mapping.DesiredVersion != version || channelID == 0 ||
		(mapping.NewAPIChannelID != nil && *mapping.NewAPIChannelID != channelID) {
		return ErrVersionConflict
	}
	mapping.NewAPIChannelID = &channelID
	mapping.SyncedVersion = &version
	m.mappings[id] = mapping
	return nil
}

func (m *Memory) MarkMappingSynced(_ context.Context, id string, version uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.mappings[id]
	if !ok {
		return ErrNotFound
	}
	if existing.DesiredVersion != version {
		return ErrVersionConflict
	}
	existing.SyncedVersion = &version
	existing.UpdatedAt = time.Now().UTC()
	m.mappings[id] = existing
	return nil
}

func (m *Memory) ListMappingsByModel(_ context.Context, model string) ([]ChannelMapping, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ChannelMapping, 0)
	for _, mapping := range m.mappings {
		if mapping.Model == model {
			out = append(out, mapping)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].ChannelName < out[j].ChannelName
	})
	return out, nil
}

func (m *Memory) InsertIdempotent(_ context.Context, log RequestLog) (RequestLog, bool, error) {
	if err := log.Validate(); err != nil {
		return RequestLog{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if existingID, ok := m.logsByNewAPI[log.NewAPILogID]; ok {
		existing := m.logs[existingID]
		if existing.ImageBillingSnapshot != nil || log.ImageBillingSnapshot != nil || existing.RequestType == RequestImage || log.RequestType == RequestImage {
			if !SameImageRequestFact(existing, log) {
				return RequestLog{}, false, ErrValidation
			}
		}
		return m.logs[existingID], false, nil
	}
	if log.ID == "" {
		id, err := NewID()
		if err != nil {
			return RequestLog{}, false, err
		}
		log.ID = id
	}
	if log.CreatedAt.IsZero() {
		log.CreatedAt = time.Now().UTC()
	}
	log.IsBilled = false
	log.BilledAt = nil
	m.logs[log.ID] = log
	m.logsByNewAPI[log.NewAPILogID] = log.ID
	return log, true, nil
}

func (m *Memory) MarkBilled(_ context.Context, id string, billedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	log, ok := m.logs[id]
	if !ok {
		return ErrNotFound
	}
	if log.IsBilled {
		return ErrAlreadyBilled
	}
	log.IsBilled = true
	at := billedAt.UTC()
	log.BilledAt = &at
	m.logs[id] = log
	return nil
}

func (m *Memory) ListUnbilled(_ context.Context, limit int, afterUser ...string) ([]RequestLog, error) {
	if limit <= 0 {
		return nil, ErrValidation
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]RequestLog, 0)
	for _, log := range m.logs {
		if !log.IsBilled {
			out = append(out, log)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	// 与 SQL 相同：每用户只取最早未结算事实，不能越过该用户的失败记录。
	heads := make([]RequestLog, 0)
	seen := make(map[string]bool)
	for _, log := range out {
		if seen[log.UserID] {
			continue
		}
		seen[log.UserID] = true
		if len(afterUser) > 0 && log.UserID <= afterUser[0] {
			continue
		}
		heads = append(heads, log)
	}
	// 以稳定属主轮转，不让同一活跃用户不断产生的新 head 延长扫描。
	sort.Slice(heads, func(i, j int) bool { return heads[i].UserID < heads[j].UserID })
	if len(heads) > limit {
		heads = heads[:limit]
	}
	return heads, nil
}

func (m *Memory) ListByUser(_ context.Context, userID string, limit int, cursor *LogCursor) ([]RequestLog, error) {
	if limit <= 0 {
		return nil, ErrValidation
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]RequestLog, 0)
	for _, log := range m.logs {
		if log.UserID != userID {
			continue
		}
		if cursor != nil {
			if log.CreatedAt.After(cursor.CreatedAt) {
				continue
			}
			if log.CreatedAt.Equal(cursor.CreatedAt) && log.ID >= cursor.ID {
				continue
			}
		}
		out = append(out, log)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

type memoryPricingReceipt struct {
	RequestHash string
	Result      VersionedModelPricing
}

func (m *Memory) ListAdminPricing(_ context.Context, query AdminPricingQuery) (AdminPricingPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]VersionedModelPricing, 0)
	search := strings.ToLower(query.Search)
	for model, pricing := range m.pricing {
		if query.Status != "" && pricing.Status != query.Status {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(model+" "+pricing.DisplayName+" "+pricing.Provider), search) {
			continue
		}
		revision := m.pricingRevision[model]
		if revision == 0 {
			revision = 1
		}
		items = append(items, VersionedModelPricing{Pricing: pricing, Revision: revision})
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].Pricing.UpdatedAt.Equal(items[j].Pricing.UpdatedAt) {
			return items[i].Pricing.UpdatedAt.After(items[j].Pricing.UpdatedAt)
		}
		return items[i].Pricing.Model < items[j].Pricing.Model
	})
	total := int64(len(items))
	start := (query.Page - 1) * query.PageSize
	if start > len(items) {
		start = len(items)
	}
	end := start + query.PageSize
	if end > len(items) {
		end = len(items)
	}
	return AdminPricingPage{Items: append([]VersionedModelPricing(nil), items[start:end]...), Page: query.Page, PageSize: query.PageSize, Total: total}, nil
}

func (m *Memory) GetAdminPricing(_ context.Context, model string) (VersionedModelPricing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pricing, ok := m.pricing[model]
	if !ok {
		return VersionedModelPricing{}, ErrNotFound
	}
	revision := m.pricingRevision[model]
	if revision == 0 {
		revision = 1
	}
	return VersionedModelPricing{Pricing: pricing, Revision: revision}, nil
}

func (m *Memory) PricingRevisions(_ context.Context, model string, limit int) ([]ModelPricingRevision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	history := m.pricingHistory[model]
	out := make([]ModelPricingRevision, 0, len(history))
	for i := len(history) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, history[i])
	}
	return out, nil
}

func (m *Memory) ApplyPricingMutation(_ context.Context, mutation PricingMutation) (VersionedModelPricing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	scope := "billing.model.update"
	if mutation.Create {
		scope = "billing.model.create"
	}
	if mutation.Serving != nil {
		if *mutation.Serving {
			scope = "billing.model.recover"
		} else {
			scope = "billing.model.takedown"
		}
	}
	receiptKey := mutation.Actor.UserID + "\x00" + scope + "\x00" + mutation.IdempotencyKey
	if receipt, ok := m.pricingReceipts[receiptKey]; ok {
		if receipt.RequestHash != mutation.RequestHash {
			return VersionedModelPricing{}, ErrPricingIdempotencyConflict
		}
		return receipt.Result, nil
	}
	if mutation.ManualImageContract != nil && mutation.ManualImageContract.ValidateWriteSources() != nil {
		return VersionedModelPricing{}, ErrValidation
	}
	now := mutation.At.UTC().Truncate(time.Second)
	existing, exists := m.pricing[mutation.Pricing.Model]
	var result VersionedModelPricing
	if mutation.Create {
		if exists || mutation.ExpectedRevision != 0 || mutation.Pricing.V1Status != V1Candidate {
			return VersionedModelPricing{}, ErrPricingRevisionConflict
		}
		mutation.Pricing.Serving = true
		if mutation.Pricing.Type == TypeImage {
			mutation.Pricing.Serving = false
		}
		mutation.Pricing.CreatedAt, mutation.Pricing.UpdatedAt = now, now
		result = VersionedModelPricing{Pricing: mutation.Pricing, Revision: 1}
	} else {
		if !exists {
			return VersionedModelPricing{}, ErrNotFound
		}
		currentRevision := m.pricingRevision[mutation.Pricing.Model]
		if currentRevision == 0 {
			currentRevision = 1
		}
		if currentRevision != mutation.ExpectedRevision {
			return VersionedModelPricing{}, &PricingRevisionConflictError{CurrentRevision: currentRevision}
		}
		if err := ValidateExecutionPricingTransition(existing, mutation.Pricing); err != nil {
			return VersionedModelPricing{}, err
		}
		mutation.Pricing.ID = existing.ID
		if existing.Type == TypeImage && (existing.V1Status == V1Enabled || m.imagePublished[existing.Model]) && !ImagePriceIdentityEqual(existing, mutation.Pricing) {
			return VersionedModelPricing{}, ErrImagePricingFrozen
		}
		mutation.Pricing.V1Status = existing.V1Status
		mutation.Pricing.CreatedAt = existing.CreatedAt
		mutation.Pricing.UpdatedAt = now
		mutation.Pricing.Serving = existing.Serving
		if mutation.Serving != nil {
			mutation.Pricing.Serving = *mutation.Serving
		}
		result = VersionedModelPricing{Pricing: mutation.Pricing, Revision: currentRevision + 1}
	}
	if mutation.Serving != nil {
		mappingIDs := make([]string, 0)
		for id, mapping := range m.mappings {
			if mapping.Model == result.Pricing.Model {
				mappingIDs = append(mappingIDs, id)
			}
		}
		sort.Strings(mappingIDs)
		mappings := make([]ServingMappingResult, 0, len(mappingIDs))
		for _, id := range mappingIDs {
			mapping := m.mappings[id]
			mappings = append(mappings, ServingMappingResult{MappingID: id, NewAPIChannelID: mapping.NewAPIChannelID, Pushed: true})
		}
		result.ServingResult = &ServingResult{State: "applied", Mappings: mappings, Converging: false}
	}
	snapshot, err := json.Marshal(ProjectAdminPricing(result))
	if err != nil {
		return VersionedModelPricing{}, err
	}
	revisionID, err := NewID()
	if err != nil {
		return VersionedModelPricing{}, err
	}
	if mutation.ImageCandidateMapping != nil {
		mapping := *mutation.ImageCandidateMapping
		if !mutation.Create || result.Pricing.Type != TypeImage || mapping.Model != result.Pricing.Model ||
			mapping.Status != MappingDisabled || mapping.CostRatio != FullPrice || mapping.Validate() != nil {
			return VersionedModelPricing{}, ErrValidation
		}
		if !mapping.DeclaresImageCapabilities() || (mapping.ImageProtocolRunnable() && !mapping.HasPlannedImageContract()) {
			return VersionedModelPricing{}, ErrValidation
		}
		for _, existing := range m.mappings {
			if existing.ChannelID == mapping.ChannelID && (existing.Priority != mapping.Priority || existing.Weight != mapping.Weight) {
				return VersionedModelPricing{}, ErrOnboardingRoutingConflict
			}
		}
		mapping.ID, err = NewID()
		if err != nil {
			return VersionedModelPricing{}, err
		}
		mapping.CreatedAt, mapping.UpdatedAt, mapping.DesiredVersion = now, now, 1
		mapping.VerificationEvidence = append(json.RawMessage(nil), mapping.VerificationEvidence...)
		m.mappings[mapping.ID] = mapping
	}
	actor := mutation.Actor.UserID
	m.pricing[result.Pricing.Model] = result.Pricing
	m.pricingRevision[result.Pricing.Model] = result.Revision
	m.pricingHistory[result.Pricing.Model] = append(m.pricingHistory[result.Pricing.Model], ModelPricingRevision{
		ID: revisionID, Model: result.Pricing.Model, Revision: result.Revision, Snapshot: snapshot,
		ChangedBy: &actor, Reason: mutation.Reason, IdempotencyKey: mutation.IdempotencyKey, CreatedAt: now,
	})
	m.pricingReceipts[receiptKey] = memoryPricingReceipt{RequestHash: mutation.RequestHash, Result: result}
	return result, nil
}

func (m *Memory) ReplayServingMutation(_ context.Context, actorUserID string, serving bool, idempotencyKey, requestHash string) (VersionedModelPricing, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	scope := "billing.model.takedown"
	if serving {
		scope = "billing.model.recover"
	}
	receipt, ok := m.pricingReceipts[actorUserID+"\x00"+scope+"\x00"+idempotencyKey]
	if !ok {
		return VersionedModelPricing{}, false, nil
	}
	if receipt.RequestHash != requestHash {
		return VersionedModelPricing{}, true, ErrPricingIdempotencyConflict
	}
	return receipt.Result, true, nil
}

func (m *Memory) RetryServingMirror(_ context.Context, _ string, model string, serving bool, _ string) (VersionedModelPricing, error) {
	current, err := m.GetAdminPricing(context.Background(), model)
	if err != nil {
		return VersionedModelPricing{}, err
	}
	if current.Pricing.Serving != serving {
		return VersionedModelPricing{}, ErrPricingRevisionConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	results := make([]ServingMappingResult, 0)
	for id, mapping := range m.mappings {
		if mapping.Model != model {
			continue
		}
		results = append(results, ServingMappingResult{MappingID: id, NewAPIChannelID: mapping.NewAPIChannelID, Pushed: true})
	}
	current.ServingResult = &ServingResult{State: "applied", Mappings: results}
	return current, nil
}

func (m *Memory) EnableCandidate(_ context.Context, command AdmissionEnableCommand) error {
	if command.Pricing.Type == TypeImage && !command.Mapping.ImageProtocolRunnable() {
		return ErrPublicationUnavailable
	}
	if command.OperatorID == "" || command.Pricing.Model != command.Capabilities.Model || command.Pricing.Model != command.Mapping.Model {
		return ErrValidation
	}
	if err := command.Pricing.Validate(); err != nil {
		return err
	}
	if err := command.Capabilities.Validate(); err != nil {
		return err
	}
	if err := command.Mapping.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.pricing[command.Pricing.Model]
	if !ok || current.V1Status != V1Candidate {
		return ErrStateTransition
	}
	if err := ValidateExecutionPricingTransition(current, command.Pricing); err != nil {
		return err
	}
	if command.RequireConsistentRouting {
		if command.Mapping.ChannelID == "" {
			return ErrOnboardingRoutingConflict
		}
		for _, existing := range m.mappings {
			if existing.ChannelID == command.Mapping.ChannelID && !(existing.Model == command.Mapping.Model && existing.ChannelName == command.Mapping.ChannelName) && (existing.Priority != command.Mapping.Priority || existing.Weight != command.Mapping.Weight) {
				return ErrOnboardingRoutingConflict
			}
		}
	}
	command.Pricing.V1Status = V1Enabled
	if command.Pricing.Type == TypeImage {
		m.imagePublished[command.Pricing.Model] = true
		command.Pricing.Serving = false
	}
	command.Pricing.ID = current.ID
	command.Pricing.CreatedAt = current.CreatedAt
	command.Pricing.UpdatedAt = time.Now().UTC()
	m.pricing[command.Pricing.Model] = command.Pricing
	if command.Mapping.ID == "" {
		id, err := NewID()
		if err != nil {
			return err
		}
		command.Mapping.ID = id
	}
	command.Mapping.DesiredVersion = 1
	command.Mapping.CreatedAt = command.Pricing.UpdatedAt
	command.Mapping.UpdatedAt = command.Pricing.UpdatedAt
	m.mappings[command.Mapping.ID] = command.Mapping
	m.capabilities[command.Capabilities.Model] = command.Capabilities
	return nil
}
