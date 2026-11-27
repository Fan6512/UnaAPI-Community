package billing

import (
	"context"
	"errors"
	"fmt"
)

// CatalogModel 是公开模型目录的固定白名单 DTO；内部价格、供应商、状态、渠道和证据不得加入。
type CatalogModel struct {
	Model               string      `json:"model"`
	DisplayName         string      `json:"display_name"`
	Type                PricingType `json:"type"`
	PricingUnit         PricingUnit `json:"pricing_unit"`
	Capabilities        []string    `json:"capabilities"`
	MaxContext          int64       `json:"max_context"`
	APIFormat           string      `json:"api_format"`
	PlaygroundSupported bool        `json:"playground_supported"`
}

type catalogPricingRepository interface {
	ListEnabledPricing(context.Context) ([]ModelPricing, error)
	GetEnabledPricing(context.Context, string) (ModelPricing, error)
}

type catalogCapabilitiesRepository interface {
	GetCapabilitiesByModel(context.Context, string) (ModelCapabilities, error)
}

type CatalogService struct {
	pricing      catalogPricingRepository
	capabilities catalogCapabilitiesRepository
}

func NewCatalogService(pricing catalogPricingRepository, capabilities catalogCapabilitiesRepository) (*CatalogService, error) {
	if pricing == nil || capabilities == nil {
		return nil, errors.New("catalog repositories are required")
	}
	return &CatalogService{pricing: pricing, capabilities: capabilities}, nil
}

func (s *CatalogService) ListEnabled(ctx context.Context) ([]CatalogModel, error) {
	pricing, err := s.pricing.ListEnabledPricing(ctx)
	if err != nil {
		return nil, fmt.Errorf("list enabled catalog pricing: %w", err)
	}
	models := make([]CatalogModel, 0, len(pricing))
	for _, item := range pricing {
		capabilities, err := s.capabilities.GetCapabilitiesByModel(ctx, item.Model)
		if errors.Is(err, ErrNotFound) {
			// 能力记录缺失时公开目录必须 fail-closed 排除该模型。
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("get catalog capabilities: %w", err)
		}
		models = append(models, projectCatalogModel(item, capabilities))
	}
	return models, nil
}

func (s *CatalogService) GetEnabled(ctx context.Context, model string) (CatalogModel, error) {
	pricing, err := s.pricing.GetEnabledPricing(ctx, model)
	if err != nil {
		return CatalogModel{}, fmt.Errorf("get enabled catalog pricing: %w", err)
	}
	capabilities, err := s.capabilities.GetCapabilitiesByModel(ctx, pricing.Model)
	if errors.Is(err, ErrNotFound) {
		return CatalogModel{}, ErrNotFound
	}
	if err != nil {
		return CatalogModel{}, fmt.Errorf("get catalog capabilities: %w", err)
	}
	return projectCatalogModel(pricing, capabilities), nil
}

func projectCatalogModel(pricing ModelPricing, capabilities ModelCapabilities) CatalogModel {
	items := make([]string, 0, 5)
	if capabilities.SupportsVision {
		items = append(items, "vision")
	}
	if capabilities.SupportsFunctionCalling {
		items = append(items, "function_calling")
	}
	if capabilities.SupportsJSONMode {
		items = append(items, "json_mode")
	}
	if capabilities.SupportsThinking {
		items = append(items, "thinking")
	}
	if capabilities.SupportsStreaming {
		items = append(items, "streaming")
	}
	return CatalogModel{
		Model:               pricing.Model,
		DisplayName:         pricing.DisplayName,
		Type:                pricing.Type,
		PricingUnit:         pricing.Unit,
		Capabilities:        items,
		MaxContext:          capabilities.MaxContext,
		APIFormat:           capabilities.APIFormat,
		PlaygroundSupported: pricing.Type == TypeText && capabilities.APIFormat == "openai",
	}
}
