package useradmin

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	"github.com/gin-gonic/gin"
)

type Handler struct{ service *Service }

func NewHandler(s *Service) *Handler { return &Handler{service: s} }
func (h *Handler) RegisterRoutes(r *gin.RouterGroup, read, adminWrite gin.HandlerFunc) {
	r.GET("/users", read, h.list)
	r.GET("/users/detail", read, h.detail)
	r.GET("/users/security-events", read, h.securityEvents)
	r.GET("/users/keys", read, h.keys)
	r.GET("/users/wallet", read, h.wallet)
	r.GET("/users/wallet/transactions", read, h.walletTransactions)
	r.PATCH("/users/status", read, h.status)
	r.PATCH("/users/role", adminWrite, h.role)
	r.POST("/users/logout", adminWrite, h.logout)
	r.POST("/users/keys/revoke", read, h.revokeKey)
	r.POST("/users/wallet/adjust", adminWrite, h.adjustWallet)
}
func (h *Handler) list(c *gin.Context) {
	page, e := queryInt(c.Query("page"), 1)
	if e != nil {
		writeUserError(c, e)
		return
	}
	size, e := queryInt(c.Query("page_size"), 20)
	if e != nil {
		writeUserError(c, e)
		return
	}
	v, e := h.service.List(c.Request.Context(), Query{Search: c.Query("search"), Status: c.Query("status"), Role: c.Query("role"), Page: page, PageSize: size})
	if e != nil {
		writeUserError(c, e)
		return
	}
	noStore(c)
	c.JSON(200, gin.H{"data": v})
}
func (h *Handler) detail(c *gin.Context) {
	v, e := h.service.Get(c.Request.Context(), c.Query("id"))
	if e != nil {
		writeUserError(c, e)
		return
	}
	noStore(c)
	c.JSON(200, gin.H{"data": v})
}
func (h *Handler) securityEvents(c *gin.Context) {
	limit, e := queryInt(c.Query("limit"), 20)
	if e != nil {
		writeUserError(c, e)
		return
	}
	v, e := h.service.SecurityEvents(c.Request.Context(), c.Query("id"), limit)
	if e != nil {
		writeUserError(c, e)
		return
	}
	noStore(c)
	c.JSON(200, gin.H{"data": v})
}
func (h *Handler) keys(c *gin.Context) {
	v, e := h.service.ListKeys(c.Request.Context(), c.Query("id"))
	if e != nil {
		writeUserError(c, e)
		return
	}
	noStore(c)
	c.JSON(200, gin.H{"data": v})
}
func (h *Handler) wallet(c *gin.Context) {
	v, e := h.service.Wallet(c.Request.Context(), c.Query("id"))
	if e != nil {
		writeUserError(c, e)
		return
	}
	noStore(c)
	c.JSON(http.StatusOK, gin.H{"data": v})
}
func (h *Handler) walletTransactions(c *gin.Context) {
	limit, e := queryInt(c.Query("limit"), 20)
	if e != nil {
		writeUserError(c, e)
		return
	}
	v, e := h.service.WalletTransactions(c.Request.Context(), c.Query("id"), c.Query("cursor"), limit)
	if e != nil {
		writeUserError(c, e)
		return
	}
	noStore(c)
	c.JSON(http.StatusOK, gin.H{"data": v})
}
func (h *Handler) adjustWallet(c *gin.Context) {
	var b struct {
		ID     string `json:"id"`
		Amount string `json:"amount"`
		Reason string `json:"reason"`
	}
	if c.ShouldBindJSON(&b) != nil {
		writeUserError(c, ErrValidation)
		return
	}
	v, e := h.service.AdjustWallet(c.Request.Context(), actor(c), b.ID, b.Amount, b.Reason, c.GetHeader("X-Idempotency-Key"))
	if e != nil {
		writeUserError(c, e)
		return
	}
	noStore(c)
	c.JSON(http.StatusOK, gin.H{"data": v})
}
func (h *Handler) status(c *gin.Context) {
	var b struct {
		ID       string `json:"id"`
		Expected int64  `json:"expected_token_version"`
		Status   string `json:"status"`
		Reason   string `json:"reason"`
	}
	if c.ShouldBindJSON(&b) != nil {
		writeUserError(c, ErrValidation)
		return
	}
	v, e := h.service.ChangeStatus(c.Request.Context(), actor(c), b.ID, b.Expected, b.Status, b.Reason)
	if e != nil {
		writeUserError(c, e)
		return
	}
	noStore(c)
	c.JSON(200, gin.H{"data": v})
}
func (h *Handler) role(c *gin.Context) {
	var b struct {
		ID       string `json:"id"`
		Expected int64  `json:"expected_token_version"`
		Role     string `json:"role"`
		Reason   string `json:"reason"`
	}
	if c.ShouldBindJSON(&b) != nil {
		writeUserError(c, ErrValidation)
		return
	}
	v, e := h.service.ChangeRole(c.Request.Context(), actor(c), b.ID, b.Expected, b.Role, b.Reason)
	if e != nil {
		writeUserError(c, e)
		return
	}
	noStore(c)
	c.JSON(200, gin.H{"data": v})
}
func (h *Handler) logout(c *gin.Context) {
	var b struct {
		ID       string `json:"id"`
		Expected int64  `json:"expected_token_version"`
		Reason   string `json:"reason"`
	}
	if c.ShouldBindJSON(&b) != nil {
		writeUserError(c, ErrValidation)
		return
	}
	v, e := h.service.ForceLogout(c.Request.Context(), actor(c), b.ID, b.Expected, b.Reason)
	if e != nil {
		writeUserError(c, e)
		return
	}
	noStore(c)
	c.JSON(200, gin.H{"data": v})
}
func (h *Handler) revokeKey(c *gin.Context) {
	var b struct {
		UserID string `json:"user_id"`
		KeyID  string `json:"key_id"`
	}
	if c.ShouldBindJSON(&b) != nil {
		writeUserError(c, ErrValidation)
		return
	}
	v, e := h.service.RevokeKey(c.Request.Context(), actor(c), b.UserID, b.KeyID)
	if e != nil {
		writeUserError(c, e)
		return
	}
	noStore(c)
	c.JSON(http.StatusAccepted, gin.H{"data": v})
}
func actor(c *gin.Context) Actor {
	a := Actor{RequestID: c.GetString("request_id"), IP: c.ClientIP()}
	raw, ok := c.Get("admin_principal")
	if !ok {
		return a
	}
	p, ok := raw.(adminauth.Principal)
	if ok {
		a.UserID, a.Role, a.Assurance = p.UserID, p.Role, string(p.Assurance)
	}
	return a
}
func queryInt(raw string, fallback int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	v, e := strconv.Atoi(raw)
	if e != nil || v <= 0 {
		return 0, ErrValidation
	}
	return v, nil
}
func noStore(c *gin.Context) { c.Header("Cache-Control", "no-store") }
func writeUserError(c *gin.Context, e error) {
	status, code, msg := 500, "INTERNAL_ERROR", "用户管理服务暂时不可用"
	switch {
	case errors.Is(e, wallet.ErrNotFound):
		status, code, msg = 404, "WALLET_NOT_FOUND", "该账户尚未建立业务钱包"
	case errors.Is(e, ErrValidation), errors.Is(e, apikey.ErrValidation):
		status, code, msg = 400, "VALIDATION_ERROR", "请检查用户管理输入"
	case errors.Is(e, ErrForbidden):
		status, code, msg = 403, "FORBIDDEN", "当前管理员无权执行该操作"
	case errors.Is(e, ErrNotFound), errors.Is(e, apikey.ErrNotFound):
		status, code, msg = 404, "USER_NOT_FOUND", "用户或 API Key 不存在"
	case errors.Is(e, ErrConflict), errors.Is(e, apikey.ErrConflict):
		status, code, msg = 409, "VERSION_CONFLICT", "用户或 API Key 状态已变化，请刷新后重试"
	case errors.Is(e, wallet.ErrInsufficientBalance):
		status, code, msg = 409, "INSUFFICIENT_BALANCE", "钱包调整不能产生负余额"
	case errors.Is(e, wallet.ErrIdempotencyConflict), errors.Is(e, wallet.ErrConcurrentUpdate):
		status, code, msg = 409, "WALLET_CONFLICT", "钱包状态或幂等业务单号已变化"
	}
	if status == 500 {
		_ = c.Error(e)
	}
	noStore(c)
	c.JSON(status, gin.H{"code": code, "message": msg})
}
