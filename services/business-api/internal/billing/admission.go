package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const AdmissionSchemaV1 = "unaapi.model-admission.v1"

var publicModelAliasPattern = regexp.MustCompile(`^[a-z0-9]+(?:[._-][a-z0-9]+)*$`)

type AdmissionDocument struct {
	Schema          string           `yaml:"schema"`
	Version         int              `yaml:"version"`
	VerifiedAt      *string          `yaml:"verified_at"`
	VerifiedBy      *string          `yaml:"verified_by"`
	AccountSnapshot *string          `yaml:"account_snapshot"`
	Models          []AdmissionModel `yaml:"models"`
}

type AdmissionModel struct {
	Model        string                `yaml:"model"`
	DisplayName  string                `yaml:"display_name"`
	Provider     string                `yaml:"provider"`
	Type         PricingType           `yaml:"type"`
	PricingUnit  PricingUnit           `yaml:"pricing_unit"`
	V1Status     V1Status              `yaml:"v1_status"`
	Evidence     AdmissionEvidence     `yaml:"evidence"`
	Channel      AdmissionChannel      `yaml:"channel"`
	Pricing      AdmissionPricing      `yaml:"pricing"`
	Capabilities AdmissionCapabilities `yaml:"capabilities"`
}

type AdmissionEvidence struct {
	AccountVisible    *string `yaml:"account_visible" json:"account_visible,omitempty"`
	ChannelConfigured *string `yaml:"channel_configured" json:"channel_configured,omitempty"`
	RequestSucceeded  *string `yaml:"request_succeeded" json:"request_succeeded,omitempty"`
	LogBillable       *string `yaml:"log_billable" json:"log_billable,omitempty"`
	Capabilities      *string `yaml:"capabilities" json:"capabilities,omitempty"`
	Pricing           *string `yaml:"pricing" json:"pricing,omitempty"`
	FailureReason     *string `yaml:"failure_reason" json:"failure_reason,omitempty"`
}

type AdmissionChannel struct {
	ChannelName    string  `yaml:"channel_name"`
	UpstreamModel  *string `yaml:"upstream_model"`
	NewAPIChannelID *uint64 `yaml:"newapi_channel_id"`
	Priority       int64   `yaml:"priority"`
	Weight         int64   `yaml:"weight"`
	CostRatio      string  `yaml:"cost_ratio"`
}

type AdmissionPricing struct {
	InputPrice        *string `yaml:"input_price"`
	OutputPrice       *string `yaml:"output_price"`
	UnitPrice         *string `yaml:"unit_price"`
	CostInputPrice    *string `yaml:"cost_input_price"`
	CostOutputPrice   *string `yaml:"cost_output_price"`
	CostUnitPrice     *string `yaml:"cost_unit_price"`
	CacheHitRatio     string  `yaml:"cache_hit_ratio"`
	CostCacheHitRatio *string `yaml:"cost_cache_hit_ratio"`
}

type AdmissionCapabilities struct {
	SupportsVision          *bool   `yaml:"supports_vision"`
	SupportsFunctionCalling *bool   `yaml:"supports_function_calling"`
	SupportsJSONMode        *bool   `yaml:"supports_json_mode"`
	SupportsThinking        *bool   `yaml:"supports_thinking"`
	SupportsStreaming       *bool   `yaml:"supports_streaming"`
	MaxContext              *int64  `yaml:"max_context"`
	APIFormat               *string `yaml:"api_format"`
}

