package auth

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/captcha"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
	"github.com/gin-gonic/gin"
)

type Handler struct {
	service *Service
	captcha captcha.Provider
}

func NewHandler(service *Service, provider captcha.Provider) *Handler {
	if provider == nil {
		provider = captcha.DisabledProvider{}
	}
	return &Handler{service: service, captcha: provider}
}

type credentialsRequest struct {
	Email            string `json:"email" binding:"required,email"`
	Password         string `json:"password" binding:"required"`
	VerificationCode string `json:"verification_code"`
	ReferralCode     string `json:"referral_code"`
	CaptchaToken     string `json:"captcha_token"`
}
type emailRequest struct {
	Email        string `json:"email" binding:"required,email"`
	CaptchaToken string `json:"captcha_token"`
}
type resetPasswordRequest struct {
	Token       string `json:"token" binding:"required"`
	NewPassword string `json:"new_password" binding:"required"`
}
type refreshRequest struct {
	RefreshToken string `json:"refresh_token" binding:"required"`
}
type changePasswordRequest struct {
	CurrentPassword string `json:"current_password" binding:"required"`
	NewPassword     string `json:"new_password" binding:"required"`
}

func (h *Handler) RegisterRoutes(router *gin.RouterGroup) {
	router.POST("/registration-code", h.sendRegistrationCode)
	router.POST("/register", h.register)
	router.POST("/login", h.login)
	router.POST("/refresh", h.refresh)
	router.POST("/logout", h.logout)
	router.GET("/wechat/start", h.wechatStart)
	router.GET("/wechat/callback", h.wechatCallback)
	router.POST("/forgot-password", h.forgotPassword)
	router.POST("/reset-password", h.resetPassword)
	router.GET("/me", h.RequireUser(), h.me)
	router.PATCH("/password", h.RequireUser(), h.changePassword)
}

func (h *Handler) wechatStart(c *gin.Context) {
	state, err := h.service.WeChatStart(c.Query("return"))
	if err != nil {
		writeError(c, err)
		return
	}
	redirect := strings.TrimSpace(os.Getenv("WECHAT_REDIRECT_URI"))
	appID := strings.TrimSpace(os.Getenv("WECHAT_APP_ID"))
	if redirect == "" || appID == "" {
		writeError(c, ErrOAuthUnavailable)
		return
	}
	u := "https://open.weixin.qq.com/connect/qrconnect?appid=" + url.QueryEscape(appID) + "&redirect_uri=" + url.QueryEscape(redirect) + "&response_type=code&scope=snsapi_login&state=" + url.QueryEscape(state) + "#wechat_redirect"
	c.JSON(http.StatusOK, gin.H{"url": u})
}

func (h *Handler) wechatCallback(c *gin.Context) {
	pair, returnPath, err := h.service.WeChatLogin(c.Request.Context(), c.Query("state"), c.Query("code"))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"return_path": returnPath, "tokens": pair})
}

func (h *Handler) sendRegistrationCode(c *gin.Context) {
	c.Set("log_event", "auth.registration_code")
	var input emailRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, ErrValidation)
		return
	}
	request := requestContext(c)
	if err := h.verifyCaptcha(c, input.CaptchaToken, "register", &request); err != nil {
		writeError(c, err)
		return
	}
	if err := h.service.SendRegistrationCodeWithContext(c.Request.Context(), request, input.Email); err != nil {
		writeError(c, err)
		return
	}
	c.Set("business_code", "EMAIL_VERIFICATION_SENT")
	c.JSON(http.StatusAccepted, gin.H{"message": "验证码邮件已发送"})
}

