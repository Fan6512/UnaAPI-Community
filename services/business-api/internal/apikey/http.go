package apikey

import (
	"errors"
	"net/http"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/gin-gonic/gin"
)

type Handler struct{ service *Service }

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

type createRequest struct {
	Name string `json:"name" binding:"required"`
}

type apiKeyResponse struct {
	ID                 string         `json:"id"`
	Name               string         `json:"name"`
	KeyPrefix          string         `json:"key_prefix,omitempty"`
	KeySuffix          string         `json:"key_suffix,omitempty"`
	Status             Status         `json:"status"`
	DeliveryStatus     DeliveryStatus `json:"delivery_status"`
	DeliveryExpiresAt  *time.Time     `json:"delivery_expires_at,omitempty"`
	DeliveryConsumedAt *time.Time     `json:"delivery_consumed_at,omitempty"`
	LastErrorCode      string         `json:"last_error_code,omitempty"`
	LastUsedAt         *time.Time     `json:"last_used_at,omitempty"`
	RevokedAt          *time.Time     `json:"revoked_at,omitempty"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
}

type operationResponse struct {
	APIKey          apiKeyResponse  `json:"api_key"`
	OperationStatus OperationStatus `json:"operation_status"`
}

func (h *Handler) RegisterRoutes(router *gin.RouterGroup, middleware gin.HandlerFunc) {
	router.Use(middleware)
	router.GET("", h.list)
	router.POST("", h.create)
	router.GET("/:id", h.get)
	router.POST("/:id/secret/consume", h.consume)
	router.DELETE("/:id", h.revoke)
}

func (h *Handler) list(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok {
		writeUnauthorized(c)
		return
	}
	keys, err := h.service.List(c.Request.Context(), user.ID)
	if err != nil {
		writeError(c, err)
		return
	}
	response := make([]apiKeyResponse, 0, len(keys))
	for _, key := range keys {
		response = append(response, projectAPIKey(key))
	}
	c.JSON(http.StatusOK, gin.H{"api_keys": response})
}

func (h *Handler) create(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok {
		writeUnauthorized(c)
		return
	}
	var input createRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, ErrValidation)
		return
	}
	operation, err := h.service.Create(c.Request.Context(), user.ID, input.Name)
	if err != nil {
		writeError(c, err)
		return
	}
	key := operation.APIKey
	c.JSON(http.StatusAccepted, gin.H{
		"api_key_id":   key.ID,
		"operation_id": key.ProvisionOperationID,
		"status":       operation.OperationStatus,
		"status_url":   c.Request.URL.Path + "/" + key.ID,
	})
}

func (h *Handler) get(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok {
		writeUnauthorized(c)
		return
	}
	operation, err := h.service.Get(c.Request.Context(), user.ID, c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, projectOperation(operation))
}

func (h *Handler) consume(c *gin.Context) {
	// 领取成功与失败响应都禁止浏览器、代理和引用来源缓存敏感结果。
	setSecretHeaders(c)
	user, ok := auth.UserFromContext(c)
	if !ok {
		writeUnauthorized(c)
		return
	}
	secret, err := h.service.Consume(c.Request.Context(), user.ID, c.Param("id"))
	if errors.Is(err, ErrSecretRecoveryPending) {
		c.JSON(http.StatusAccepted, gin.H{"code": "SECRET_RECOVERY_PENDING", "message": "密钥正在恢复，请稍后重试"})
		return
	}
	if err != nil {
		writeError(c, err)
		return
	}
	defer clear(secret)
	c.JSON(http.StatusOK, gin.H{"key": string(secret), "message": "请立即复制并妥善保存；关闭后无法再次查看完整密钥"})
}

func (h *Handler) revoke(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok {
		writeUnauthorized(c)
		return
	}
	operation, err := h.service.Revoke(c.Request.Context(), user.ID, c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"api_key": projectAPIKey(operation.APIKey), "operation_status": operation.OperationStatus, "message": "密钥吊销请求已提交"})
}

func projectOperation(operation Operation) operationResponse {
	return operationResponse{APIKey: projectAPIKey(operation.APIKey), OperationStatus: operation.OperationStatus}
}

func projectAPIKey(key APIKey) apiKeyResponse {
	return apiKeyResponse{
		ID: key.ID, Name: key.Name, KeyPrefix: key.KeyPrefix, KeySuffix: key.KeySuffix,
		Status: key.Status, DeliveryStatus: key.DeliveryStatus, DeliveryExpiresAt: key.DeliveryExpiresAt,
		DeliveryConsumedAt: key.DeliveryConsumedAt, LastErrorCode: key.LastErrorCode,
		LastUsedAt: key.LastUsedAt, RevokedAt: key.RevokedAt, CreatedAt: key.CreatedAt, UpdatedAt: key.UpdatedAt,
	}
}

func setSecretHeaders(c *gin.Context) {
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
	c.Header("Pragma", "no-cache")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
}

func writeUnauthorized(c *gin.Context) {
	c.JSON(http.StatusUnauthorized, gin.H{"code": "INVALID_TOKEN", "message": "登录已过期，请重新登录"})
}

func writeError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "INTERNAL_ERROR", "服务暂时不可用"
	switch {
	case errors.Is(err, ErrValidation):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", "密钥名称格式不正确"
	case errors.Is(err, ErrNotFound):
		status, code, message = http.StatusNotFound, "API_KEY_NOT_FOUND", "未找到该 API Key"
	case errors.Is(err, ErrDeliveryUnavailable):
		status, code, message = http.StatusServiceUnavailable, "SECRET_DELIVERY_UNAVAILABLE", "密钥领取服务暂不可用"
	case errors.Is(err, ErrSecretExpired):
		status, code, message = http.StatusGone, "SECRET_DELIVERY_EXPIRED", "密钥领取时间已过期"
	case errors.Is(err, ErrConflict):
		status, code, message = http.StatusConflict, "API_KEY_CONFLICT", "当前状态不允许该操作"
	}
	c.JSON(status, gin.H{"code": code, "message": message})
}
