package adminops

import (
	"errors"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/gin-gonic/gin"
	"strconv"
	"time"
)

type Handler struct{ service *Service }

func NewHandler(s *Service) *Handler { return &Handler{service: s} }
func (h *Handler) RegisterRoutes(r *gin.RouterGroup, read gin.HandlerFunc) {
	r.GET("/requests", read, h.list)
	r.GET("/requests/detail", read, h.detail)
	r.GET("/operations", read, h.operations)
}
func (h *Handler) list(c *gin.Context) {
	limit, e := parseLimit(c.Query("limit"))
	if e != nil {
		writeError(c, e)
		return
	}
	from, e := parseTime(c.Query("from"))
	if e != nil {
		writeError(c, e)
		return
	}
	to, e := parseTime(c.Query("to"))
	if e != nil {
		writeError(c, e)
		return
	}
	v, e := h.service.ListRequests(c.Request.Context(), RequestQuery{UserID: c.Query("user_id"), APIKeyID: c.Query("api_key_id"), Model: c.Query("model"), Channel: c.Query("channel"), RequestID: c.Query("request_id"), RequestType: billing.RequestType(c.Query("type")), Status: billing.RequestStatus(c.Query("status")), From: from, To: to, Limit: limit}, c.Query("cursor"))
	if e != nil {
		writeError(c, e)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, gin.H{"data": v})
}
func (h *Handler) detail(c *gin.Context) {
	v, e := h.service.GetRequest(c.Request.Context(), c.Query("id"))
	if e != nil {
		writeError(c, e)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, gin.H{"data": v})
}
func (h *Handler) operations(c *gin.Context) {
	limit, e := parseLimit(c.Query("limit"))
	if e != nil {
		writeError(c, e)
		return
	}
	from, e := parseTime(c.Query("from"))
	if e != nil {
		writeError(c, e)
		return
	}
	to, e := parseTime(c.Query("to"))
	if e != nil {
		writeError(c, e)
		return
	}
	v, e := h.service.ListOperations(c.Request.Context(), OperationQuery{Kind: c.Query("kind"), Status: c.Query("status"), From: from, To: to, Limit: limit})
	if e != nil {
		writeError(c, e)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, gin.H{"data": v})
}
func parseLimit(v string) (int, error) {
	if v == "" {
		return 50, nil
	}
	n, e := strconv.Atoi(v)
	if e != nil || n <= 0 {
		return 0, ErrValidation
	}
	return n, nil
}
func parseTime(v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	t, e := time.Parse(time.RFC3339, v)
	if e != nil {
		return time.Time{}, ErrValidation
	}
	return t, nil
}
func writeError(c *gin.Context, e error) {
	status, code, msg := 500, "INTERNAL_ERROR", "日志查询服务暂时不可用"
	if errors.Is(e, ErrValidation) {
		status, code, msg = 400, "VALIDATION_ERROR", "请检查筛选条件与时间范围"
	} else if errors.Is(e, ErrNotFound) {
		status, code, msg = 404, "REQUEST_NOT_FOUND", "请求记录不存在"
	}
	if status == 500 {
		_ = c.Error(e)
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, gin.H{"code": code, "message": msg})
}
