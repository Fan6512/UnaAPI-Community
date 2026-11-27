package billing

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/gin-gonic/gin"
)

type CompatibilityHandler struct{ service *CompatibilityService }

func NewCompatibilityHandler(service *CompatibilityService) *CompatibilityHandler {
	return &CompatibilityHandler{service: service}
}

func (h *CompatibilityHandler) RegisterRoutes(router *gin.RouterGroup, read, write gin.HandlerFunc) {
	router.GET("/models/compatibility", read, h.list)
	router.POST("/models/compatibility", write, h.create)
	router.POST("/models/compatibility/transition", write, h.transition)
}

func (h *CompatibilityHandler) list(c *gin.Context) {
	limit, err := strconv.Atoi(defaultString(c.Query("limit"), "50"))
	if err != nil {
		writeCompatibilityError(c, ErrValidation)
		return
	}
	items, err := h.service.List(c.Request.Context(), CompatibilityQuery{Model: c.Query("model"), State: CompatibilityState(c.Query("state")), Limit: limit})
	if err != nil {
		writeCompatibilityError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": items})
}

func (h *CompatibilityHandler) create(c *gin.Context) {
	var body CompatibilityCheck
	if c.ShouldBindJSON(&body) != nil {
		writeCompatibilityError(c, ErrValidation)
		return
	}
	value, err := h.service.Create(c.Request.Context(), compatibilityActorFromContext(c), body)
	if err != nil {
		writeCompatibilityError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": value})
}

func (h *CompatibilityHandler) transition(c *gin.Context) {
	var body struct {
		ID     string             `json:"id"`
		From   CompatibilityState `json:"from"`
		To     CompatibilityState `json:"to"`
		Reason string             `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeCompatibilityError(c, ErrValidation)
		return
	}
	value, err := h.service.Transition(c.Request.Context(), compatibilityActorFromContext(c), body.ID, body.From, body.To, body.Reason)
	if err != nil {
		writeCompatibilityError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": value})
}

func compatibilityActorFromContext(c *gin.Context) CompatibilityActor {
	actor := CompatibilityActor{}
	if raw, ok := c.Get("admin_principal"); ok {
		if principal, ok := raw.(adminauth.Principal); ok {
			actor.UserID, actor.Role, actor.Assurance = principal.UserID, principal.Role, string(principal.Assurance)
		}
	}
	return actor
}

func writeCompatibilityError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "INTERNAL_ERROR", "模型准入服务暂时不可用"
	switch {
	case errors.Is(err, ErrValidation), errors.Is(err, ErrCompatibilityTransition):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", "兼容组或状态变更参数不正确"
	case errors.Is(err, ErrAdminPricingForbidden):
		status, code, message = http.StatusForbidden, "FORBIDDEN", "需要管理员权限与近期动态口令验证"
	case errors.Is(err, ErrNotFound):
		status, code, message = http.StatusNotFound, "COMPATIBILITY_NOT_FOUND", "兼容组检查不存在"
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, gin.H{"code": code, "message": message})
}
