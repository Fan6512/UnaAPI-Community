package adminauth

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

type Handler struct {
	service     *Service
	permissions PermissionRepository
}

func NewHandler(service *Service, permissions ...PermissionRepository) *Handler {
	h := &Handler{service: service}
	if len(permissions) > 0 {
		h.permissions = permissions[0]
	}
	return h
}
func (h *Handler) RegisterRoutes(router *gin.RouterGroup) {
	router.Use(noStore())
	router.POST("/login", h.login)
	router.POST("/initial-password", h.initialPassword)
	router.POST("/mfa/enroll", h.enroll)
	router.POST("/mfa/confirm", h.confirm)
	router.POST("/mfa/verify", h.verify)
	router.POST("/refresh", h.refresh)
	router.POST("/logout", h.logout)
	router.POST("/step-up", h.Require("viewer", false), h.stepUp)
	router.GET("/me", h.Require("viewer", false), h.me)
}
func (h *Handler) Require(minimum string, stepUp bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw := strings.TrimSpace(strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer "))
		principal, err := h.service.Authenticate(c.Request.Context(), raw)
		if err != nil {
			writeAdminError(c, err)
			c.Abort()
			return
		}
		if !IsRoleAllowed(principal.Role, minimum) {
			writeAdminError(c, ErrForbidden)
			c.Abort()
			return
		}
		if stepUp && RequiresFreshStepUp(principal, h.service.now(), h.service.config.StepUpTTL) {
			c.JSON(http.StatusForbidden, gin.H{"code": "STEP_UP_REQUIRED", "message": "需要重新验证动态口令"})
			c.Abort()
			return
		}
		c.Set("admin_principal", principal)
		c.Next()
	}
}
func (h *Handler) RequirePermission(permission Permission) gin.HandlerFunc {
	return h.requirePermission(permission, false)
}
func (h *Handler) RequirePermissionStepUp(permission Permission) gin.HandlerFunc {
	return h.requirePermission(permission, true)
}
func (h *Handler) requirePermission(permission Permission, stepUp bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw := strings.TrimSpace(strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer "))
		principal, err := h.service.Authenticate(c.Request.Context(), raw)
		if err != nil {
			writeAdminError(c, err)
			c.Abort()
			return
		}
		if !HasPermission(c.Request.Context(), h.permissions, principal, permission) {
			writeAdminError(c, ErrForbidden)
			c.Abort()
			return
		}
		if stepUp && RequiresFreshStepUp(principal, h.service.now(), h.service.config.StepUpTTL) {
			c.JSON(http.StatusForbidden, gin.H{"code": "STEP_UP_REQUIRED", "message": "需要重新验证动态口令"})
			c.Abort()
			return
		}
		c.Set("admin_principal", principal)
		c.Next()
	}
}
func (h *Handler) login(c *gin.Context) {
	var body struct {
		Email    string `json:"email" binding:"required"`
		Password string `json:"password" binding:"required"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeAdminError(c, ErrInvalidCredentials)
		return
	}
	value, err := h.service.Login(c.Request.Context(), body.Email, body.Password)
	writeAdmin(c, value, err)
}
func (h *Handler) initialPassword(c *gin.Context) {
	var body struct {
		Challenge string `json:"challenge" binding:"required"`
		Password  string `json:"password" binding:"required"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeAdminError(c, ErrChallengeInvalid)
		return
	}
	value, err := h.service.ChangeInitialPassword(c.Request.Context(), body.Challenge, body.Password)
	writeAdmin(c, value, err)
}
func (h *Handler) enroll(c *gin.Context) {
	var body struct {
		Challenge string `json:"challenge" binding:"required"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeAdminError(c, ErrChallengeInvalid)
		return
	}
	value, err := h.service.BeginEnrollment(c.Request.Context(), body.Challenge)
	writeAdmin(c, value, err)
}
func (h *Handler) confirm(c *gin.Context) {
	var body struct {
		Challenge string `json:"challenge" binding:"required"`
		Code      string `json:"code" binding:"required"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeAdminError(c, ErrMFAInvalid)
		return
	}
	pair, codes, err := h.service.ConfirmEnrollment(c.Request.Context(), body.Challenge, body.Code)
	if err != nil {
		writeAdminError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"tokens": pair, "recovery_codes": codes})
}
func (h *Handler) verify(c *gin.Context) {
	var body struct {
		Challenge string `json:"challenge" binding:"required"`
		Code      string `json:"code" binding:"required"`
		Recovery  bool   `json:"recovery"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeAdminError(c, ErrMFAInvalid)
		return
	}
	value, err := h.service.VerifyMFA(c.Request.Context(), body.Challenge, body.Code, body.Recovery)
	writeAdmin(c, value, err)
}
func (h *Handler) refresh(c *gin.Context) {
	var body struct {
		RefreshToken string `json:"refresh_token" binding:"required"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeAdminError(c, ErrRefreshInvalid)
		return
	}
	value, err := h.service.Refresh(c.Request.Context(), body.RefreshToken)
	writeAdmin(c, value, err)
}
func (h *Handler) logout(c *gin.Context) {
	var body struct {
		RefreshToken string `json:"refresh_token"`
	}
	_ = c.ShouldBindJSON(&body)
	h.service.Logout(c.Request.Context(), body.RefreshToken)
	c.Status(http.StatusNoContent)
}
func (h *Handler) stepUp(c *gin.Context) {
	var body struct {
		Code string `json:"code" binding:"required"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeAdminError(c, ErrMFAInvalid)
		return
	}
	raw := strings.TrimSpace(strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer "))
	value, err := h.service.StepUp(c.Request.Context(), raw, body.Code)
	if err != nil {
		writeAdminError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"access_token": value, "token_type": "Bearer", "expires_in": int(h.service.config.AccessTTL.Seconds())})
}
func (h *Handler) me(c *gin.Context) {
	value, _ := c.Get("admin_principal")
	c.JSON(http.StatusOK, gin.H{"principal": value})
}
func writeAdmin(c *gin.Context, value any, err error) {
	if err != nil {
		writeAdminError(c, err)
		return
	}
	c.JSON(http.StatusOK, value)
}
func writeAdminError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "INTERNAL_ERROR", "服务暂时不可用"
	switch {
	case errors.Is(err, ErrInvalidCredentials):
		status, code, message = http.StatusUnauthorized, "INVALID_CREDENTIALS", "邮箱或密码错误"
	case errors.Is(err, ErrForbidden):
		status, code, message = http.StatusForbidden, "FORBIDDEN", "权限不足"
	case errors.Is(err, ErrPasswordPolicy):
		status, code, message = http.StatusBadRequest, "PASSWORD_POLICY_VIOLATION", "密码至少 12 位且包含字母和数字"
	case errors.Is(err, ErrChallengeInvalid), errors.Is(err, ErrChallengeConflict):
		status, code, message = http.StatusUnauthorized, "INVALID_CHALLENGE", "登录验证已过期"
	case errors.Is(err, ErrMFAInvalid), errors.Is(err, ErrMFAReplay), errors.Is(err, ErrRecoveryCodeUsed):
		status, code, message = http.StatusUnauthorized, "INVALID_MFA", "动态口令或恢复码无效"
	case errors.Is(err, ErrRefreshInvalid), errors.Is(err, ErrRefreshReused):
		status, code, message = http.StatusUnauthorized, "INVALID_ADMIN_SESSION", "管理会话已失效"
	}
	c.JSON(status, gin.H{"code": code, "message": message})
}
func noStore() gin.HandlerFunc {
	return func(c *gin.Context) { c.Header("Cache-Control", "no-store"); c.Header("Pragma", "no-cache"); c.Next() }
}
