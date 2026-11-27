package taskadmin

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/gin-gonic/gin"
)

type Handler struct{ service *Service }

func NewHandler(service *Service) *Handler { return &Handler{service: service} }
func (h *Handler) RegisterRoutes(router *gin.RouterGroup, read gin.HandlerFunc) {
	router.GET("/tasks", read, h.list)
	router.POST("/tasks/retry", read, h.retry)
}
func (h *Handler) list(c *gin.Context) {
	limit, err := strconv.Atoi(defaultString(c.Query("limit"), "50"))
	if err != nil {
		writeTaskError(c, ErrValidation)
		return
	}
	items, err := h.service.List(c.Request.Context(), Query{Status: c.Query("status"), EventType: c.Query("event_type"), Limit: limit})
	if err != nil {
		writeTaskError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": items, "capabilities": gin.H{"retry": "dead_letter_only", "cancel": false, "native_async_tasks": false}})
}
func (h *Handler) retry(c *gin.Context) {
	var body struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeTaskError(c, ErrValidation)
		return
	}
	principal, ok := c.MustGet("admin_principal").(adminauth.Principal)
	if !ok {
		writeTaskError(c, ErrForbidden)
		return
	}
	value, err := h.service.Retry(c.Request.Context(), Actor{UserID: principal.UserID, Role: principal.Role, Assurance: string(principal.Assurance), RequestID: c.GetString("request_id"), IP: clientIP(c)}, body.ID, body.Reason)
	if err != nil {
		writeTaskError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": value})
}
func writeTaskError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "INTERNAL_ERROR", "任务管理服务暂时不可用"
	switch {
	case errors.Is(err, ErrValidation):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", "任务参数不正确"
	case errors.Is(err, ErrForbidden):
		status, code, message = http.StatusForbidden, "FORBIDDEN", "权限不足"
	case errors.Is(err, ErrNotFound):
		status, code, message = http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在"
	case errors.Is(err, ErrConflict):
		status, code, message = http.StatusConflict, "TASK_STATE_CONFLICT", "当前任务状态不支持重试"
	}
	c.JSON(status, gin.H{"code": code, "message": message})
}
func clientIP(c *gin.Context) string {
	if value := strings.TrimSpace(c.GetString("client_ip")); value != "" {
		return value
	}
	return c.ClientIP()
}
func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
