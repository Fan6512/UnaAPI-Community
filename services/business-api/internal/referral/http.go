package referral

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/gin-gonic/gin"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

type markAgentRequest struct {
	Reason string `json:"reason"`
}

type pauseAgentRequest struct {
	Reason string `json:"reason"`
}
type createRuleRequest struct {
	Version                  string       `json:"version"`
	UserRebateRateBPS        int          `json:"user_rebate_rate_bps"`
	AgentRebateRateBPS       int          `json:"agent_rebate_rate_bps"`
	PromoMaxDiscountBPS      int          `json:"promo_max_discount_bps"`
	WithdrawMinAmount        string       `json:"withdraw_min_amount"`
	DefaultPayoutMethod      PayoutMethod `json:"default_payout_method"`
	SettlementDelayDays      int          `json:"settlement_delay_days"`
	DailyWithdrawCountLimit  int          `json:"daily_withdraw_count_limit"`
	DailyWithdrawAmountLimit string       `json:"daily_withdraw_amount_limit"`
	ManualReviewThreshold    string       `json:"manual_review_threshold"`
	EffectiveFrom            time.Time    `json:"effective_from"`
}

func (h *Handler) RegisterRoutes(router *gin.RouterGroup, auth gin.HandlerFunc) {
	user := router.Group("/referral")
	user.Use(auth, h.requireUser())
	user.GET("/me", h.me)
	user.GET("/daily-settlements", h.dailySettlements)
	user.GET("/ledger/commission", h.commissionLedger)

	agent := router.Group("/agent")
	agent.Use(auth, h.requireUser())
	agent.POST("/withdrawals", h.retiredCommissionWithdrawal)
	agent.GET("/withdrawals", h.listWithdrawals)
}

func (h *Handler) RegisterAdminRoutes(router *gin.RouterGroup, read, write gin.HandlerFunc) {
	admin := router.Group("/referral")
	admin.Use(read)
	admin.POST("/profiles/:user_id/mark-agent", write, h.markAgent)
	admin.GET("/profiles", h.adminProfiles)
	admin.GET("/audit-logs", h.adminAuditLogs)
	admin.POST("/profiles/:user_id/pause", write, h.pauseAgent)
	admin.POST("/profiles/:user_id/resume", write, h.resumeAgent)
	admin.POST("/withdrawals/:id/approve", write, h.retiredCommissionWithdrawal)
	admin.POST("/withdrawals/:id/reject", write, h.retiredCommissionWithdrawal)
	admin.POST("/withdrawals/:id/mark-paid", write, h.retiredCommissionWithdrawal)
	admin.GET("/withdrawals", h.adminWithdrawals)
	admin.GET("/rules", h.adminRules)
	admin.POST("/rules", write, h.createRule)
	admin.POST("/rules/:version/publish", write, h.publishRule)
	admin.POST("/rules/:version/retire", write, h.retireRule)
	admin.GET("/risk-events", h.adminRiskEvents)
	admin.POST("/risk-events/:id/release", write, h.releaseRiskEvent)
	admin.POST("/risk-events/:id/hold", write, h.holdRiskEvent)
	admin.POST("/risk-events/:id/reject", write, h.rejectRiskEvent)
	admin.POST("/withdrawals/:id/recovery", write, h.retiredCommissionWithdrawal)
}

// Admin session reads preserve the retired commission withdrawal write boundary.
func (h *Handler) RegisterAdminReadRoutes(router *gin.RouterGroup, read gin.HandlerFunc) {
	router.GET("/agents", read, h.adminProfiles)
	router.GET("/withdrawals", read, h.adminWithdrawals)
}

func (h *Handler) dailySettlements(c *gin.Context) {
	limit := 0
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			writeError(c, ErrInvalidArgument)
			return
		}
		limit = parsed
	}
	page, err := h.service.ListDailySettlements(c.Request.Context(), c.GetString("user_id"), c.Query("cursor"), limit)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, page)
}

func ledgerPage(c *gin.Context) (LedgerPage, error) {
	page := LedgerPage{}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil {
			return page, ErrInvalidArgument
		}
		page.Limit = value
	}
	if raw := strings.TrimSpace(c.Query("offset")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil {
			return page, ErrInvalidArgument
		}
		page.Offset = value
	}
	return page, nil
}

func (h *Handler) commissionLedger(c *gin.Context) {
	page, err := ledgerPage(c)
	if err != nil {
		writeError(c, err)
		return
	}
	items, err := h.service.CommissionLedger(c.Request.Context(), c.GetString("user_id"), page)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"entries": items})
}

