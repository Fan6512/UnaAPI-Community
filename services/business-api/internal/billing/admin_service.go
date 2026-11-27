package billing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	defaultAdminPricingPageSize = 20
	maxAdminPricingPageSize     = 100
)

// AdminPricingInput 接收 Decimal 字符串，避免 JSON float 破坏金额精度。
type AdminPricingInput struct {
	SalesPolicy       *SalesPolicy  `json:"sales_policy"`
	Model             string        `json:"model"`
	DisplayName       string        `json:"display_name"`
	Provider          string        `json:"provider"`
	Type              PricingType   `json:"type"`
	Unit              PricingUnit   `json:"pricing_unit"`
	InputPrice        *string       `json:"input_price"`
	OutputPrice       *string       `json:"output_price"`
	UnitPrice         *string       `json:"unit_price"`
	CacheHitRatio     string        `json:"cache_hit_ratio"`
	CostInputPrice    *string       `json:"cost_input_price"`
	CostOutputPrice   *string       `json:"cost_output_price"`
	CostUnitPrice     *string       `json:"cost_unit_price"`
	CostCacheHitRatio *string       `json:"cost_cache_hit_ratio"`
	Status            PricingStatus `json:"status"`
}

// AdminPricingView 是管理端专用 DTO，可显示成本与毛利，但绝不复用到公开模型目录。
type AdminPricingView struct {
	EffectiveRevision      uint64        `json:"effective_revision,omitempty"`
	PriceSwitchOperationID string        `json:"price_switch_operation_id,omitempty"`
	SalesPolicy            *SalesPolicy  `json:"sales_policy"`
	ID                     string        `json:"id"`
	Model                  string        `json:"model"`
	DisplayName            string        `json:"display_name"`
	Provider               string        `json:"provider"`
	Type                   PricingType   `json:"type"`
	Unit                   PricingUnit   `json:"pricing_unit"`
	InputPrice             *string       `json:"input_price"`
	OutputPrice            *string       `json:"output_price"`
	UnitPrice              *string       `json:"unit_price"`
	CacheHitRatio          string        `json:"cache_hit_ratio"`
	CostInputPrice         *string       `json:"cost_input_price"`
	CostOutputPrice        *string       `json:"cost_output_price"`
	CostUnitPrice          *string       `json:"cost_unit_price"`
	CostCacheHitRatio      *string       `json:"cost_cache_hit_ratio"`
	InputMargin            *string       `json:"input_margin"`
	OutputMargin           *string       `json:"output_margin"`
	UnitMargin             *string       `json:"unit_margin"`
	V1Status               V1Status      `json:"v1_status"`
	Status                 PricingStatus `json:"status"`
	Serving                bool          `json:"serving"`
	Revision               uint64        `json:"revision"`
	ConfigurationState     string        `json:"configuration_state,omitempty"`
	CallVerificationState  string        `json:"call_verification_state,omitempty"`
	CreatedAt              time.Time     `json:"created_at"`
	UpdatedAt              time.Time     `json:"updated_at"`
}

// AdminPricingPageView 是 HTTP 层稳定分页信封。
type AdminPricingPageView struct {
	Items    []AdminPricingView `json:"items"`
	Page     int                `json:"page"`
	PageSize int                `json:"page_size"`
	Total    int64              `json:"total"`
}

type ServingCommandView struct {
	State      string                 `json:"state"`
	Mappings   []ServingMappingResult `json:"mappings"`
	Converging bool                   `json:"converging"`
	Data       AdminPricingView       `json:"data"`
}

type AdminPricingService struct {
	repo     AdminPricingRepository
	verifier UpstreamModelVerifier
	now      func() time.Time
}

func NewAdminPricingService(repo AdminPricingRepository, verifier ...UpstreamModelVerifier) (*AdminPricingService, error) {
	if repo == nil {
		return nil, errors.New("admin pricing repository is required")
	}
	var v UpstreamModelVerifier
	if len(verifier) > 0 {
		v = verifier[0]
	}
	return &AdminPricingService{repo: repo, verifier: v, now: func() time.Time { return time.Now().UTC() }}, nil
}