func (h *Handler) register(c *gin.Context) {
	c.Set("log_event", "auth.register")
	var input credentialsRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, ErrValidation)
		return
	}
	request := requestContext(c)
	if err := h.verifyCaptcha(c, input.CaptchaToken, "register", &request); err != nil {
		writeError(c, err)
		return
	}
	pair, err := h.service.RegisterWithReferralCode(c.Request.Context(), request, input.Email, input.Password, input.VerificationCode, input.ReferralCode)
	if err != nil {
		writeError(c, err)
		return
	}
	c.Set("business_code", "REGISTER_SUCCEEDED")
	c.Set("user_id", pair.User.ID)
	c.JSON(http.StatusCreated, pair)
}
func (h *Handler) login(c *gin.Context) {
	c.Set("log_event", "auth.login")
	var input credentialsRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, ErrInvalidCredentials)
		return
	}
	request := requestContext(c)
	if err := h.verifyCaptcha(c, input.CaptchaToken, "login", &request); err != nil {
		writeError(c, err)
		return
	}
	pair, err := h.service.LoginWithContext(c.Request.Context(), request, input.Email, input.Password)
	if err != nil {
		writeError(c, err)
		return
	}
	c.Set("business_code", "LOGIN_SUCCEEDED")
	c.Set("user_id", pair.User.ID)
	c.JSON(http.StatusOK, pair)
}
func (h *Handler) refresh(c *gin.Context) {
	var input refreshRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, ErrInvalidToken)
		return
	}
	pair, err := h.service.Refresh(c.Request.Context(), input.RefreshToken)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, pair)
}
func (h *Handler) logout(c *gin.Context) {
	var input refreshRequest
	if c.ShouldBindJSON(&input) == nil {
		h.service.Logout(c.Request.Context(), input.RefreshToken)
	}
	c.Status(http.StatusNoContent)
}
func (h *Handler) forgotPassword(c *gin.Context) {
	c.Set("log_event", "auth.password_reset_request")
	var input emailRequest
	if err := c.ShouldBindJSON(&input); err == nil {
		request := requestContext(c)
		if err := h.service.RequestPasswordResetWithContext(c.Request.Context(), request, input.Email); err != nil {
			writeError(c, err)
			return
		}
	}
	c.Set("business_code", "PASSWORD_RESET_REQUEST_ACCEPTED")
	c.JSON(http.StatusAccepted, gin.H{"message": "如果该邮箱已注册，重置邮件将很快送达"})
}

func (h *Handler) resetPassword(c *gin.Context) {
	c.Set("log_event", "auth.password_reset")
	var input resetPasswordRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, ErrInvalidResetToken)
		return
	}
	if err := h.service.ResetPassword(c.Request.Context(), input.Token, input.NewPassword); err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "密码已重置，请使用新密码登录"})
}

func (h *Handler) changePassword(c *gin.Context) {
	c.Set("log_event", "auth.password_change")
	user, ok := UserFromContext(c)
	if !ok {
		writeError(c, ErrInvalidToken)
		return
	}
	var input changePasswordRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, ErrValidation)
		return
	}
	if err := h.service.ChangePassword(c.Request.Context(), user.ID, input.CurrentPassword, input.NewPassword); err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "密码已更新，请重新登录"})
}

func (h *Handler) me(c *gin.Context) {
	value, _ := c.Get("auth_user")
	c.JSON(http.StatusOK, gin.H{"user": value})
}
func (h *Handler) RequireUser() gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			writeError(c, ErrInvalidToken)
			c.Abort()
			return
		}
		user, err := h.service.Authenticate(c.Request.Context(), strings.TrimSpace(strings.TrimPrefix(header, "Bearer ")))
		if err != nil {
			writeError(c, err)
			c.Abort()
			return
		}
		c.Set("auth_user", user)
		c.Set("user_id", user.ID)
		c.Set("user_role", user.Role)
		c.Next()
	}
}
func UserFromContext(c *gin.Context) (User, bool) {
	value, ok := c.Get("auth_user")
	if !ok {
		return User{}, false
	}
	user, ok := value.(User)
	return user, ok
}

func (h *Handler) verifyCaptcha(c *gin.Context, token, action string, request *risk.RequestContext) error {
	if strings.TrimSpace(token) == "" {
		return nil
	}
	if len(token) > 4096 {
		return ErrCaptchaRequired
	}
	if err := h.captcha.Verify(c.Request.Context(), token, request.IP, action, request.RequestID); err != nil {
		return ErrCaptchaRequired
	}
	request.CaptchaVerified = true
	return nil
}

func requestContext(c *gin.Context) risk.RequestContext {
	requestID := strings.TrimSpace(c.GetString("request_id"))
	if requestID == "" {
		requestID = strings.TrimSpace(c.GetHeader("X-Request-ID"))
	}
	if len(requestID) > 64 {
		requestID = requestID[:64]
	}
	ip := c.ClientIP()
	if value := strings.TrimSpace(c.GetString("client_ip")); value != "" {
		ip = value
	}
	userAgent := c.GetHeader("User-Agent")
	if value, ok := c.Get("client_user_agent"); ok {
		if text, valid := value.(string); valid {
			userAgent = text
		}
	}
	deviceID := strings.TrimSpace(c.GetHeader("X-Una-Device-ID"))
	if value, ok := c.Get("client_device_id"); ok {
		if text, valid := value.(string); valid {
			deviceID = strings.TrimSpace(text)
		}
	}
	if len(deviceID) > 256 {
		deviceID = ""
	}
	return risk.RequestContext{RequestID: requestID, IP: ip, UserAgent: userAgent, DeviceID: deviceID}
}

