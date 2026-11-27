package billing

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
)

type CatalogHandler struct{ service *CatalogService }

func NewCatalogHandler(service *CatalogService) *CatalogHandler { return &CatalogHandler{service: service} }

func (h *CatalogHandler) RegisterRoutes(router *gin.RouterGroup) {
	router.GET("", h.list)
	router.GET("/:model", h.get)
}

func (h *CatalogHandler) list(c *gin.Context) {
	if h == nil || h.service == nil {
		writeCatalogError(c, errors.New("catalog service unavailable"))
		return
	}
	models, err := h.service.ListEnabled(c.Request.Context())
	if err != nil {
		writeCatalogError(c, err)
		return
	}
	if models == nil {
		models = make([]CatalogModel, 0)
	}
	c.JSON(http.StatusOK, gin.H{"data": models})
}

func (h *CatalogHandler) get(c *gin.Context) {
	if h == nil || h.service == nil {
		writeCatalogError(c, errors.New("catalog service unavailable"))
		return
	}
	model, err := h.service.GetEnabled(c.Request.Context(), c.Param("model"))
	if err != nil {
		writeCatalogError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": model})
}

func writeCatalogError(c *gin.Context, err error) {
	if errors.Is(err, ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"code": "MODEL_NOT_FOUND", "message": "模型不存在"})
		return
	}
	// 依赖错误使用中性 503；日志只记录错误类型和请求 ID，避免泄露 SQL 或连接信息。
	_ = c.Error(err)
	c.Set("log_event", "model_catalog_dependency_error")
	c.Set("business_code", "SERVICE_UNAVAILABLE")
	slog.Default().ErrorContext(c.Request.Context(), "模型目录依赖异常",
		"request_id", c.GetString("request_id"),
		"error_type", catalogErrorType(err),
	)
	c.JSON(http.StatusServiceUnavailable, gin.H{"code": "SERVICE_UNAVAILABLE", "message": "模型目录暂时不可用"})
}

func catalogErrorType(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "context_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "context_deadline_exceeded"
	default:
		return "catalog_storage_error"
	}
}