func (s *AdminPricingService) List(ctx context.Context, query AdminPricingQuery) (AdminPricingPageView, error) {
	query.Search = strings.TrimSpace(query.Search)
	if query.Page <= 0 {
		query.Page = 1
	}
	if query.PageSize <= 0 {
		query.PageSize = defaultAdminPricingPageSize
	}
	if query.PageSize > maxAdminPricingPageSize || len(query.Search) > 100 {
		return AdminPricingPageView{}, ErrValidation
	}
	if query.Status != "" && query.Status != PricingActive && query.Status != PricingDeprecated {
		return AdminPricingPageView{}, ErrValidation
	}
	page, err := s.repo.ListAdminPricing(ctx, query)
	if err != nil {
		return AdminPricingPageView{}, err
	}
	items := make([]AdminPricingView, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, ProjectAdminPricing(item))
	}
	return AdminPricingPageView{Items: items, Page: page.Page, PageSize: page.PageSize, Total: page.Total}, nil
}

func (s *AdminPricingService) Get(ctx context.Context, model string) (AdminPricingView, error) {
	value, err := s.repo.GetAdminPricing(ctx, strings.TrimSpace(model))
	if err != nil {
		return AdminPricingView{}, err
	}
	return ProjectAdminPricing(value), nil
}

func (s *AdminPricingService) Revisions(ctx context.Context, model string, limit int) ([]ModelPricingRevision, error) {
	model = strings.TrimSpace(model)
	if model == "" || len(model) > 100 || limit <= 0 || limit > 100 {
		return nil, ErrValidation
	}
	revisions, err := s.repo.PricingRevisions(ctx, model, limit)
	if err != nil {
		return nil, err
	}
	if revisions == nil {
		revisions = make([]ModelPricingRevision, 0)
	}
	return revisions, nil
}

// New image candidates use a fixed per-image sale price. A variable sales
// policy cannot be published through the image confirmation contract.
func validateImageFixedPricePolicy(pricing ModelPricing) error {
	if pricing.Type == TypeImage && pricing.SalesPolicy != nil {
		return ErrValidation
	}
	return nil
}

func (s *AdminPricingService) Create(ctx context.Context, actor PricingActor, input AdminPricingInput, reason, idempotencyKey string) (AdminPricingView, error) {
	if err := validatePricingWrite(actor, reason, idempotencyKey); err != nil {
		return AdminPricingView{}, err
	}
	pricing, err := parseAdminPricingInput(input)
	if err != nil {
		return AdminPricingView{}, err
	}
	if err := validateImageFixedPricePolicy(pricing); err != nil {
		return AdminPricingView{}, err
	}
	pricing.ID, err = NewID()
	if err != nil {
		return AdminPricingView{}, err
	}
	pricing.V1Status = V1Candidate
	mutation := PricingMutation{
		Create: true, Pricing: pricing, ExpectedRevision: 0, Actor: actor,
		Reason: strings.TrimSpace(reason), IdempotencyKey: strings.TrimSpace(idempotencyKey), At: s.now(),
	}
	mutation.RequestHash, err = hashPricingMutation(mutation)
	if err != nil {
		return AdminPricingView{}, err
	}
	result, err := s.repo.ApplyPricingMutation(ctx, mutation)
	if err != nil {
		return AdminPricingView{}, err
	}
	return ProjectAdminPricing(result), nil
}