func LoadAdmissionDocument(path string) (AdmissionDocument, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return AdmissionDocument{}, fmt.Errorf("读取模型准入清单: %w", err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	var document AdmissionDocument
	if err := decoder.Decode(&document); err != nil {
		return AdmissionDocument{}, fmt.Errorf("解析模型准入清单: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return AdmissionDocument{}, fmt.Errorf("%w: 清单只能包含一个 YAML 文档", ErrValidation)
		}
		return AdmissionDocument{}, fmt.Errorf("解析模型准入清单尾部: %w", err)
	}
	if err := document.Validate(); err != nil {
		return AdmissionDocument{}, err
	}
	return document, nil
}

func (d AdmissionDocument) Validate() error {
	if d.Schema != AdmissionSchemaV1 {
		return fmt.Errorf("%w: 未知准入 schema %q", ErrValidation, d.Schema)
	}
	if d.Version < 0 || len(d.Models) == 0 {
		return fmt.Errorf("%w: version 必须非负且 models 不能为空", ErrValidation)
	}
	seen := make(map[string]struct{}, len(d.Models))
	for index, model := range d.Models {
		if err := model.ValidateCandidateShape(); err != nil {
			return fmt.Errorf("模型清单第 %d 项无效: %w", index+1, err)
		}
		if _, exists := seen[model.Model]; exists {
			return fmt.Errorf("%w: 重复模型 %q", ErrValidation, model.Model)
		}
		seen[model.Model] = struct{}{}
	}
	return nil
}

func (m AdmissionModel) ValidateCandidateShape() error {
	if strings.TrimSpace(m.Model) == "" || strings.TrimSpace(m.DisplayName) == "" || strings.TrimSpace(m.Provider) == "" {
		return fmt.Errorf("%w: model、display_name、provider 不能为空", ErrValidation)
	}
	if len(m.Model) > 100 || len(m.DisplayName) > 100 || len(m.Provider) > 50 {
		return fmt.Errorf("%w: 模型基础字段超过数据库长度", ErrValidation)
	}
	if !publicModelAliasPattern.MatchString(m.Model) {
		return fmt.Errorf("%w: model 必须是安全的单段公共别名", ErrValidation)
	}
	switch m.Type {
	case TypeText, TypeImage, TypeVideo, TypeEmbedding, TypeAudio, TypeRerank, TypeModeration:
	default:
		return fmt.Errorf("%w: 未知 type %q", ErrValidation, m.Type)
	}
	switch m.PricingUnit {
	case PerToken, PerImage, PerSecond, PerRequest:
	default:
		return fmt.Errorf("%w: 未知 pricing_unit %q", ErrValidation, m.PricingUnit)
	}
	switch m.V1Status {
	case V1Candidate, V1Enabled, V1Unsupported, V1BlockedByPoC:
	default:
		return fmt.Errorf("%w: 未知 v1_status %q", ErrValidation, m.V1Status)
	}
	if strings.TrimSpace(m.Channel.ChannelName) == "" || len(m.Channel.ChannelName) > 100 {
		return fmt.Errorf("%w: channel_name 不能为空且不能超过 100 字符", ErrValidation)
	}
	if m.Channel.Priority < 0 || m.Channel.Weight < 1 {
		return fmt.Errorf("%w: priority 必须 >= 0，weight 必须 >= 1", ErrValidation)
	}
	costRatio, err := ParseRatio(defaultString(m.Channel.CostRatio, "1.0000"))
	if err != nil || costRatio <= 0 {
		return fmt.Errorf("%w: cost_ratio 必须位于 (0,99.9999]", ErrValidation)
	}
	cacheRatio, err := ParseRatio(defaultString(m.Pricing.CacheHitRatio, "1.0000"))
	if err != nil || cacheRatio > FullPrice {
		return fmt.Errorf("%w: cache_hit_ratio 必须位于 [0,1]", ErrValidation)
	}
	if m.Pricing.CostCacheHitRatio != nil {
		costCacheRatio, err := ParseRatio(*m.Pricing.CostCacheHitRatio)
		if err != nil || costCacheRatio > FullPrice {
			return fmt.Errorf("%w: cost_cache_hit_ratio 必须位于 [0,1]", ErrValidation)
		}
	}
	for name, value := range map[string]*string{
		"input_price": m.Pricing.InputPrice, "output_price": m.Pricing.OutputPrice,
		"unit_price": m.Pricing.UnitPrice, "cost_input_price": m.Pricing.CostInputPrice,
		"cost_output_price": m.Pricing.CostOutputPrice, "cost_unit_price": m.Pricing.CostUnitPrice,
	} {
		if value != nil {
			if _, err := ParsePrice(*value, MaxUnitPrice); err != nil {
				return fmt.Errorf("%s 无效: %w", name, err)
			}
		}
	}
	if m.Capabilities.MaxContext != nil && (*m.Capabilities.MaxContext <= 0 || *m.Capabilities.MaxContext > int64(^uint32(0))) {
		return fmt.Errorf("%w: 已填写的 max_context 必须大于 0 且不超出范围", ErrValidation)
	}
	if m.Capabilities.APIFormat != nil && *m.Capabilities.APIFormat != "openai" && *m.Capabilities.APIFormat != "custom" {
		return fmt.Errorf("%w: api_format 无效", ErrValidation)
	}
	return nil
}

func (m AdmissionModel) ValidateReadyForEnable(repoRoot string) error {
	if m.V1Status != V1Candidate {
		return fmt.Errorf("%w: 只有 candidate 可以启用", ErrStateTransition)
	}
	paths := []struct {
		category string
		value    *string
	}{
		{"account", m.Evidence.AccountVisible},
		{"channels", m.Evidence.ChannelConfigured},
		{"requests", m.Evidence.RequestSucceeded},
		{"logs", m.Evidence.LogBillable},
		{"pricing", m.Evidence.Pricing},
		{"capabilities", m.Evidence.Capabilities},
	}
	seen := make([]os.FileInfo, 0, len(paths))
	for _, item := range paths {
		path, err := validateAdmissionEvidencePath(repoRoot, m.Model, item.category, item.value)
		if err != nil {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("%w: 读取 %s 证据失败", ErrValidation, item.category)
		}
		for _, previous := range seen {
			if os.SameFile(previous, info) {
				return fmt.Errorf("%w: 六类证据必须使用不同文件", ErrValidation)
			}
		}
		seen = append(seen, info)
	}
	if m.Channel.UpstreamModel == nil || strings.TrimSpace(*m.Channel.UpstreamModel) == "" {
		return fmt.Errorf("%w: 缺少真实上游模型名", ErrValidation)
	}
	if err := m.validateCompletePricing(); err != nil {
		return err
	}
	if err := m.validateCompleteCapabilities(); err != nil {
		return err
	}
	return nil
}

func validateAdmissionEvidencePath(repoRoot, model, category string, raw *string) (string, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return "", fmt.Errorf("%w: 缺少 %s 证据", ErrValidation, category)
	}
	resolvedRoot, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return "", fmt.Errorf("%w: 仓库根目录不可解析", ErrValidation)
	}
	allowed := filepath.Join(repoRoot, "docs", "aegis", "work", "2026-07-18-model-admission", "cmcc", "evidence", model, category)
	resolvedAllowed, err := filepath.EvalSymlinks(allowed)
	if err != nil {
		return "", fmt.Errorf("%w: %s 证据目录不存在", ErrValidation, category)
	}
	allowedRelative, err := filepath.Rel(resolvedRoot, resolvedAllowed)
	if err != nil || allowedRelative == "." || strings.HasPrefix(allowedRelative, ".."+string(os.PathSeparator)) || allowedRelative == ".." || filepath.IsAbs(allowedRelative) {
		return "", fmt.Errorf("%w: %s 证据目录不得通过符号链接逃逸仓库", ErrValidation, category)
	}
	rawPath := filepath.FromSlash(strings.TrimSpace(*raw))
	if filepath.IsAbs(rawPath) || filepath.VolumeName(rawPath) != "" {
		return "", fmt.Errorf("%w: %s 证据必须使用仓库相对路径", ErrValidation, category)
	}
	candidate := filepath.Join(repoRoot, rawPath)
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("%w: %s 证据文件不存在", ErrValidation, category)
	}
	info, err := os.Stat(resolved)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("%w: %s 证据必须是文件", ErrValidation, category)
	}
	relative, err := filepath.Rel(resolvedAllowed, resolved)
	if err != nil || relative == "." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) || relative == ".." || filepath.IsAbs(relative) {
		return "", fmt.Errorf("%w: %s 证据必须位于模型对应分类目录", ErrValidation, category)
	}
	return filepath.Clean(resolved), nil
}

