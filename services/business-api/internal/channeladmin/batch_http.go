package channeladmin

import (
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"net/http"

	"github.com/gin-gonic/gin"
)

// RegisterBatchRoutes shares the normal administrator step-up middleware once per batch.
func (h *Handler) RegisterBatchRoutes(router *gin.RouterGroup, writeMiddleware gin.HandlerFunc) {
	router.POST("/channels/batch/preview", writeMiddleware, h.previewBatchChannels)
	router.POST("/channels/batch", writeMiddleware, h.applyBatchChannels)
	router.POST("/channels/mappings/batch/preview", writeMiddleware, h.previewBatchMappings)
	router.POST("/channels/mappings/batch", writeMiddleware, h.applyBatchMappings)
}

func bindBatch(c *gin.Context, target any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
	c.Header("Cache-Control", "no-store")
	if c.ShouldBindJSON(target) != nil {
		writeError(c, ErrValidation)
		return false
	}
	return true
}

func (h *Handler) previewBatchChannels(c *gin.Context) {
	var request BatchChannelRequest
	if !bindBatch(c, &request) {
		return
	}
	result, err := h.service.PreviewBatchChannels(actorFromContext(c), request, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *Handler) applyBatchChannels(c *gin.Context) {
	var request BatchChannelRequest
	if !bindBatch(c, &request) {
		return
	}
	result, err := h.service.ApplyBatchChannels(c.Request.Context(), actorFromContext(c), request, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"items": result}})
}

func (h *Handler) previewBatchMappings(c *gin.Context) {
	var request BatchMappingRequest
	if !bindBatch(c, &request) {
		return
	}
	for _, item := range request.Items {
		if billing.IsMockImageEvidence(item.Mapping.VerificationEvidence) {
			writeError(c, ErrValidation)
			return
		}
	}
	result, err := h.service.PreviewBatchMappings(c.Request.Context(), actorFromContext(c), request, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *Handler) applyBatchMappings(c *gin.Context) {
	var request BatchMappingRequest
	if !bindBatch(c, &request) {
		return
	}
	for _, item := range request.Items {
		if billing.IsMockImageEvidence(item.Mapping.VerificationEvidence) {
			writeError(c, ErrValidation)
			return
		}
	}
	result, err := h.service.ApplyBatchMappings(c.Request.Context(), actorFromContext(c), request, c.GetHeader("X-Idempotency-Key"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"items": result}})
}
