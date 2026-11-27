package billing

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/gin-gonic/gin"
)

// ModelAvailability is configuration evidence, never a runtime health claim.
type ModelAvailability struct {
	Model               string `json:"model"`
	ConfigurationStatus string `json:"configuration_status"`
	Reason              string `json:"reason"`
	RuntimeStatus       string `json:"runtime_status"`
	Serving             bool   `json:"-"`
	HasPricing          bool   `json:"-"`
	HasSyncedChannel    bool   `json:"-"`
}

type ModelAvailabilityRepository interface {
	ListModelAvailability(context.Context) ([]ModelAvailability, error)
}

type ModelAvailabilityHandler struct{ repo ModelAvailabilityRepository }

func NewModelAvailabilityHandler(repo ModelAvailabilityRepository) *ModelAvailabilityHandler {
	return &ModelAvailabilityHandler{repo: repo}
}

func (h *ModelAvailabilityHandler) RegisterRoutes(router *gin.RouterGroup, middleware gin.HandlerFunc) {
	router.GET("/model-status", middleware, h.list)
}

func (h *ModelAvailabilityHandler) list(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok || strings.TrimSpace(user.ID) == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"code": "INVALID_TOKEN", "message": "登录已过期，请重新登录"})
		return
	}
	c.Header("Cache-Control", "no-store")
	items, err := h.repo.ListModelAvailability(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": "INTERNAL_ERROR", "message": "模型状态暂时不可用"})
		return
	}
	if items == nil {
		items = []ModelAvailability{}
	}
	for i := range items {
		item := &items[i]
		item.RuntimeStatus = "unverified"
		switch {
		case !item.Serving:
			item.ConfigurationStatus, item.Reason = "paused", "PAUSED"
		case !item.HasPricing:
			item.ConfigurationStatus, item.Reason = "unavailable", "PRICING_MISSING"
		case !item.HasSyncedChannel:
			item.ConfigurationStatus, item.Reason = "unavailable", "NO_SYNCED_CHANNEL"
		default:
			item.ConfigurationStatus, item.Reason = "ready", "CONFIGURED"
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": items})
}

func (m *Memory) ListModelAvailability(_ context.Context) ([]ModelAvailability, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]ModelAvailability, 0)
	for _, pricing := range m.pricing {
		if pricing.Status != PricingActive || pricing.V1Status != V1Enabled {
			continue
		}
		priced := pricing.Unit == PerToken && pricing.InputPrice != nil && pricing.OutputPrice != nil
		priced = priced || ((pricing.Unit == PerImage || pricing.Unit == PerSecond || pricing.Unit == PerRequest) && pricing.UnitPrice != nil)
		// Memory has no upstream-channel owner, so it cannot prove channel readiness.
		items = append(items, ModelAvailability{Model: pricing.Model, Serving: pricing.Serving, HasPricing: priced})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Model < items[j].Model })
	return items, nil
}
