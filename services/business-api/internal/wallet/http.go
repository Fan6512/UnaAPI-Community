package wallet

import (
	"errors"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/gin-gonic/gin"
	"net/http"
	"strconv"
)

type Handler struct{ service *Service }

func NewHandler(service *Service) *Handler { return &Handler{service: service} }
func (h *Handler) RegisterRoutes(router *gin.RouterGroup, middleware gin.HandlerFunc) {
	router.Use(middleware)
	router.GET("", h.get)
	router.GET("/transactions", h.transactions)
}
func (h *Handler) get(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok {
		invalidToken(c)
		return
	}
	value, err := h.service.Get(c.Request.Context(), user.ID)
	if err != nil {
		writeError(c, err)
		return
	}
	view, err := publicWallet(value)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"wallet": view})
}
func (h *Handler) transactions(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok {
		invalidToken(c)
		return
	}
	limit := 0
	if raw := c.Query("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			writeError(c, ErrValidation)
			return
		}
		limit = parsed
	}
	page, err := h.service.ListTransactions(c.Request.Context(), user.ID, c.Query("cursor"), limit)
	if err != nil {
		writeError(c, err)
		return
	}
	view, err := publicPage(page)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}
func invalidToken(c *gin.Context) {
	c.JSON(http.StatusUnauthorized, gin.H{"code": "INVALID_TOKEN", "message": "登录已过期，请重新登录"})
}
func writeError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "INTERNAL_ERROR", "服务暂时不可用"
	switch {
	case errors.Is(err, ErrValidation):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", "分页参数不正确"
	case errors.Is(err, ErrInvalidCursor):
		status, code, message = http.StatusBadRequest, "INVALID_CURSOR", "分页游标无效"
	case errors.Is(err, ErrNotFound):
		status, code, message = http.StatusNotFound, "WALLET_NOT_FOUND", "钱包尚未初始化"
	}
	c.JSON(status, gin.H{"code": code, "message": message})
}