func writeError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "INTERNAL_ERROR", "服务暂时不可用"
	switch {
	case errors.Is(err, ErrEmailDomainNotAllowed):
		status, code, message = http.StatusForbidden, "EMAIL_DOMAIN_NOT_ALLOWED", "该邮箱域名暂不支持注册"
	case errors.Is(err, ErrEmailExists):
		status, code, message = http.StatusConflict, "EMAIL_EXISTS", "该邮箱已注册"
	case errors.Is(err, ErrInvalidCredentials):
		status, code, message = http.StatusUnauthorized, "INVALID_CREDENTIALS", "邮箱或密码错误"
	case errors.Is(err, ErrInvalidCurrentPassword):
		status, code, message = http.StatusBadRequest, "INVALID_CURRENT_PASSWORD", "当前密码不正确"
	case errors.Is(err, ErrPasswordUnchanged):
		status, code, message = http.StatusBadRequest, "PASSWORD_UNCHANGED", "新密码不能与当前密码相同"
	case errors.Is(err, ErrPasswordPolicy):
		status, code, message = http.StatusBadRequest, "PASSWORD_POLICY_VIOLATION", "密码需为 8–128 个字符，且至少包含字母和数字"
	case errors.Is(err, ErrUserInactive):
		status, code, message = http.StatusForbidden, "USER_INACTIVE", "账号当前不可用"
	case errors.Is(err, ErrRefreshReused):
		status, code, message = http.StatusUnauthorized, "REFRESH_TOKEN_REUSED", "登录状态异常，请重新登录"
	case errors.Is(err, ErrInvalidToken):
		status, code, message = http.StatusUnauthorized, "INVALID_TOKEN", "登录已过期，请重新登录"
	case errors.Is(err, ErrVerificationRequired):
		status, code, message = http.StatusBadRequest, "VERIFICATION_REQUIRED", "请输入邮箱验证码"
	case errors.Is(err, ErrInvalidVerifyCode):
		status, code, message = http.StatusBadRequest, "INVALID_VERIFICATION_CODE", "验证码错误或已过期"
	case errors.Is(err, ErrVerifyCodeLocked):
		status, code, message = http.StatusTooManyRequests, "VERIFICATION_CODE_LOCKED", "验证码尝试次数过多，请重新获取"
	case errors.Is(err, ErrRateLimited):
		status, code, message = http.StatusTooManyRequests, "RATE_LIMITED", "操作过于频繁，请稍后再试"
	case errors.Is(err, ErrRiskBlocked):
		status, code, message = http.StatusTooManyRequests, "RISK_BLOCKED", "请求过于频繁，请稍后再试"
	case errors.Is(err, ErrRiskReviewRequired):
		status, code, message = http.StatusForbidden, "RISK_REVIEW_REQUIRED", "请求需要进一步审核"
	case errors.Is(err, ErrCaptchaRequired):
		status, code, message = http.StatusForbidden, "CAPTCHA_REQUIRED", "请先完成安全验证"
	case errors.Is(err, ErrLoginFrozen):
		status, code, message = http.StatusTooManyRequests, "LOGIN_TEMPORARILY_FROZEN", "登录尝试过多，请稍后再试"
	case errors.Is(err, ErrInvalidResetToken):
		status, code, message = http.StatusBadRequest, "INVALID_RESET_TOKEN", "重置链接无效或已过期"
	case errors.Is(err, ErrEmailDeliveryUnavailable):
		status, code, message = http.StatusServiceUnavailable, "EMAIL_DELIVERY_UNAVAILABLE", "验证码发送失败，请稍后重试"
	case errors.Is(err, ErrEmailNotConfigured):
		status, code, message = http.StatusServiceUnavailable, "EMAIL_NOT_CONFIGURED", "邮件服务暂不可用"
	case errors.Is(err, ErrOAuthState):
		status, code, message = http.StatusBadRequest, "OAUTH_STATE_INVALID", "登录链接已失效，请重新扫码"
	case errors.Is(err, ErrOAuthUnavailable):
		status, code, message = http.StatusServiceUnavailable, "OAUTH_UNAVAILABLE", "微信登录暂不可用"
	case errors.Is(err, ErrWeChatUnionIDRequired):
		status, code, message = http.StatusBadRequest, "WECHAT_UNIONID_REQUIRED", "微信账号未提供统一身份标识，暂无法登录"
	case errors.Is(err, ErrValidation):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", err.Error()
	}
	c.Set("business_code", code)
	c.JSON(status, gin.H{"code": code, "message": message})
}
