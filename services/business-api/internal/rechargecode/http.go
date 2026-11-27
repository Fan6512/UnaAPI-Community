package rechargecode

import (
	"errors"
	"net/http"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/gin-gonic/gin"
)

type Handler struct {
	repo     *Repository
	payments payment.CodeService
}

func NewHandler(repo *Repository, payments payment.CodeService) *Handler {
	return &Handler{repo: repo, payments: payments}
}
func (h *Handler) RegisterOwner(g *gin.RouterGroup) {
	g.GET("", func(c *gin.Context) {
		user, ok := auth.UserFromContext(c)
		if !ok {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		code, err := h.repo.Current(c.Request.Context(), user.ID)
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": code})
	})
	g.POST("", func(c *gin.Context) {
		user, ok := auth.UserFromContext(c)
		if !ok {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		var req struct {
			Action string `json:"action"`
		}
		if !bind(c, &req) {
			return
		}
		code, err := h.repo.Change(c.Request.Context(), user.ID, req.Action)
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": code})
	})
	g.GET("/records", func(c *gin.Context) {
		user, ok := auth.UserFromContext(c)
		if !ok {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		records, err := h.repo.Records(c.Request.Context(), user.ID)
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"records": records})
	})
}
func (h *Handler) RegisterPublic(g *gin.RouterGroup) {
	g.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("Referrer-Policy", "no-referrer")
		c.Next()
	})
	g.POST("/resolve", func(c *gin.Context) {
		var req struct {
			Code string `json:"code"`
		}
		if !bind(c, &req) {
			return
		}
		_, recipient, err := h.repo.Resolve(c.Request.Context(), req.Code)
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"recipient": recipient, "methods": h.payments.EnabledMethods(), "min_amount": payment.MinOrderAmountCents, "max_amount": payment.MaxOrderAmountCents})
	})
	g.POST("/orders", func(c *gin.Context) {
		var req struct {
			Code   string                `json:"code"`
			Amount int64                 `json:"amount"`
			Method payment.PaymentMethod `json:"payment_method"`
		}
		if !bind(c, &req) {
			return
		}
		code, _, err := h.repo.Resolve(c.Request.Context(), req.Code)
		if err != nil {
			writeError(c, err)
			return
		}
		order, token, err := h.payments.CreateCodeOrder(c.Request.Context(), code.UserID, code.ID, req.Method, req.Amount)
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"order": publicOrder(order), "status_token": token})
	})
	g.POST("/status", func(c *gin.Context) {
		var req struct {
			OrderNo string `json:"order_no"`
			Token   string `json:"status_token"`
		}
		if !bind(c, &req) {
			return
		}
		order, err := h.payments.QueryCodeOrderStatus(c.Request.Context(), req.OrderNo, req.Token)
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"order": publicOrder(order)})
	})
}
func publicOrder(o payment.Order) gin.H {
	return gin.H{"order_no": o.OrderNo, "amount": o.Amount, "status": o.Status, "payment_url": o.PaymentURL, "payment_method": o.PaymentMethod}
}
func bind(c *gin.Context, value any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)
	if err := c.ShouldBindJSON(value); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"code": "VALIDATION_ERROR", "message": "请求格式不正确"})
		return false
	}
	return true
}
func writeError(c *gin.Context, err error) {
	status, code, message := http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "充值码服务暂不可用"
	switch {
	case errors.Is(err, ErrUnavailable):
		status, code, message = http.StatusNotFound, "CODE_UNAVAILABLE", "充值码不可用"
	case errors.Is(err, payment.ErrForbidden), errors.Is(err, payment.ErrOrderNotFound):
		status, code, message = http.StatusForbidden, "ACCESS_DENIED", "无法访问此订单或充值码"
	case errors.Is(err, payment.ErrValidation):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", "金额或支付参数不正确"
	case errors.Is(err, payment.ErrUnsupportedMethod):
		status, code, message = http.StatusUnprocessableEntity, "METHOD_UNAVAILABLE", "支付方式暂不可用"
	}
	c.JSON(status, gin.H{"code": code, "message": message})
}
