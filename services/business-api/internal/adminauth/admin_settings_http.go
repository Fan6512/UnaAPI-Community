package adminauth

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

type AdminSettingsHandler struct{ service *AdminSettingsService }

func NewAdminSettingsHandler(service *AdminSettingsService) *AdminSettingsHandler {
	return &AdminSettingsHandler{service: service}
}
func (h *AdminSettingsHandler) RegisterRoutes(router *gin.RouterGroup, read, write gin.HandlerFunc) {
	router.GET("/settings/admins", read, h.list)
	router.POST("/settings/admins", write, h.create)
	router.PATCH("/settings/admins", write, h.mutate)
	router.POST("/settings/password", write, h.password)
	router.POST("/settings/recovery-codes/rotate", write, h.rotateRecovery)
	router.POST("/settings/mfa/reset", write, h.resetMFA)
	router.GET("/settings/admin-permissions", read, h.listPermissions)
	router.PUT("/settings/admin-permissions", write, h.replacePermissions)
}
func (h *AdminSettingsHandler) listPermissions(c *gin.Context) {
	id := strings.TrimSpace(c.Query("admin_id"))
	repository, ok := h.service.repository.(PermissionRepository)
	if !ok || len(id) != 32 {
		writeSettingsError(c, ErrAdminSettingsValidation)
		return
	}
	items, err := repository.ListPermissions(c.Request.Context(), id)
	if err != nil {
		writeSettingsError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items})
}
func (h *AdminSettingsHandler) replacePermissions(c *gin.Context) {
	var body struct {
		AdminID     string       `json:"admin_id"`
		Permissions []Permission `json:"permissions"`
		Reason      string       `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeSettingsError(c, ErrAdminSettingsValidation)
		return
	}
	items, err := h.service.ReplacePermissions(c.Request.Context(), settingsActor(c), body.AdminID, body.Reason, body.Permissions)
	if err != nil {
		writeSettingsError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items})
}
func (h *AdminSettingsHandler) list(c *gin.Context) {
	items, err := h.service.List(c.Request.Context())
	if err != nil {
		writeSettingsError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": items})
}
func (h *AdminSettingsHandler) create(c *gin.Context) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Role     string `json:"role"`
		Reason   string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeSettingsError(c, ErrPasswordPolicy)
		return
	}
	value, err := h.service.Create(c.Request.Context(), settingsActor(c), body.Email, body.Password, body.Role, body.Reason)
	if err != nil {
		writeSettingsError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": value})
}
func (h *AdminSettingsHandler) mutate(c *gin.Context) {
	var body struct {
		ID                   string `json:"id"`
		ExpectedTokenVersion int64  `json:"expected_token_version"`
		Role                 string `json:"role"`
		Status               string `json:"status"`
		Reason               string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeSettingsError(c, ErrAdminAccountConflict)
		return
	}
	value, err := h.service.Mutate(c.Request.Context(), settingsActor(c), body.ID, body.ExpectedTokenVersion, body.Role, body.Status, body.Reason)
	if err != nil {
		writeSettingsError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": value})
}
func (h *AdminSettingsHandler) password(c *gin.Context) {
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
		Reason          string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeSettingsError(c, ErrPasswordPolicy)
		return
	}
	value, err := h.service.ChangePassword(c.Request.Context(), settingsActor(c), body.CurrentPassword, body.NewPassword, body.Reason)
	if err != nil {
		writeSettingsError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": value, "session_invalidated": true})
}
func (h *AdminSettingsHandler) rotateRecovery(c *gin.Context) {
	var body struct {
		Reason string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeSettingsError(c, ErrForbidden)
		return
	}
	codes, value, err := h.service.RotateRecovery(c.Request.Context(), settingsActor(c), body.Reason)
	if err != nil {
		writeSettingsError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": value, "recovery_codes": codes, "session_invalidated": true})
}
func (h *AdminSettingsHandler) resetMFA(c *gin.Context) {
	var body struct {
		ID                   string `json:"id"`
		ExpectedTokenVersion int64  `json:"expected_token_version"`
		ExpectedMFAVersion   uint64 `json:"expected_mfa_version"`
		Reason               string `json:"reason"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeSettingsError(c, ErrMFAConflict)
		return
	}
	value, err := h.service.ResetMFA(c.Request.Context(), settingsActor(c), body.ID, body.ExpectedTokenVersion, body.ExpectedMFAVersion, body.Reason)
	if err != nil {
		writeSettingsError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": value, "session_invalidated": true})
}
func settingsActor(c *gin.Context) SettingsActor {
	principal, ok := c.MustGet("admin_principal").(Principal)
	if !ok {
		return SettingsActor{}
	}
	ip := strings.TrimSpace(c.GetString("client_ip"))
	if ip == "" {
		ip = c.ClientIP()
	}
	return SettingsActor{UserID: principal.UserID, Role: principal.Role, Assurance: string(principal.Assurance), RequestID: c.GetString("request_id"), IP: ip}
}
func writeSettingsError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "INTERNAL_ERROR", "管理员设置服务暂时不可用"
	switch {
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrSelfMutation):
		status, code, message = http.StatusForbidden, "FORBIDDEN", "此管理员操作不被允许"
	case errors.Is(err, ErrInvalidCredentials):
		status, code, message = http.StatusUnauthorized, "INVALID_CREDENTIALS", "当前密码不正确"
	case errors.Is(err, ErrAdminSettingsValidation):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", "管理员设置参数不正确"
	case errors.Is(err, ErrPasswordPolicy):
		status, code, message = http.StatusBadRequest, "PASSWORD_POLICY_VIOLATION", "密码至少 12 位且包含字母和数字"
	case errors.Is(err, ErrAdminAccountNotFound):
		status, code, message = http.StatusNotFound, "ADMIN_ACCOUNT_NOT_FOUND", "管理员账户不存在"
	case errors.Is(err, ErrAdminEmailConflict):
		status, code, message = http.StatusConflict, "ADMIN_EMAIL_CONFLICT", "管理员邮箱已存在"
	case errors.Is(err, ErrAdminAccountConflict), errors.Is(err, ErrMFAConflict):
		status, code, message = http.StatusConflict, "ADMIN_ACCOUNT_CONFLICT", "管理员安全状态已更新，请刷新后重试"
	case errors.Is(err, ErrLastActiveAdmin):
		status, code, message = http.StatusConflict, "LAST_ACTIVE_ADMIN", "最后一个 active admin 不能停用或降级"
	case errors.Is(err, ErrMFANotConfigured):
		status, code, message = http.StatusConflict, "MFA_NOT_CONFIGURED", "目标管理员尚未启用 MFA"
	}
	c.JSON(status, gin.H{"code": code, "message": message})
}