func (h *Handler) me(c *gin.Context) {
	userID := strings.TrimSpace(c.GetString("user_id"))
	if userID == "" {
		writeError(c, ErrInvalidArgument)
		return
	}
	overview, err := h.service.GetOverview(c.Request.Context(), userID)
	if err != nil {
		writeError(c, err)
		return
	}
	// 推广余额由钱包域拥有；commission_account 仅兼容历史读取。
	view, err := publicOverview(overview)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (h *Handler) markAgent(c *gin.Context) {
	actorID := strings.TrimSpace(adminActorID(c))
	targetID := strings.TrimSpace(c.Param("user_id"))
	var input markAgentRequest
	if err := c.ShouldBindJSON(&input); err != nil && !errors.Is(err, io.EOF) {
		writeError(c, ErrInvalidArgument)
		return
	}
	profile, err := h.service.MarkAgent(c.Request.Context(), targetID, actorID, input.Reason, time.Now().UTC())
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"profile": profile})
}

func (h *Handler) retiredCommissionWithdrawal(c *gin.Context) {
	c.JSON(http.StatusGone, gin.H{
		"code":    "COMMISSION_WITHDRAWAL_RETIRED",
		"message": "旧佣金提现写入口已退休，请使用钱包出账流程",
	})
}

func (h *Handler) listWithdrawals(c *gin.Context) {
	userID := strings.TrimSpace(c.GetString("user_id"))
	withdrawals, err := h.service.ListWithdrawalsByUser(c.Request.Context(), userID)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"withdrawals": withdrawals})
}

func (h *Handler) adminWithdrawals(c *gin.Context) {
	page, err := ledgerPage(c)
	if err != nil {
		writeError(c, err)
		return
	}
	items, err := h.service.AdminWithdrawals(c.Request.Context(), AdminWithdrawalFilter{Status: strings.TrimSpace(c.Query("status")), LedgerPage: page})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"withdrawals": items})
}
func (h *Handler) adminProfiles(c *gin.Context) {
	page, err := ledgerPage(c)
	if err != nil {
		writeError(c, err)
		return
	}
	items, err := h.service.AdminProfiles(c.Request.Context(), ProfileFilter{Role: strings.TrimSpace(c.Query("role")), AgentStatus: strings.TrimSpace(c.Query("agent_status")), LedgerPage: page})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"profiles": items})
}
func (h *Handler) adminAuditLogs(c *gin.Context) {
	page, err := ledgerPage(c)
	if err != nil {
		writeError(c, err)
		return
	}
	items, err := h.service.AdminAuditLogs(c.Request.Context(), AuditLogFilter{TargetType: strings.TrimSpace(c.Query("target_type")), TargetID: strings.TrimSpace(c.Query("target_id")), Action: strings.TrimSpace(c.Query("action")), LedgerPage: page})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"audit_logs": items})
}
func (h *Handler) pauseAgent(c *gin.Context) {
	var in pauseAgentRequest
	if c.ShouldBindJSON(&in) != nil {
		writeError(c, ErrInvalidArgument)
		return
	}
	p, err := h.service.PauseAgent(c.Request.Context(), c.Param("user_id"), adminActorID(c), in.Reason, time.Now().UTC())
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"profile": p})
}
func (h *Handler) resumeAgent(c *gin.Context) {
	var in pauseAgentRequest
	if c.ShouldBindJSON(&in) != nil {
		writeError(c, ErrInvalidArgument)
		return
	}
	p, err := h.service.ResumeAgent(c.Request.Context(), c.Param("user_id"), adminActorID(c), in.Reason, time.Now().UTC())
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"profile": p})
}
func (h *Handler) adminRules(c *gin.Context) {
	page, err := ledgerPage(c)
	if err != nil {
		writeError(c, err)
		return
	}
	items, err := h.service.AdminRules(c.Request.Context(), strings.TrimSpace(c.Query("status")), page)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"rules": items})
}
func (h *Handler) createRule(c *gin.Context) {
	var in createRuleRequest
	if c.ShouldBindJSON(&in) != nil {
		writeError(c, ErrInvalidArgument)
		return
	}
	min, err := ParseAmount(in.WithdrawMinAmount)
	if err != nil && in.WithdrawMinAmount != "" {
		writeError(c, ErrInvalidArgument)
		return
	}
	daily, err := ParseAmount(in.DailyWithdrawAmountLimit)
	if err != nil && in.DailyWithdrawAmountLimit != "" {
		writeError(c, ErrInvalidArgument)
		return
	}
	threshold, err := ParseAmount(in.ManualReviewThreshold)
	if err != nil && in.ManualReviewThreshold != "" {
		writeError(c, ErrInvalidArgument)
		return
	}
	rule, err := h.service.CreateRule(c.Request.Context(), Rule{Version: strings.TrimSpace(in.Version), UserRebateRateBPS: in.UserRebateRateBPS, AgentRebateRateBPS: in.AgentRebateRateBPS, PromoMaxDiscountBPS: in.PromoMaxDiscountBPS, WithdrawMinAmount: min, DailyWithdrawAmountLimit: daily, ManualReviewThreshold: threshold, DefaultPayoutMethod: in.DefaultPayoutMethod, SettlementDelayDays: in.SettlementDelayDays, DailyWithdrawCountLimit: in.DailyWithdrawCountLimit, Status: RuleStatusDraft, EffectiveFrom: in.EffectiveFrom}, adminActorID(c))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"rule": rule})
}
func (h *Handler) publishRule(c *gin.Context) {
	rule, err := h.service.PublishRule(c.Request.Context(), c.Param("version"), adminActorID(c), time.Now().UTC())
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"rule": rule})
}
func (h *Handler) retireRule(c *gin.Context) {
	rule, err := h.service.RetireRule(c.Request.Context(), c.Param("version"), adminActorID(c), time.Now().UTC())
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"rule": rule})
}
func (h *Handler) adminRiskEvents(c *gin.Context) {
	page, err := ledgerPage(c)
	if err != nil {
		writeError(c, err)
		return
	}
	items, err := h.service.AdminRiskEvents(c.Request.Context(), RiskEventFilter{Status: strings.TrimSpace(c.Query("status")), TargetType: strings.TrimSpace(c.Query("target_type")), LedgerPage: page})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"risk_events": items})
}
func (h *Handler) resolveRiskEvent(c *gin.Context, action string) {
	var in pauseAgentRequest
	if c.ShouldBindJSON(&in) != nil {
		writeError(c, ErrInvalidArgument)
		return
	}
	event, err := h.service.ResolveRiskEvent(c.Request.Context(), c.Param("id"), action, adminActorID(c), in.Reason, time.Now().UTC())
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"risk_event": event})
}
func (h *Handler) releaseRiskEvent(c *gin.Context) { h.resolveRiskEvent(c, "release") }
func (h *Handler) holdRiskEvent(c *gin.Context)    { h.resolveRiskEvent(c, "hold") }
func (h *Handler) rejectRiskEvent(c *gin.Context)  { h.resolveRiskEvent(c, "reject") }
func (h *Handler) requireUser() gin.HandlerFunc {
	return func(c *gin.Context) {
		if strings.TrimSpace(c.GetString("user_id")) == "" {
			writeError(c, ErrNotFound)
			c.Abort()
			return
		}
		c.Next()
	}
}