// CreateAndEnable 先写入 candidate，再复用正式准入事务完成人工放行。
func (s *AdminPricingService) CreateAndEnable(ctx context.Context, actor PricingActor, input AdminPricingInput, admission ManualAdmissionInput, reason, idempotencyKey string) (AdminPricingView, error) {
	if err := validatePricingWrite(actor, reason, idempotencyKey); err != nil {
		return AdminPricingView{}, err
	}
	pricing, err := parseAdminPricingInput(input)
	if err != nil {
		return AdminPricingView{}, err
	}
	if err := validateImageFixedPricePolicy(pricing); err != nil {
		return AdminPricingView{}, err
	}
	pricing.ID, err = NewID()
	if err != nil {
		return AdminPricingView{}, err
	}
	pricing.V1Status = V1Candidate
	manualRepo, ok := s.repo.(ManualAdmissionRepository)
	if !ok {
		return AdminPricingView{}, errors.New("manual admission repository is unavailable")
	}
	if s.verifier == nil {
		return AdminPricingView{}, ErrPublicationUnavailable
	}
	validateModel := s.verifier.VerifyUpstreamModel
	if ((pricing.Type == TypeText && pricing.Unit == PerToken) || (pricing.Type == TypeImage && pricing.Unit == PerImage)) && strings.TrimSpace(admission.APIFormat) == "openai" {
		if _, err := BuildExecutionPricing(pricing, 1); err != nil {
			return AdminPricingView{}, err
		}
		validator, ok := s.verifier.(UpstreamModelConfigurationValidator)
		if !ok {
			return AdminPricingView{}, ErrPublicationUnavailable
		}
		validateModel = validator.ValidateUpstreamModelConfiguration
	}
	costRatio, err := ParseRatio(strings.TrimSpace(admission.CostRatio))
	if err != nil || costRatio <= 0 || strings.TrimSpace(admission.ChannelID) == "" || strings.TrimSpace(admission.UpstreamModel) == "" {
		return AdminPricingView{}, ErrValidation
	}
	channelName, err := validateModel(ctx, strings.TrimSpace(admission.ChannelID), strings.TrimSpace(admission.UpstreamModel))
	if err != nil {
		return AdminPricingView{}, err
	}
	evidence := admission.VerificationEvidence
	if len(evidence) == 0 {
		evidence = json.RawMessage("{}")
	}
	var configurationEvidence map[string]json.RawMessage
	if json.Unmarshal(evidence, &configurationEvidence) != nil || configurationEvidence == nil {
		return AdminPricingView{}, ErrValidation
	}
	configurationEvidence["configuration_validated"] = json.RawMessage(`true`)
	configurationEvidence["upstream_call_verified"] = json.RawMessage(`false`)
	evidence, err = json.Marshal(configurationEvidence)
	if err != nil {
		return AdminPricingView{}, ErrValidation
	}
	if admission.Weight == 0 {
		admission.Weight = 1
	}
	command := AdmissionEnableCommand{
		RequireConsistentRouting: admission.RequireConsistentRouting,
		Pricing:                  func() ModelPricing { enabled := pricing; enabled.V1Status = V1Enabled; return enabled }(),
		Capabilities:             ModelCapabilities{Model: pricing.Model, SupportsVision: admission.SupportsVision, SupportsFunctionCalling: admission.SupportsFunctionCalling, SupportsJSONMode: admission.SupportsJSONMode, SupportsThinking: admission.SupportsThinking, SupportsStreaming: admission.SupportsStreaming, MaxContext: admission.MaxContext, APIFormat: strings.TrimSpace(admission.APIFormat)},
		Mapping:                  ChannelMapping{ChannelID: strings.TrimSpace(admission.ChannelID), Model: pricing.Model, ChannelName: channelName, NewAPIChannelID: admission.NewAPIChannelID, UpstreamModel: strings.TrimSpace(admission.UpstreamModel), Priority: admission.Priority, Weight: admission.Weight, CostRatio: costRatio, Status: MappingActive, VerificationEvidence: evidence},
		OperatorID:               actor.UserID,
	}
	if err := command.Capabilities.Validate(); err != nil {
		return AdminPricingView{}, err
	}
	declared := command.Mapping.DeclaresImageCapabilities()
	if declared && (pricing.Type != TypeImage || pricing.Unit != PerImage || costRatio != FullPrice ||
		!command.Mapping.HasPlannedImageContract() || command.Mapping.HasImageAdapterAttestation()) {
		return AdminPricingView{}, ErrValidation
	}
	var contractErr error
	var manualContract *FixedImageContract
	if pricing.Type == TypeImage {
		_, contractErr = ParseFixedImageContract(evidence)
		if contract, err := decodeFixedImageContract(evidence); err == nil && (contract.State == "confirmed" || contract.State == "planned") {
			manualContract = &contract
		}
		if declared && (contractErr != nil || !command.Mapping.ImageProtocolRunnable()) {
			command.Mapping.Status = MappingDisabled
		}
	}
	if err := command.Mapping.Validate(); err != nil {
		return AdminPricingView{}, err
	}
	mutation := PricingMutation{Create: true, Pricing: pricing, ExpectedRevision: 0, Actor: actor, Reason: strings.TrimSpace(reason), IdempotencyKey: strings.TrimSpace(idempotencyKey), At: s.now()}
	mutation.ManualImageContract = manualContract
	if command.Mapping.Status == MappingDisabled {
		mutation.ImageCandidateMapping = &command.Mapping
	}
	mutation.RequestHash, err = hashPricingMutation(mutation)
	if err != nil {
		return AdminPricingView{}, err
	}
	admission.ChannelID, admission.UpstreamModel, admission.APIFormat = command.Mapping.ChannelID, command.Mapping.UpstreamModel, command.Capabilities.APIFormat
	admission.VerificationEvidence = evidence
	request, err := json.Marshal(struct {
		PricingHash string               `json:"pricing_hash"`
		Admission   ManualAdmissionInput `json:"admission"`
	}{mutation.RequestHash, admission})
	if err != nil {
		return AdminPricingView{}, err
	}
	sum := sha256.Sum256(request)
	mutation.RequestHash = hex.EncodeToString(sum[:])
	if _, err = s.repo.ApplyPricingMutation(ctx, mutation); err != nil {
		return AdminPricingView{}, err
	}
	if pricing.Type == TypeImage && (contractErr != nil || mutation.ImageCandidateMapping != nil) {
		current, e := s.repo.GetAdminPricing(ctx, pricing.Model)
		if e != nil {
			return AdminPricingView{}, e
		}
		return ProjectAdminPricing(current), nil
	}
	// 重放同一幂等请求时，准入可能已在上一次调用完成，直接返回 enabled 结果。
	if current, getErr := s.repo.GetAdminPricing(ctx, pricing.Model); getErr == nil && current.Pricing.V1Status == V1Enabled {
		return projectConfiguredPricing(current), nil
	}
	if manualContract != nil && manualContract.ValidateWriteSources() != nil {
		return AdminPricingView{}, ErrValidation
	}
	if err := manualRepo.EnableCandidate(ctx, command); err != nil {
		return AdminPricingView{}, err
	}
	current, err := s.repo.GetAdminPricing(ctx, pricing.Model)
	if err != nil {
		return AdminPricingView{}, err
	}
	return projectConfiguredPricing(current), nil
}

