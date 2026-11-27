package billing

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/gin-gonic/gin"
)

type AdminPricingHandler struct{ service *AdminPricingService }

func NewAdminPricingHandler(service *AdminPricingService) *AdminPricingHandler {
	return &AdminPricingHandler{service: service}
}

// RegisterRoutes 使用显式静态路径，避免把 Admin BFF 变成任意代理。
func (h *AdminPricingHandler) RegisterRoutes(router *gin.RouterGroup, readMiddleware, writeMiddleware gin.HandlerFunc) {
	router.GET("/models", readMiddleware, h.list)
	router.GET("/models/detail", readMiddleware, h.get)
	router.GET("/models/revisions", readMiddleware, h.revisions)
	router.POST("/models", writeMiddleware, h.create)
	router.PATCH("/models/detail", writeMiddleware, h.update)
	router.PATCH("/models/serving", writeMiddleware, h.setServing)
	router.POST("/models/serving/retry", writeMiddleware, h.retryServing)
}

func (h *AdminPricingHandler) setServing(c *gin.Context) {
	var body struct {
		Serving          bool   `json:"serving"`
		ExpectedRevision uint64 `json:"expected_revision"`
		Reason           string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeAdminPricingError(c, ErrValidation)
		return
	}
	value, err := h.service.SetServing(c.Request.Context(), pricingActorFromContext(c), c.Query("model"), body.ExpectedRevision, body.Serving, body.Reason, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		var convergence *ServingConvergenceError
		if errors.As(err, &convergence) {
			c.Header("Cache-Control", "no-store")
			status := http.StatusAccepted
			for _, mapping := range value.Mappings {
				if mapping.Pushed {
					status = http.StatusMultiStatus
					break
				}
			}
			c.JSON(status, value)
			return
		}
		writeAdminPricingError(c, err)
		return
	}
	c.JSON(http.StatusOK, value)
}

func (h *AdminPricingHandler) retryServing(c *gin.Context) {
	var body struct {
		Model                  string `json:"model"`
		Serving                bool   `json:"serving"`
		OriginalIdempotencyKey string `json:"original_idempotency_key"`
		Reason                 string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeAdminPricingError(c, ErrValidation)
		return
	}
	value, err := h.service.RetryServing(c.Request.Context(), pricingActorFromContext(c), body.Model, body.Serving, body.OriginalIdempotencyKey, body.Reason)
	if err != nil {
		var convergence *ServingConvergenceError
		if errors.As(err, &convergence) {
			c.Header("Cache-Control", "no-store")
			status := http.StatusAccepted
			for _, mapping := range value.Mappings {
				if mapping.Pushed {
					status = http.StatusMultiStatus
					break
				}
			}
			c.JSON(status, value)
			return
		}
		writeAdminPricingError(c, err)
		return
	}
	c.JSON(http.StatusOK, value)
}

