package adminops

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

const maxWindow = 31 * 24 * time.Hour

type Service struct {
	repo Repository
	now  func() time.Time
}

func NewService(repo Repository) (*Service, error) {
	if repo == nil {
		return nil, fmt.Errorf("admin operations repository is required")
	}
	return &Service{repo: repo, now: func() time.Time { return time.Now().UTC() }}, nil
}

type RequestView struct {
	ID                       string                `json:"id"`
	NewAPILogID              string                `json:"newapi_log_id"`
	UserID                   string                `json:"user_id"`
	APIKeyID                 string                `json:"api_key_id"`
	Model                    string                `json:"model"`
	UpstreamModel            string                `json:"upstream_model,omitempty"`
	ChannelID                *uint64               `json:"channel_id,omitempty"`
	ChannelName              string                `json:"channel_name,omitempty"`
	Provider                 string                `json:"provider,omitempty"`
	RequestType              billing.RequestType   `json:"request_type"`
	PromptTokens             *int64                `json:"prompt_tokens,omitempty"`
	CachedPromptTokens       *int64                `json:"cached_prompt_tokens,omitempty"`
	UncachedPromptTokens     *int64                `json:"uncached_prompt_tokens,omitempty"`
	CompletionTokens         *int64                `json:"completion_tokens,omitempty"`
	ImageCount               *int64                `json:"image_count,omitempty"`
	InputPriceSnapshot       *string               `json:"input_price_snapshot,omitempty"`
	CachedInputPriceSnapshot *string               `json:"cached_input_price_snapshot,omitempty"`
	OutputPriceSnapshot      *string               `json:"output_price_snapshot,omitempty"`
	UnitPriceSnapshot        *string               `json:"unit_price_snapshot,omitempty"`
	Revenue                  string                `json:"revenue"`
	UpstreamCost             *string               `json:"upstream_cost,omitempty"`
	GrossMargin              *string               `json:"gross_margin,omitempty"`
	IsBilled                 bool                  `json:"is_billed"`
	BilledAt                 *time.Time            `json:"billed_at,omitempty"`
	LatencyMS                int64                 `json:"latency_ms"`
	Status                   billing.RequestStatus `json:"status"`
	ErrorCode                string                `json:"error_code,omitempty"`
	ErrorMessage             string                `json:"error_message,omitempty"`
	CreatedAt                time.Time             `json:"created_at"`
}
type RequestPageView struct {
	Items      []RequestView `json:"items"`
	NextCursor string        `json:"next_cursor,omitempty"`
	From       time.Time     `json:"from"`
	To         time.Time     `json:"to"`
}