func projectConfiguredPricing(value VersionedModelPricing) AdminPricingView {
	view := ProjectAdminPricing(value)
	if view.ConfigurationState == "" {
		view.ConfigurationState = "configured_pending_sync"
	}
	view.CallVerificationState = "not_run"
	return view
}

func (s *AdminPricingService) Update(ctx context.Context, actor PricingActor, model string, expectedRevision uint64, input AdminPricingInput, reason, idempotencyKey string) (AdminPricingView, error) {
	if err := validatePricingWrite(actor, reason, idempotencyKey); err != nil {
		return AdminPricingView{}, err
	}
	if expectedRevision == 0 {
		return AdminPricingView{}, ErrValidation
	}
	current, err := s.repo.GetAdminPricing(ctx, strings.TrimSpace(model))
	if err != nil {
		return AdminPricingView{}, err
	}
	input.Model = current.Pricing.Model
	pricing, err := parseAdminPricingInput(input)
	if err != nil {
		return AdminPricingView{}, err
	}
	// Images support only a fixed price per generated image, including updates.
	if err := validateImageFixedPricePolicy(pricing); err != nil {
		return AdminPricingView{}, err
	}
	pricing.ID = current.Pricing.ID
	pricing.V1Status = current.Pricing.V1Status
	pricing.CreatedAt = current.Pricing.CreatedAt
	if current.Pricing.V1Status == V1Enabled && pricing.Type == TypeText && pricing.Unit == PerToken {
		if _, err := BuildExecutionPricing(pricing, expectedRevision+1); err != nil {
			return AdminPricingView{}, err
		}
	}
	mutation := PricingMutation{
		Pricing: pricing, ExpectedRevision: expectedRevision, Actor: actor,
		Reason: strings.TrimSpace(reason), IdempotencyKey: strings.TrimSpace(idempotencyKey), At: s.now(),
	}
	mutation.RequestHash, err = hashPricingMutation(mutation)
	if err != nil {
		return AdminPricingView{}, err
	}
	if replay, ok := s.repo.(PriceSwitchReplayRepository); ok {
		result, found, replayErr := replay.ReplayPriceSwitch(ctx, mutation)
		if found {
			return ProjectAdminPricing(result), replayErr
		}
	}
	var result VersionedModelPricing
	if switcher, ok := s.repo.(PriceSwitchRepository); ok && current.Pricing.V1Status == V1Enabled && SalesPricingChanged(current.Pricing, pricing) {
		result, err = switcher.StartPriceSwitch(ctx, mutation)
	} else {
		result, err = s.repo.ApplyPricingMutation(ctx, mutation)
	}
	if err != nil {
		var convergence *ServingConvergenceError
		if errors.As(err, &convergence) {
			return projectConfiguredPricing(result), err
		}
		return AdminPricingView{}, err
	}
	view := ProjectAdminPricing(result)
	if result.ServingResult != nil {
		view.ConfigurationState, view.CallVerificationState = "configured", "not_run"
	}
	return view, nil
}