func (h *AdminPricingHandler) list(c *gin.Context) {
	page, err := positiveQueryInt(c.Query("page"), 1)
	if err != nil {
		writeAdminPricingError(c, err)
		return
	}
	pageSize, err := positiveQueryInt(c.Query("page_size"), defaultAdminPricingPageSize)
	if err != nil {
		writeAdminPricingError(c, err)
		return
	}
	value, err := h.service.List(c.Request.Context(), AdminPricingQuery{Search: c.Query("search"), Status: PricingStatus(c.Query("status")), Page: page, PageSize: pageSize})
	if err != nil {
		writeAdminPricingError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": value})
}

func (h *AdminPricingHandler) get(c *gin.Context) {
	value, err := h.service.Get(c.Request.Context(), c.Query("model"))
	if err != nil {
		writeAdminPricingError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": value})
}

func (h *AdminPricingHandler) revisions(c *gin.Context) {
	limit, err := positiveQueryInt(c.Query("limit"), 20)
	if err != nil {
		writeAdminPricingError(c, err)
		return
	}
	value, err := h.service.Revisions(c.Request.Context(), c.Query("model"), limit)
	if err != nil {
		writeAdminPricingError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": value})
}

func (h *AdminPricingHandler) create(c *gin.Context) {
	var body struct {
		AdminPricingInput
		Reason string `json:"reason"`
		ManualAdmissionInput
	}
	if c.ShouldBindJSON(&body) != nil {
		writeAdminPricingError(c, ErrValidation)
		return
	}
	if IsMockImageEvidence(body.ManualAdmissionInput.VerificationEvidence) {
		writeAdminPricingError(c, ErrValidation)
		return
	}
	value, err := h.service.CreateAndEnable(c.Request.Context(), pricingActorFromContext(c), body.AdminPricingInput, body.ManualAdmissionInput, body.Reason, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		writeAdminPricingError(c, err)
		return
	}
	// 已写入配置不等于执行价格与映射已收敛。
	c.JSON(http.StatusAccepted, gin.H{"data": value, "state": "configured_pending_sync", "converging": true})
}

func (h *AdminPricingHandler) update(c *gin.Context) {
	var body struct {
		AdminPricingInput
		ExpectedRevision uint64 `json:"expected_revision"`
		Reason           string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeAdminPricingError(c, ErrValidation)
		return
	}
	value, err := h.service.Update(c.Request.Context(), pricingActorFromContext(c), c.Query("model"), body.ExpectedRevision, body.AdminPricingInput, body.Reason, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		var convergence *ServingConvergenceError
		if errors.As(err, &convergence) {
			c.JSON(http.StatusAccepted, gin.H{"data": value, "state": "configured_pending_sync", "converging": true})
			return
		}
		writeAdminPricingError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": value})
}

func pricingActorFromContext(c *gin.Context) PricingActor {
	actor := PricingActor{RequestID: c.GetString("request_id"), IP: c.ClientIP()}
	raw, ok := c.Get("admin_principal")
	if !ok {
		return actor
	}
	principal, ok := raw.(adminauth.Principal)
	if !ok {
		return actor
	}
	actor.UserID, actor.Role, actor.Assurance = principal.UserID, principal.Role, string(principal.Assurance)
	return actor
}

func positiveQueryInt(raw string, fallback int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return 0, ErrValidation
	}
	return value, nil
}

func writeAdminPricingError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "INTERNAL_ERROR", "模型管理服务暂时不可用"
	var revisionConflict *PricingRevisionConflictError
	switch {
	case errors.Is(err, ErrImagePricingFrozen):
		status, code, message = http.StatusConflict, "IMAGE_PRICING_FROZEN", "图片模型已允许收费，价格与成本身份不可修改；请使用新的公开模型身份"
	case errors.Is(err, ErrExecutionPricingIdentity):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", "文本 Token 模型不能更改类型或计费单位，请使用新的模型名称"
	case errors.Is(err, ErrChannelLegacyReadOnly):
		status, code, message = http.StatusConflict, "CHANNEL_LEGACY_READ_ONLY", "历史渠道尚未接管，暂不能修改配置、凭据或映射"
	case errors.Is(err, ErrOnboardingRoutingConflict):
		status, code, message = http.StatusConflict, "ONBOARDING_ROUTING_CONFLICT", "模型草稿已保存，渠道优先级或权重与已有模型不一致，发布未完成"
	case errors.Is(err, ErrValidation), errors.Is(err, ErrStateTransition):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", "请检查模型与价格输入"
	case errors.Is(err, ErrAdminPricingForbidden):
		status, code, message = http.StatusForbidden, "FORBIDDEN", "需要管理员权限与近期动态口令验证"
	case errors.Is(err, ErrNotFound):
		status, code, message = http.StatusNotFound, "MODEL_NOT_FOUND", "模型不存在"
	case errors.Is(err, ErrPricingRevisionConflict):
		status, code, message = http.StatusConflict, "REVISION_CONFLICT", "模型已被其他管理员更新，请刷新后重试"
	case errors.Is(err, ErrPricingIdempotencyConflict):
		status, code, message = http.StatusConflict, "IDEMPOTENCY_CONFLICT", "幂等键已用于不同请求"
	case errors.Is(err, ErrPublicationUnavailable):
		status, code, message = http.StatusServiceUnavailable, "PUBLICATION_UNAVAILABLE", "模型发布校验暂时不可用"
	}
	if status >= 500 {
		_ = c.Error(err)
	}
	c.Header("Cache-Control", "no-store")
	response := gin.H{"code": code, "message": message}
	if errors.As(err, &revisionConflict) {
		response["resource_version"] = revisionConflict.CurrentRevision
	}
	c.JSON(status, response)
}
