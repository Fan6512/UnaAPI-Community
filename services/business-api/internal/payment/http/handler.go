package paymenthttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/youqian"
	"github.com/gin-gonic/gin"
)

const maxCallbackBytes int64 = 1 << 20

type Handler struct{ service payment.Service }

func NewHandler(service payment.Service) *Handler { return &Handler{service: service} }

func (h *Handler) RegisterRoutes(router *gin.RouterGroup, middleware gin.HandlerFunc) {
	router.Use(middleware)
	router.GET("/methods", h.methods)
	router.GET("/recharge-records", h.rechargeRecords)
	router.POST("/orders", h.createOrder)
	router.GET("/orders", h.listOrders)
	router.GET("/orders/:order_no", h.queryOrder)
	router.POST("/orders/:order_no/cancel", h.cancelOrder)
}

func (h *Handler) rechargeRecords(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"code": "INVALID_TOKEN", "message": "登录已过期，请重新登录"})
		return
	}
	limit := 0
	if raw := c.Query("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			writeReadError(c, payment.ErrValidation)
			return
		}
		limit = parsed
	}
	page, err := h.service.ListRechargeRecords(c.Request.Context(), user.ID, c.Query("cursor"), limit)
	if err != nil {
		writeReadError(c, err)
		return
	}
	c.JSON(http.StatusOK, page)
}
func (h *Handler) RegisterCallbackRoutes(router *gin.RouterGroup) {
	router.POST("/alipay", h.callback(payment.ChannelAlipayMain, payment.MethodAlipay))
	router.POST("/wechat", h.callback(payment.ChannelWechatMain, payment.MethodWechat))
	router.POST("/youqian/alipay", h.callback(payment.ChannelYouqianMain, payment.MethodAlipay))
	router.POST("/youqian/wechat", h.callback(payment.ChannelYouqianMain, payment.MethodWechat))
	router.POST("/youqian", h.youqianCallback)
}

func (h *Handler) youqianCallback(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxCallbackBytes)
	raw, err := io.ReadAll(c.Request.Body)
	var route struct {
		WayCode string `json:"wayCode"`
	}
	if err != nil || json.Unmarshal(raw, &route) != nil || youqian.MethodForWayCode(route.WayCode) == "" {
		c.Set("business_code", "PAYMENT_CALLBACK_FORMAT_INVALID")
		c.String(http.StatusBadRequest, "FAIL")
		return
	}
	// wayCode 只用于分发，入账前适配器仍验完整签名、商户、订单和金额。
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	h.callback(payment.ChannelYouqianMain, youqian.MethodForWayCode(route.WayCode))(c)
}

func (h *Handler) methods(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"methods": h.service.EnabledMethods()})
}
func (h *Handler) createOrder(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var req struct {
		PaymentMethod payment.PaymentMethod `json:"payment_method"`
		Amount        int64                 `json:"amount" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	order, err := h.service.CreateOrder(c.Request.Context(), user.ID, req.PaymentMethod, req.Amount)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, order)
}
func (h *Handler) queryOrder(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	order, err := h.service.QueryOrderStatus(c.Request.Context(), user.ID, c.Param("order_no"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, order)
}
func (h *Handler) listOrders(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	page := queryInt(c, "page", 1)
	size := queryInt(c, "page_size", 20)
	orders, total, err := h.service.ListOrders(c.Request.Context(), user.ID, page, size)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"orders": orders, "total": total, "page": page, "page_size": size})
}
func (h *Handler) cancelOrder(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	if err := h.service.CancelOrder(c.Request.Context(), user.ID, c.Param("order_no")); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
func (h *Handler) callback(channel string, method payment.PaymentMethod) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxCallbackBytes)
		err := h.service.HandleNotification(c.Request.Context(), channel, method, c.Request)
		if err != nil {
			c.Set("business_code", callbackFailureCode(err))
			if channel == payment.ChannelYouqianMain {
				c.String(http.StatusBadRequest, "FAIL")
			} else if method == payment.MethodAlipay {
				c.String(http.StatusBadRequest, "failure")
			} else {
				c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "处理失败"})
			}
			return
		}
		c.Set("business_code", "PAYMENT_CALLBACK_SUCCEEDED")
		if channel == payment.ChannelYouqianMain {
			c.String(http.StatusOK, "SUCCESS")
		} else if method == payment.MethodAlipay {
			c.String(http.StatusOK, "success")
		} else {
			c.JSON(http.StatusOK, gin.H{"code": "SUCCESS", "message": "成功"})
		}
	}
}
func callbackFailureCode(err error) string {
	switch {
	case errors.Is(err, payment.ErrInvalidSignature):
		return "PAYMENT_CALLBACK_SIGNATURE_INVALID"
	case errors.Is(err, payment.ErrOrderNotFound):
		return "PAYMENT_CALLBACK_ORDER_NOT_FOUND"
	case errors.Is(err, payment.ErrAmountMismatch):
		return "PAYMENT_CALLBACK_AMOUNT_MISMATCH"
	case errors.Is(err, payment.ErrMethodMismatch):
		return "PAYMENT_CALLBACK_METHOD_MISMATCH"
	case errors.Is(err, payment.ErrChannelMismatch):
		return "PAYMENT_CALLBACK_CHANNEL_MISMATCH"
	case errors.Is(err, payment.ErrValidation):
		return "PAYMENT_CALLBACK_VALIDATION_FAILED"
	case errors.Is(err, payment.ErrInvalidStatus):
		return "PAYMENT_CALLBACK_STATUS_CONFLICT"
	default:
		return "PAYMENT_CALLBACK_PROCESSING_FAILED"
	}
}
func queryInt(c *gin.Context, key string, def int) int {
	raw := c.Query(key)
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0
	}
	return v
}
func writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, payment.ErrValidation), errors.Is(err, payment.ErrAmountMismatch), errors.Is(err, payment.ErrMethodMismatch), errors.Is(err, payment.ErrChannelMismatch):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payment request"})
	case errors.Is(err, payment.ErrOrderNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "payment order not found"})
	case errors.Is(err, payment.ErrForbidden):
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
	case errors.Is(err, payment.ErrInvalidStatus):
		c.JSON(http.StatusConflict, gin.H{"error": "invalid payment order status"})
	case errors.Is(err, payment.ErrUnsupportedMethod):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "unsupported payment method"})
	default:
		c.JSON(http.StatusBadGateway, gin.H{"error": "payment service unavailable"})
	}
}

func writeReadError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "INTERNAL_ERROR", "服务暂时不可用"
	switch {
	case errors.Is(err, payment.ErrInvalidCursor):
		status, code, message = http.StatusBadRequest, "INVALID_CURSOR", "分页游标无效"
	case errors.Is(err, payment.ErrValidation):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", "分页参数不正确"
	}
	c.JSON(status, gin.H{"code": code, "message": message})
}