func (s *AdminPricingService) SetServing(ctx context.Context, actor PricingActor, model string, expectedRevision uint64, serving bool, reason, idempotencyKey string) (ServingCommandView, error) {
	if err := validatePricingWrite(actor, reason, idempotencyKey); err != nil {
		return ServingCommandView{}, err
	}
	if expectedRevision == 0 {
		return ServingCommandView{}, ErrValidation
	}
	model = strings.TrimSpace(model)
	mutation := PricingMutation{Pricing: ModelPricing{Model: model}, ExpectedRevision: expectedRevision, Actor: actor, Reason: strings.TrimSpace(reason), IdempotencyKey: strings.TrimSpace(idempotencyKey), At: s.now(), Serving: &serving}
	requestHash, err := hashPricingMutation(mutation)
	if err != nil {
		return ServingCommandView{}, err
	}
	mutation.RequestHash = requestHash
	replayed, found, replayErr := s.repo.ReplayServingMutation(ctx, actor.UserID, serving, mutation.IdempotencyKey, mutation.RequestHash)
	if found {
		return projectServingResult(replayed, replayErr)
	}
	current, err := s.repo.GetAdminPricing(ctx, model)
	if err != nil {
		return ServingCommandView{}, err
	}
	if serving {
		mappingRepo, ok := s.repo.(ChannelMappingRepository)
		if !ok || s.verifier == nil {
			return ServingCommandView{}, ErrPublicationUnavailable
		}
		validateModel := s.verifier.VerifyUpstreamModel
		if current.Pricing.Type == TypeText && current.Pricing.Unit == PerToken {
			if capabilityRepo, ok := s.repo.(CapabilitiesRepository); ok {
				capabilities, err := capabilityRepo.GetCapabilitiesByModel(ctx, model)
				if err != nil && !errors.Is(err, ErrNotFound) {
					return ServingCommandView{}, err
				}
				if err == nil && capabilities.APIFormat == "openai" {
					validator, ok := s.verifier.(UpstreamModelConfigurationValidator)
					if !ok {
						return ServingCommandView{}, ErrPublicationUnavailable
					}
					validateModel = validator.ValidateUpstreamModelConfiguration
				}
			}
		}
		mappings, err := mappingRepo.ListMappingsByModel(ctx, model)
		if err != nil {
			return ServingCommandView{}, err
		}
		hasMapping := false
		for _, mapping := range mappings {
			if mapping.ImageConfigurationOnly() {
				continue
			}
			if current.Pricing.Type == TypeImage && !mapping.ImageProtocolRunnable() {
				return ServingCommandView{}, ErrPublicationUnavailable
			}
			check := validateModel
			if current.Pricing.Type == TypeImage && mapping.HasImageAdapterAttestation() {
				validator, ok := s.verifier.(UpstreamModelConfigurationValidator)
				if !ok {
					return ServingCommandView{}, ErrPublicationUnavailable
				}
				check = validator.ValidateUpstreamModelConfiguration
			}
			if _, err := check(ctx, mapping.ChannelID, mapping.UpstreamModel); err != nil {
				return ServingCommandView{}, err
			}
			hasMapping = true
		}
		if !hasMapping {
			return ServingCommandView{}, ErrPublicationUnavailable
		}
	}
	mutation.Pricing = current.Pricing
	result, err := s.repo.ApplyPricingMutation(ctx, mutation)
	return projectServingResult(result, err)
}