func (s *Service) ListRequests(ctx context.Context, q RequestQuery, cursor string) (RequestPageView, error) {
	q.UserID = strings.TrimSpace(q.UserID)
	q.APIKeyID = strings.TrimSpace(q.APIKeyID)
	q.Model = strings.TrimSpace(q.Model)
	q.Channel = strings.TrimSpace(q.Channel)
	q.RequestID = strings.TrimSpace(q.RequestID)
	if q.Limit <= 0 {
		q.Limit = 50
	}
	if q.Limit > 100 {
		return RequestPageView{}, ErrValidation
	}
	if q.Status != "" && q.Status != billing.RequestSuccess && q.Status != billing.RequestFailed && q.Status != billing.RequestTimeout {
		return RequestPageView{}, ErrValidation
	}
	switch q.RequestType {
	case "", billing.RequestChat, billing.RequestImage, billing.RequestVideo, billing.RequestEmbedding, billing.RequestAudioSpeech, billing.RequestAudioTranscription, billing.RequestRerank, billing.RequestModeration, billing.RequestOther:
	default:
		return RequestPageView{}, ErrValidation
	}
	if q.To.IsZero() {
		q.To = s.now()
	}
	if q.From.IsZero() {
		q.From = q.To.Add(-24 * time.Hour)
	}
	if q.To.Before(q.From) || q.To.Sub(q.From) > maxWindow {
		return RequestPageView{}, ErrValidation
	}
	if cursor != "" {
		at, id, err := decodeCursor(cursor)
		if err != nil {
			return RequestPageView{}, ErrValidation
		}
		q.BeforeCreatedAt, q.BeforeID = at, id
	}
	page, err := s.repo.ListAdminRequests(ctx, q)
	if err != nil {
		return RequestPageView{}, err
	}
	views := make([]RequestView, 0, len(page.Items))
	for _, v := range page.Items {
		views = append(views, project(v))
	}
	next := ""
	if !page.NextCreatedAt.IsZero() {
		next = encodeCursor(page.NextCreatedAt, page.NextID)
	}
	return RequestPageView{Items: views, NextCursor: next, From: q.From, To: q.To}, nil
}
func (s *Service) GetRequest(ctx context.Context, id string) (RequestView, error) {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 64 {
		return RequestView{}, ErrValidation
	}
	v, err := s.repo.GetAdminRequest(ctx, id)
	if err != nil {
		return RequestView{}, err
	}
	return project(v), nil
}
func (s *Service) ListOperations(ctx context.Context, q OperationQuery) ([]Operation, error) {
	if q.Limit <= 0 {
		q.Limit = 50
	}
	if q.Limit > 100 {
		return nil, ErrValidation
	}
	if q.Kind != "" && q.Kind != "billing_hold" && q.Kind != "outbox_dead_letter" {
		return nil, ErrValidation
	}
	switch q.Status {
	case "", "pending", "resolved", "dead_letter":
	default:
		return nil, ErrValidation
	}
	if q.To.IsZero() {
		q.To = s.now()
	}
	if q.From.IsZero() {
		q.From = q.To.Add(-7 * 24 * time.Hour)
	}
	if q.To.Before(q.From) || q.To.Sub(q.From) > maxWindow {
		return nil, ErrValidation
	}
	return s.repo.ListAdminOperations(ctx, q)
}
func project(v billing.RequestLog) RequestView {
	return RequestView{ID: v.ID, NewAPILogID: v.NewAPILogID, UserID: v.UserID, APIKeyID: v.APIKeyID, Model: v.Model, UpstreamModel: v.UpstreamModel, ChannelID: v.ChannelID, ChannelName: v.ChannelName, Provider: v.Provider, RequestType: v.RequestType, PromptTokens: v.PromptTokens, CachedPromptTokens: v.CachedPromptTokens, UncachedPromptTokens: v.UncachedPromptTokens, CompletionTokens: v.CompletionTokens, ImageCount: v.ImageCount, InputPriceSnapshot: price(v.InputPriceSnapshot), CachedInputPriceSnapshot: price(v.CachedInputPriceSnapshot), OutputPriceSnapshot: price(v.OutputPriceSnapshot), UnitPriceSnapshot: price(v.UnitPriceSnapshot), Revenue: v.Cost.String(), UpstreamCost: price(v.UpstreamCost), GrossMargin: price(v.GrossMargin), IsBilled: v.IsBilled, BilledAt: v.BilledAt, LatencyMS: v.LatencyMS, Status: v.Status, ErrorCode: v.ErrorCode, ErrorMessage: v.ErrorMessage, CreatedAt: v.CreatedAt}
}
func price(v *billing.Price) *string {
	if v == nil {
		return nil
	}
	s := v.String()
	return &s
}
func encodeCursor(at time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id))
}
func decodeCursor(v string) (time.Time, string, error) {
	b, e := base64.RawURLEncoding.DecodeString(v)
	if e != nil {
		return time.Time{}, "", e
	}
	parts := strings.SplitN(string(b), "|", 2)
	if len(parts) != 2 || parts[1] == "" {
		return time.Time{}, "", ErrValidation
	}
	at, e := time.Parse(time.RFC3339Nano, parts[0])
	return at, parts[1], e
}