func (m AdmissionModel) validateCompletePricing() error {
	require := func(name string, value *string) error {
		if value == nil || strings.TrimSpace(*value) == "" {
			return fmt.Errorf("%w: 缺少 %s", ErrValidation, name)
		}
		if _, err := ParsePrice(*value, MaxUnitPrice); err != nil {
			return fmt.Errorf("%s 无效: %w", name, err)
		}
		return nil
	}
	switch m.PricingUnit {
	case PerToken:
		for _, item := range []struct {
			name  string
			value *string
		}{{"input_price", m.Pricing.InputPrice}, {"output_price", m.Pricing.OutputPrice}, {"cost_input_price", m.Pricing.CostInputPrice}, {"cost_output_price", m.Pricing.CostOutputPrice}} {
			if err := require(item.name, item.value); err != nil {
				return err
			}
		}
	default:
		if err := require("unit_price", m.Pricing.UnitPrice); err != nil {
			return err
		}
		if err := require("cost_unit_price", m.Pricing.CostUnitPrice); err != nil {
			return err
		}
	}
	return nil
}

func (m AdmissionModel) validateCompleteCapabilities() error {
	if m.Capabilities.SupportsVision == nil || m.Capabilities.SupportsFunctionCalling == nil ||
		m.Capabilities.SupportsJSONMode == nil || m.Capabilities.SupportsThinking == nil ||
		m.Capabilities.SupportsStreaming == nil || m.Capabilities.MaxContext == nil ||
		m.Capabilities.APIFormat == nil {
		return fmt.Errorf("%w: capabilities 必须逐项完成验证，不能用默认 false 代替未知", ErrValidation)
	}
	if *m.Capabilities.MaxContext <= 0 {
		return fmt.Errorf("%w: max_context 必须大于 0", ErrValidation)
	}
	if *m.Capabilities.APIFormat != "openai" && *m.Capabilities.APIFormat != "custom" {
		return fmt.Errorf("%w: api_format 无效", ErrValidation)
	}
	return nil
}

