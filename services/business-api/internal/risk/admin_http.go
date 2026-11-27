package risk

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/gin-gonic/gin"
)

type AdminHandler struct{ service *AdminService }

func NewAdminHandler(service *AdminService) *AdminHandler { return &AdminHandler{service: service} }

func (h *AdminHandler) RegisterRoutes(router *gin.RouterGroup, read, write gin.HandlerFunc) {
	router.GET("/risk/events", read, h.list)
	router.POST("/risk/events/action", write, h.apply)
}

func (h *AdminHandler) list(c *gin.Context) {
	limit, err := strconv.Atoi(defaultString(c.Query("limit"), "50"))
	if err != nil {
		writeRiskAdminError(c, ErrAdminValidation)
		return
	}
	items, err := h.service.List(c.Request.Context(), EventQuery{Status: EventStatus(c.Query("status")), RiskLevel: c.Query("risk_level"), AssignedTo: c.Query("assigned_to"), Limit: limit})
	if err != nil {
		writeRiskAdminError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": items})
}

func (h *AdminHandler) apply(c *gin.Context) {
	var body struct {
		ID              int64          `json:"id"`
		ExpectedVersion uint64         `json:"expected_version"`
		Action          EventAction    `json:"action"`
		AssigneeID      string         `json:"assignee_id"`
		Reason          string         `json:"reason"`
		Resolution      map[string]any `json:"resolution"`
	}
	if c.ShouldBindJSON(&body) != nil {
		writeRiskAdminError(c, ErrAdminValidation)
		return
	}
	value, _ := c.Get("admin_principal")
	principal, ok := value.(adminauth.Principal)
	if !ok {
		writeRiskAdminError(c, ErrAdminForbidden)
		return
	}
	value, err := h.service.Apply(c.Request.Context(), EventCommand{EventID: body.ID, ExpectedVersion: body.ExpectedVersion, Action: body.Action, AssigneeID: body.AssigneeID, Reason: body.Reason, Resolution: body.Resolution, Actor: AdminActor{UserID: principal.UserID, Role: principal.Role, Assurance: string(principal.Assurance), RequestID: c.GetString("request_id"), IP: adminClientIP(c)}})
	if err != nil {
		writeRiskAdminError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": value})
}

func writeRiskAdminError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "INTERNAL_ERROR", "风控管理服务暂时不可用"
	switch {
	case errors.Is(err, ErrAdminValidation):
		status, code, message = http.StatusBadRequest, "VALIDATION_ERROR", "风险处置参数不正确"
	case errors.Is(err, ErrAdminForbidden):
		status, code, message = http.StatusForbidden, "FORBIDDEN", "权限不足"
	case errors.Is(err, ErrEventNotFound):
		status, code, message = http.StatusNotFound, "RISK_EVENT_NOT_FOUND", "风险事件不存在"
	case errors.Is(err, ErrEventConflict):
		status, code, message = http.StatusConflict, "RISK_EVENT_CONFLICT", "风险事件已被其他管理员更新"
	case errors.Is(err, ErrInvalidEventMove):
		status, code, message = http.StatusConflict, "INVALID_RISK_EVENT_TRANSITION", "当前状态不允许此处置动作"
	}
	c.JSON(status, gin.H{"code": code, "message": message})
}

func adminClientIP(c *gin.Context) string {
	if value := strings.TrimSpace(c.GetString("client_ip")); value != "" {
		return value
	}
	return c.ClientIP()
}
func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
