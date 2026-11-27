package channeladmin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/gin-gonic/gin"
)

type Handler struct{ service *Service }

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// RegisterRoutes 只注册显式 Admin 路径，浏览器不会获得任意上游代理能力。
func (h *Handler) RegisterRoutes(router *gin.RouterGroup, readMiddleware, writeMiddleware gin.HandlerFunc) {
	router.GET("/channels", readMiddleware, h.list)
	router.GET("/channels/detail", readMiddleware, h.get)
	router.POST("/channels", writeMiddleware, h.create)
	router.PATCH("/channels/detail", writeMiddleware, h.update)
	router.PUT("/channels/credential", writeMiddleware, h.rotateCredential)
	router.POST("/channels/adopt-legacy", writeMiddleware, h.adoptLegacy)
	router.POST("/channels/test", readMiddleware, h.testConnection)
	router.GET("/channels/models", readMiddleware, h.listUpstreamModels)
	router.GET("/channels/mappings", readMiddleware, h.listMappings)
	router.POST("/channels/mappings", writeMiddleware, h.createMapping)
	router.PATCH("/channels/mappings/detail", writeMiddleware, h.updateMapping)
	router.POST("/channels/mappings/confirm-image", writeMiddleware, h.confirmImage)
}

func (h *Handler) confirmImage(c *gin.Context) {
	var input ImageConfirmation
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
	d.DisallowUnknownFields()
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
		writeError(c, ErrValidation)
		return
	}
	view, err := h.service.ConfirmImage(c.Request.Context(), actorFromContext(c), c.Query("id"), input, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": view, "contract_state": "confirmed", "model_state": "enabled", "mirror_state": view.Outbox.Status, "serving": false})
}