func (s *AdminPricingService) RetryServing(ctx context.Context, actor PricingActor, model string, serving bool, originalIdempotencyKey, reason string) (ServingCommandView, error) {
	if err := validatePricingWrite(actor, reason, originalIdempotencyKey); err != nil {
		return ServingCommandView{}, err
	}
	repo, ok := s.repo.(ServingRetryRepository)
	if !ok {
		return ServingCommandView{}, ErrPublicationUnavailable
	}
	result, err := repo.RetryServingMirror(ctx, actor.UserID, strings.TrimSpace(model), serving, strings.TrimSpace(originalIdempotencyKey))
	return projectServingResult(result, err)
}

func projectServingResult(result VersionedModelPricing, err error) (ServingCommandView, error) {
	view := projectServingCommand(result)
	if err != nil {
		var convergence *ServingConvergenceError
		if errors.As(err, &convergence) {
			return view, err
		}
		return ServingCommandView{}, err
	}
	return view, nil
}

func projectServingCommand(result VersionedModelPricing) ServingCommandView {
	view := ServingCommandView{State: "applied", Mappings: make([]ServingMappingResult, 0), Data: ProjectAdminPricing(result)}
	if result.ServingResult != nil {
		view.State = result.ServingResult.State
		view.Mappings = result.ServingResult.Mappings
		view.Converging = result.ServingResult.Converging
	}
	return view
}

func validatePricingWrite(actor PricingActor, reason, idempotencyKey string) error {
	if actor.UserID == "" || actor.Role != "admin" || actor.Assurance != "step_up" {
		return ErrAdminPricingForbidden
	}
	reason = strings.TrimSpace(reason)
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if len(reason) < 3 || len(reason) > 500 || len(idempotencyKey) < 16 || len(idempotencyKey) > 128 {
		return ErrValidation
	}
	return nil
}

func parseAdminPricingInput(input AdminPricingInput) (ModelPricing, error) {
	value := ModelPricing{
		Model: strings.TrimSpace(input.Model), DisplayName: strings.TrimSpace(input.DisplayName), Provider: strings.TrimSpace(input.Provider),
		Type: input.Type, Unit: input.Unit, V1Status: V1Candidate, Status: input.Status,
	}
	if input.SalesPolicy != nil {
		policy := *input.SalesPolicy
		if policy.Timezone == "" {
			policy.Timezone = "Asia/Shanghai"
		}
		value.SalesPolicy = &policy
	}
	var err error
	if value.InputPrice, err = parseOptionalPrice(input.InputPrice); err != nil {
		return ModelPricing{}, err
	}
	if value.OutputPrice, err = parseOptionalPrice(input.OutputPrice); err != nil {
		return ModelPricing{}, err
	}
	if value.UnitPrice, err = parseOptionalPrice(input.UnitPrice); err != nil {
		return ModelPricing{}, err
	}
	if value.CostInputPrice, err = parseOptionalPrice(input.CostInputPrice); err != nil {
		return ModelPricing{}, err
	}
	if value.CostOutputPrice, err = parseOptionalPrice(input.CostOutputPrice); err != nil {
		return ModelPricing{}, err
	}
	if value.CostUnitPrice, err = parseOptionalPrice(input.CostUnitPrice); err != nil {
		return ModelPricing{}, err
	}
	cache := strings.TrimSpace(input.CacheHitRatio)
	if cache == "" {
		cache = FullPrice.String()
	}
	if value.CacheHitRatio, err = ParseRatio(cache); err != nil {
		return ModelPricing{}, err
	}
	if input.CostCacheHitRatio != nil && strings.TrimSpace(*input.CostCacheHitRatio) != "" {
		parsed, parseErr := ParseRatio(strings.TrimSpace(*input.CostCacheHitRatio))
		if parseErr != nil {
			return ModelPricing{}, parseErr
		}
		value.CostCacheHitRatio = &parsed
	}
	if value.Status == "" {
		value.Status = PricingActive
	}
	if err := value.Validate(); err != nil {
		return ModelPricing{}, err
	}
	return value, nil
}