type AdmissionEnableCommand struct {
	RequireConsistentRouting bool `json:"require_consistent_routing,omitempty"`
	Pricing                  ModelPricing
	Capabilities             ModelCapabilities
	Mapping                  ChannelMapping
	OperatorID               string
}

type AdmissionRepository interface {
	ImportCandidatePricing(context.Context, []ModelPricing) error
	EnableCandidate(context.Context, AdmissionEnableCommand) error
}

type AdmissionService struct {
	repository AdmissionRepository
	repoRoot   string
}

func NewAdmissionService(repository AdmissionRepository, repoRoot string) (*AdmissionService, error) {
	if repository == nil || strings.TrimSpace(repoRoot) == "" {
		return nil, fmt.Errorf("%w: 准入 repository 和仓库根目录不能为空", ErrValidation)
	}
	return &AdmissionService{repository: repository, repoRoot: filepath.Clean(repoRoot)}, nil
}

func (s *AdmissionService) ImportCandidates(ctx context.Context, document AdmissionDocument) error {
	pricing := make([]ModelPricing, 0, len(document.Models))
	for _, model := range document.Models {
		if model.V1Status != V1Candidate {
			return fmt.Errorf("%w: import-candidates 只接受 candidate，模型 %s 状态为 %s", ErrStateTransition, model.Model, model.V1Status)
		}
		item, err := model.toPricing(V1Candidate)
		if err != nil {
			return fmt.Errorf("candidate %s 无效: %w", model.Model, err)
		}
		pricing = append(pricing, item)
	}
	return s.repository.ImportCandidatePricing(ctx, pricing)
}

func (s *AdmissionService) Enable(ctx context.Context, document AdmissionDocument, alias, operatorID string) error {
	model, err := findAdmissionModel(document, alias)
	if err != nil {
		return err
	}
	if strings.TrimSpace(operatorID) == "" || len(strings.TrimSpace(operatorID)) > 32 {
		return fmt.Errorf("%w: operator 必须是有效用户 ID", ErrValidation)
	}
	if err := model.ValidateReadyForEnable(s.repoRoot); err != nil {
		return err
	}
	pricing, err := model.toPricing(V1Enabled)
	if err != nil {
		return err
	}
	capabilities, err := model.toCapabilities()
	if err != nil {
		return err
	}
	mapping, err := model.toMapping()
	if err != nil {
		return err
	}
	mapping.Status = MappingActive
	return s.repository.EnableCandidate(ctx, AdmissionEnableCommand{
		Pricing: pricing, Capabilities: capabilities, Mapping: mapping, OperatorID: strings.TrimSpace(operatorID),
	})
}

