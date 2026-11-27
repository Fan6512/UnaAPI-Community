package metrics

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// AdminHandler 仅暴露按路由模板聚合的进程内指标，不返回请求或用户明细。
type AdminHandler struct {
	collector        *Collector
	resourceSnapshot ResourceSnapshotProvider
}

func NewAdminHandler(collector *Collector, resourceSnapshot ...ResourceSnapshotProvider) *AdminHandler {
	handler := &AdminHandler{collector: collector}
	if len(resourceSnapshot) > 0 {
		handler.resourceSnapshot = resourceSnapshot[0]
	}
	return handler
}

func (h *AdminHandler) RegisterRoutes(router *gin.RouterGroup, read gin.HandlerFunc) {
	router.GET("/metrics", read, h.snapshot)
}

func (h *AdminHandler) snapshot(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	response := gin.H{"data": h.collector.Snapshot()}
	if h.resourceSnapshot != nil {
		response["resources"] = h.resourceSnapshot()
	}
	c.JSON(http.StatusOK, response)
}
