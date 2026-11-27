package ingest

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type AdminStatusHandler struct{ service *AdminStatusService }

func NewAdminStatusHandler(service *AdminStatusService) *AdminStatusHandler {
	return &AdminStatusHandler{service: service}
}

func (h *AdminStatusHandler) RegisterRoutes(router *gin.RouterGroup, read gin.HandlerFunc) {
	router.GET("/billing/ingest-status", read, h.status)
}

func (h *AdminStatusHandler) status(c *gin.Context) {
	value, err := h.service.Status(c.Request.Context())
	if err != nil {
		_ = c.Error(err)
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "INGEST_STATUS_UNAVAILABLE", "message": "计费入账水位暂时不可用"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": value})
}