func adminActorID(c *gin.Context) string {
	principal, _ := c.Get("admin_principal")
	actor, _ := principal.(adminauth.Principal)
	return actor.UserID
}

func writeError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "INTERNAL_ERROR", "服务暂时不可用"
	switch {
	case errors.Is(err, ErrInvalidCursor):
		status, code, message = http.StatusBadRequest, "INVALID_CURSOR", "分页游标无效"
	case errors.Is(err, ErrInvalidArgument):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", "参数不合法"
	case errors.Is(err, ErrPayeeProtectionUnavailable):
		status, code, message = http.StatusServiceUnavailable, "PAYEE_PROTECTION_UNAVAILABLE", "提现资料保护暂不可用"
	case errors.Is(err, ErrReferralCodeNotFound):
		status, code, message = http.StatusNotFound, "REFERRAL_CODE_NOT_FOUND", "邀请码不存在"
	case errors.Is(err, ErrAlreadyBound):
		status, code, message = http.StatusConflict, "REFERRAL_ALREADY_BOUND", "该用户已绑定邀请关系"
	case errors.Is(err, ErrSelfInvite):
		status, code, message = http.StatusBadRequest, "SELF_REFERRAL", "不能绑定自己的邀请码"
	case errors.Is(err, ErrNotFound):
		status, code, message = http.StatusUnauthorized, "INVALID_TOKEN", "登录已过期，请重新登录"
	case errors.Is(err, ErrForbidden):
		status, code, message = http.StatusForbidden, "FORBIDDEN", "无权限操作"
	case errors.Is(err, ErrNoActiveRule):
		status, code, message = http.StatusConflict, "REFERRAL_RULE_UNAVAILABLE", "当前返利规则不可用"
	case errors.Is(err, ErrInsufficientBalance):
		status, code, message = http.StatusConflict, "INSUFFICIENT_COMMISSION", "可提现佣金不足"
	case errors.Is(err, ErrInvalidStatus):
		status, code, message = http.StatusConflict, "INVALID_WITHDRAWAL_STATUS", "提现单状态不允许当前操作"
	}
	c.Set("business_code", code)
	c.JSON(status, gin.H{"code": code, "message": message})
}