func parseOptionalPrice(raw *string) (*Price, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	value, err := ParsePrice(strings.TrimSpace(*raw), MaxUnitPrice)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func hashPricingMutation(mutation PricingMutation) (string, error) {
	// 幂等哈希只覆盖客户端可控的业务输入，排除随机 ID 与服务器时间。
	pricing := mutation.Pricing
	pricing.ID = ""
	pricing.CreatedAt = time.Time{}
	pricing.UpdatedAt = time.Time{}
	pricing.V1Status = ""
	pricing.Serving = false
	if mutation.Serving != nil {
		// serving 命令的客户端输入只有 model/revision/reason/serving；
		// 当前价格快照是服务端派生状态，不能参与幂等哈希。
		pricing = ModelPricing{Model: pricing.Model}
	}
	payload := struct {
		Create           bool         `json:"create"`
		Pricing          ModelPricing `json:"pricing"`
		ExpectedRevision uint64       `json:"expected_revision"`
		Reason           string       `json:"reason"`
		Serving          *bool        `json:"serving,omitempty"`
	}{mutation.Create, pricing, mutation.ExpectedRevision, mutation.Reason, mutation.Serving}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal pricing mutation: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func ProjectAdminPricing(value VersionedModelPricing) AdminPricingView {
	p := value.Pricing
	return AdminPricingView{
		ConfigurationState: value.PriceSwitchState, EffectiveRevision: value.EffectiveRevision, PriceSwitchOperationID: value.PriceSwitchOperationID,
		SalesPolicy: p.SalesPolicy,
		ID:          p.ID, Model: p.Model, DisplayName: p.DisplayName, Provider: p.Provider, Type: p.Type, Unit: p.Unit,
		InputPrice: priceString(p.InputPrice), OutputPrice: priceString(p.OutputPrice), UnitPrice: priceString(p.UnitPrice),
		CacheHitRatio: p.CacheHitRatio.String(), CostInputPrice: priceString(p.CostInputPrice), CostOutputPrice: priceString(p.CostOutputPrice),
		CostUnitPrice: priceString(p.CostUnitPrice), CostCacheHitRatio: ratioString(p.CostCacheHitRatio),
		InputMargin: marginString(p.InputPrice, p.CostInputPrice), OutputMargin: marginString(p.OutputPrice, p.CostOutputPrice), UnitMargin: marginString(p.UnitPrice, p.CostUnitPrice),
		V1Status: p.V1Status, Status: p.Status, Serving: p.Serving, Revision: value.Revision, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

func priceString(value *Price) *string {
	if value == nil {
		return nil
	}
	text := value.String()
	return &text
}
func ratioString(value *Ratio) *string {
	if value == nil {
		return nil
	}
	text := value.String()
	return &text
}
func marginString(selling, cost *Price) *string {
	if selling == nil || cost == nil {
		return nil
	}
	value := Price(int64(*selling) - int64(*cost)).String()
	return &value
}