func (h *Handler) list(c *gin.Context) {
	page, err := boundedPositive(c.Query("page"), 1, 100000)
	if err != nil {
		writeError(c, err)
		return
	}
	size, err := boundedPositive(c.Query("page_size"), defaultPageSize, maxPageSize)
	if err != nil {
		writeError(c, err)
		return
	}
	result, err := h.service.List(c.Request.Context(), ChannelQuery{Search: c.Query("search"), Status: c.Query("status"), Provider: c.Query("provider"), Page: page, PageSize: size})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *Handler) get(c *gin.Context) {
	result, err := h.service.Get(c.Request.Context(), c.Query("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *Handler) create(c *gin.Context) {
	var body struct {
		ChannelInput
		Credential string `json:"credential"`
		Reason     string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeError(c, ErrValidation)
		return
	}
	result, err := h.service.Create(c.Request.Context(), actorFromContext(c), body.ChannelInput, body.Credential, body.Reason, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": result})
}

func (h *Handler) update(c *gin.Context) {
	var body struct {
		ChannelInput
		ExpectedVersion uint64 `json:"expected_version"`
		Reason          string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeError(c, ErrValidation)
		return
	}
	result, err := h.service.Update(c.Request.Context(), actorFromContext(c), c.Query("id"), body.ExpectedVersion, body.ChannelInput, body.Reason, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *Handler) rotateCredential(c *gin.Context) {
	var body struct {
		Credential      string `json:"credential"`
		ExpectedVersion uint64 `json:"expected_version"`
		Reason          string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeError(c, ErrValidation)
		return
	}
	result, err := h.service.RotateCredential(c.Request.Context(), actorFromContext(c), c.Query("id"), body.ExpectedVersion, body.Credential, body.Reason, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *Handler) adoptLegacy(c *gin.Context) {
	var body struct {
		LegacyAdoption
		ExpectedVersion uint64 `json:"expected_version"`
		Reason          string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeError(c, ErrValidation)
		return
	}
	result, err := h.service.AdoptLegacy(c.Request.Context(), actorFromContext(c), c.Query("id"), body.ExpectedVersion, body.LegacyAdoption, body.Reason, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *Handler) testConnection(c *gin.Context) {
	result, err := h.service.TestConnection(c.Request.Context(), c.Query("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *Handler) listUpstreamModels(c *gin.Context) {
	result, err := h.service.ListUpstreamModels(c.Request.Context(), c.Query("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *Handler) listMappings(c *gin.Context) {
	result, err := h.service.ListMappings(c.Request.Context(), c.Query("channel_id"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *Handler) createMapping(c *gin.Context) {
	var body struct {
		MappingInput
		ChannelID string `json:"channel_id"`
		Reason    string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeError(c, ErrValidation)
		return
	}
	if billing.IsMockImageEvidence(body.MappingInput.VerificationEvidence) {
		writeError(c, ErrValidation)
		return
	}
	result, err := h.service.CreateMapping(c.Request.Context(), actorFromContext(c), body.ChannelID, body.MappingInput, body.Reason, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": result})
}

func (h *Handler) updateMapping(c *gin.Context) {
	var body struct {
		MappingInput
		ChannelID       string `json:"channel_id"`
		ExpectedVersion uint64 `json:"expected_version"`
		Reason          string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeError(c, ErrValidation)
		return
	}
	if billing.IsMockImageEvidence(body.MappingInput.VerificationEvidence) {
		writeError(c, ErrValidation)
		return
	}
	result, err := h.service.UpdateMapping(c.Request.Context(), actorFromContext(c), body.ChannelID, c.Query("id"), body.ExpectedVersion, body.MappingInput, body.Reason, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func actorFromContext(c *gin.Context) Actor {
	actor := Actor{RequestID: c.GetString("request_id"), IP: c.ClientIP()}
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

func boundedPositive(raw string, fallback, maximum int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || value > maximum {
		return 0, ErrValidation
	}
	return value, nil
}

func writeError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "INTERNAL_ERROR", "渠道管理服务暂时不可用"
	switch {
	case errors.Is(err, billing.ErrPublicationUnavailable):
		status, code, message = http.StatusConflict, "IMAGE_PUBLICATION_UNAVAILABLE", "图片协议尚未通过固定 Fork 的隔离验收"
	case errors.Is(err, billing.ErrStateTransition):
		status, code, message = http.StatusConflict, "IMAGE_CANDIDATE_CHANGED", "图片候选状态已变更，请刷新后核对"
	case errors.Is(err, billing.ErrImagePricingFrozen):
		status, code, message = http.StatusConflict, "IMAGE_PRICING_FROZEN", "图片成本身份已冻结，请使用新的模型或映射身份"
	case errors.Is(err, ErrValidation), errors.Is(err, billing.ErrValidation), errors.Is(err, ErrInvalidTarget):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", "渠道参数无效"
	case errors.Is(err, ErrTargetForbidden):
		status, code, message = http.StatusBadRequest, "CHANNEL_TARGET_FORBIDDEN", "渠道目标不在允许范围内"
	case errors.Is(err, ErrNotFound):
		status, code, message = http.StatusNotFound, "CHANNEL_NOT_FOUND", "渠道或映射不存在"
	case errors.Is(err, ErrForbidden):
		status, code, message = http.StatusForbidden, "ADMIN_STEP_UP_REQUIRED", "需要管理员敏感操作验证"
	case errors.Is(err, ErrPricingRevisionConflict):
		status, code, message = http.StatusConflict, "PRICING_REVISION_CONFLICT", "模型价格已变更，请重新确认成本后重试"
	case errors.Is(err, ErrRoutingConflict):
		status, code, message = http.StatusConflict, "CHANNEL_ROUTING_CONFLICT", "该渠道已有模型使用不同优先级或权重，请沿用现有路由配置"
	case errors.Is(err, ErrVersionConflict), errors.Is(err, ErrIdempotencyConflict):
		status, code, message = http.StatusConflict, "CHANNEL_CONFLICT", "渠道已被其他操作修改，请刷新后重试"
	case errors.Is(err, ErrCredentialMissing):
		status, code, message = http.StatusConflict, "CHANNEL_CREDENTIAL_UNAVAILABLE", "渠道凭据不可用，请重新轮换"
	case errors.Is(err, ErrLegacyReadOnly):
		status, code, message = http.StatusConflict, "CHANNEL_LEGACY_READ_ONLY", "历史渠道尚未接管，暂不能修改配置、凭据或映射"
	case errors.Is(err, ErrAdoptionBlocked):
		status, code, message = http.StatusConflict, "CHANNEL_ADOPTION_BLOCKED", "历史渠道身份或状态未获确认，接管已阻止"
	case errors.Is(err, ErrModelDiscoveryDenied):
		status, code, message = http.StatusBadGateway, "CHANNEL_MODEL_DISCOVERY_DENIED", "上游拒绝访问模型列表，请检查 API Key 及其列表权限"
	case errors.Is(err, ErrModelDiscoveryUnavailable):
		status, code, message = http.StatusUnprocessableEntity, "CHANNEL_MODEL_DISCOVERY_UNAVAILABLE", "模型列表不可用，可手动填写供应商模型 ID"
	case errors.Is(err, ErrModelDiscoveryInvalidResponse):
		status, code, message = http.StatusBadGateway, "CHANNEL_MODEL_DISCOVERY_INVALID_RESPONSE", "上游模型列表响应异常，请检查 API 地址或稍后重试"
	case errors.Is(err, ErrConnectionFailed):
		status, code, message = http.StatusBadGateway, "CHANNEL_CONNECTION_FAILED", "渠道连接检查失败"
	}
	c.AbortWithStatusJSON(status, gin.H{"code": code, "message": message})
}
