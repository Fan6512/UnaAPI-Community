package adminaudit

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type Handler struct{ service *Service }

func NewHandler(service *Service) *Handler { return &Handler{service: service} }
func (h *Handler) RegisterRoutes(router *gin.RouterGroup, read gin.HandlerFunc) {
	router.GET("/audit", read, h.list)
}
func (h *Handler) list(c *gin.Context) {
	limit, err := strconv.Atoi(defaultString(c.Query("limit"), "50"))
	if err != nil {
		writeAuditError(c, ErrValidation)
		return
	}
	from, err := parseTime(c.Query("from"))
	if err != nil {
		writeAuditError(c, ErrValidation)
		return
	}
	to, err := parseTime(c.Query("to"))
	if err != nil {
		writeAuditError(c, ErrValidation)
		return
	}
	items, err := h.service.List(c.Request.Context(), Query{Actor: c.Query("actor"), Action: c.Query("action"), ResourceType: c.Query("resource_type"), ResourceID: c.Query("resource_id"), Outcome: c.Query("outcome"), From: from, To: to, Limit: limit})
	if err != nil {
		writeAuditError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": items, "immutable": true})
}
func parseTime(value string) (*time.Time, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, err
	}
	parsed = parsed.UTC()
	return &parsed, nil
}
func writeAuditError(c *gin.Context, err error) {
	if errors.Is(err, ErrValidation) {
		c.JSON(http.StatusBadRequest, gin.H{"code": "VALIDATION_ERROR", "message": "审计筛选参数不正确"})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"code": "INTERNAL_ERROR", "message": "审计查询服务暂时不可用"})
}
func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
