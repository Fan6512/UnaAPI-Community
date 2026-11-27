package billing

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/gin-gonic/gin"
)

// SelfUsage contains public usage facts, never upstream payloads or credentials.
type SelfUsage struct {
	ID                 string        `json:"id"`
	RequestIDDisplay   string        `json:"request_id_display"`
	Model              string        `json:"model"`
	CreatedAt          time.Time     `json:"created_at"`
	PromptTokens       *int64        `json:"prompt_tokens"`
	CompletionTokens   *int64        `json:"completion_tokens"`
	CachedPromptTokens *int64        `json:"cached_prompt_tokens"`
	Cost               string        `json:"cost"`
	IsBilled           bool          `json:"is_billed"`
	ChargedAmount      *string       `json:"charged_amount"`
	Status             RequestStatus `json:"status"`
}

type SelfUsageRepository interface {
	ListSelfUsage(context.Context, string, int, *LogCursor) ([]SelfUsage, error)
}

type SelfUsageHandler struct{ repo SelfUsageRepository }

func NewSelfUsageHandler(repo SelfUsageRepository) *SelfUsageHandler {
	return &SelfUsageHandler{repo: repo}
}

func (h *SelfUsageHandler) RegisterRoutes(router *gin.RouterGroup, middleware gin.HandlerFunc) {
	router.GET("/usage", middleware, h.list)
}

func (h *SelfUsageHandler) list(c *gin.Context) {
	user, ok := auth.UserFromContext(c)
	if !ok || strings.TrimSpace(user.ID) == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"code": "INVALID_TOKEN", "message": "登录已过期，请重新登录"})
		return
	}
	c.Header("Cache-Control", "no-store")
	limit := 20
	if raw, provided := c.GetQuery("limit"); provided {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 100 {
			selfUsageInvalidPage(c)
			return
		}
		limit = value
	}
	cursor, valid := decodeSelfUsageCursor(c.Query("cursor"))
	if !valid {
		selfUsageInvalidPage(c)
		return
	}
	items, err := h.repo.ListSelfUsage(c.Request.Context(), user.ID, limit+1, cursor)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": "INTERNAL_ERROR", "message": "用量暂时不可用"})
		return
	}
	nextCursor := ""
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		raw, _ := json.Marshal(LogCursor{CreatedAt: last.CreatedAt.UTC(), ID: last.ID})
		nextCursor = base64.RawURLEncoding.EncodeToString(raw)
	}
	if items == nil {
		items = []SelfUsage{}
	}
	for i := range items {
		// Business log ID is not the upstream Request ID; expose a stable masked reference.
		digest := sha256.Sum256([]byte(items[i].ID))
		items[i].ID = hex.EncodeToString(digest[:8])
		items[i].RequestIDDisplay = items[i].ID[:4] + "…" + items[i].ID[12:]
	}
	page := gin.H{"usage": items}
	if nextCursor != "" {
		page["next_cursor"] = nextCursor
	}
	c.JSON(http.StatusOK, page)
}

func decodeSelfUsageCursor(value string) (*LogCursor, bool) {
	if value == "" {
		return nil, true
	}
	if len(value) > 512 {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, false
	}
	var cursor LogCursor
	if json.Unmarshal(raw, &cursor) != nil || strings.TrimSpace(cursor.ID) == "" || len(cursor.ID) > 64 || cursor.CreatedAt.IsZero() {
		return nil, false
	}
	return &cursor, true
}

func selfUsageInvalidPage(c *gin.Context) {
	c.JSON(http.StatusBadRequest, gin.H{"code": "VALIDATION_ERROR", "message": "分页参数不正确"})
}

// Memory keeps usage facts for local development; wallet charges are never inferred from cost.
func (m *Memory) ListSelfUsage(ctx context.Context, userID string, limit int, cursor *LogCursor) ([]SelfUsage, error) {
	if strings.TrimSpace(userID) == "" || limit < 1 || limit > 101 {
		return nil, ErrValidation
	}
	logs, err := m.ListByUser(ctx, userID, limit, cursor)
	if err != nil {
		return nil, err
	}
	items := make([]SelfUsage, 0, len(logs))
	for _, log := range logs {
		items = append(items, SelfUsage{ID: log.ID, Model: log.Model, CreatedAt: log.CreatedAt, PromptTokens: log.PromptTokens, CompletionTokens: log.CompletionTokens, CachedPromptTokens: log.CachedPromptTokens, Cost: log.Cost.String(), IsBilled: log.IsBilled, Status: log.Status})
	}
	return items, nil
}