func (m AdmissionModel) toPricing(status V1Status) (ModelPricing, error) {
	parse := func(value *string) (*Price, error) {
		if value == nil {
			return nil, nil
		}
		price, err := ParsePrice(*value, MaxUnitPrice)
		if err != nil {
			return nil, err
		}
		return &price, nil
	}
	input, err := parse(m.Pricing.InputPrice)
	if err != nil { return ModelPricing{}, err }
	output, err := parse(m.Pricing.OutputPrice)
	if err != nil { return ModelPricing{}, err }
	unit, err := parse(m.Pricing.UnitPrice)
	if err != nil { return ModelPricing{}, err }
	costInput, err := parse(m.Pricing.CostInputPrice)
	if err != nil { return ModelPricing{}, err }
	costOutput, err := parse(m.Pricing.CostOutputPrice)
	if err != nil { return ModelPricing{}, err }
	costUnit, err := parse(m.Pricing.CostUnitPrice)
	if err != nil { return ModelPricing{}, err }
	cacheRatio, err := ParseRatio(defaultString(m.Pricing.CacheHitRatio, "1.0000"))
	if err != nil { return ModelPricing{}, err }
	var costCacheRatio *Ratio
	if m.Pricing.CostCacheHitRatio != nil {
		value, err := ParseRatio(*m.Pricing.CostCacheHitRatio)
		if err != nil { return ModelPricing{}, err }
		costCacheRatio = &value
	}
	value := ModelPricing{
		Model: m.Model, DisplayName: m.DisplayName, Provider: m.Provider, Type: m.Type, Unit: m.PricingUnit,
		InputPrice: input, OutputPrice: output, UnitPrice: unit, CacheHitRatio: cacheRatio,
		CostInputPrice: costInput, CostOutputPrice: costOutput, CostUnitPrice: costUnit, CostCacheHitRatio: costCacheRatio,
		V1Status: status, Status: PricingActive,
	}
	if err := value.Validate(); err != nil { return ModelPricing{}, err }
	return value, nil
}

func (m AdmissionModel) toCapabilities() (ModelCapabilities, error) {
	if err := m.validateCompleteCapabilities(); err != nil {
		return ModelCapabilities{}, err
	}
	value := ModelCapabilities{
		Model: m.Model, SupportsVision: *m.Capabilities.SupportsVision,
		SupportsFunctionCalling: *m.Capabilities.SupportsFunctionCalling,
		SupportsJSONMode: *m.Capabilities.SupportsJSONMode, SupportsThinking: *m.Capabilities.SupportsThinking,
		SupportsStreaming: *m.Capabilities.SupportsStreaming, MaxContext: *m.Capabilities.MaxContext,
		APIFormat: *m.Capabilities.APIFormat,
	}
	return value, value.Validate()
}

func (m AdmissionModel) toMapping() (ChannelMapping, error) {
	if m.Channel.UpstreamModel == nil {
		return ChannelMapping{}, fmt.Errorf("%w: upstream_model 缺失", ErrValidation)
	}
	costRatio, err := ParseRatio(defaultString(m.Channel.CostRatio, "1.0000"))
	if err != nil {
		return ChannelMapping{}, err
	}
	evidence, err := json.Marshal(m.Evidence)
	if err != nil {
		return ChannelMapping{}, err
	}
	value := ChannelMapping{
		Model: m.Model, ChannelName: m.Channel.ChannelName, NewAPIChannelID: m.Channel.NewAPIChannelID,
		UpstreamModel: *m.Channel.UpstreamModel, Priority: m.Channel.Priority, Weight: m.Channel.Weight,
		CostRatio: costRatio, Status: MappingActive, VerificationEvidence: evidence,
	}
	return value, value.Validate()
}

func findAdmissionModel(document AdmissionDocument, alias string) (AdmissionModel, error) {
	alias = strings.TrimSpace(alias)
	for _, model := range document.Models {
		if model.Model == alias {
			return model, nil
		}
	}
	return AdmissionModel{}, ErrNotFound
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
