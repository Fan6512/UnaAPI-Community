package newapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
)

const billingLogContractVersion = "una-billing-logs.v1"
const identityBillingLogContractVersion = "una-billing-logs.v2"
const billingLogPath = "/api/una/internal/logs"

type LogHTTPAdapterConfig struct {
	BaseURL           string
	MachineCredential string
	Timeout           time.Duration
	Client            *http.Client
}

type LogHTTPAdapter struct {
	baseURL           string
	machineCredential string
	client            *http.Client
}

type billingLogResponse struct {
	ContractVersion string                  `json:"contract_version"`
	Data            []billingLogResponseRow `json:"data"`
	NextCursor      *billingLogCursor       `json:"next_cursor"`
	HasMore         bool                    `json:"has_more"`
	HistoryStart    json.RawMessage         `json:"history_start"`
}

type billingLogCursor struct {
	CreatedAt int64  `json:"created_at"`
	ID        string `json:"id"`
}

type billingLogResponseRow struct {
	IdentityRequired     bool                          `json:"identity_required,omitempty"`
	RequestPriceIdentity *billing.RequestPriceIdentity `json:"request_price_identity,omitempty"`
	ExecutionIdentity    *billing.ExecutionIdentity    `json:"execution_identity,omitempty"`
	ID                   string                        `json:"id"`
	RequestID            string                        `json:"request_id,omitempty"`
	CreatedAt            int64                         `json:"created_at"`
	TokenID              string                        `json:"token_id"`
	UpstreamModel        string                        `json:"model_name"`
	ChannelID            *uint64                       `json:"channel_id"`
	ChannelName          string                        `json:"channel_name"`
	RequestPath          string                        `json:"request_path"`
	IsStream             bool                          `json:"is_stream"`
	PromptTokens         *int64                        `json:"prompt_tokens"`
	CachedPromptTokens   *int64                        `json:"cached_prompt_tokens"`
	CompletionTokens     *int64                        `json:"completion_tokens"`
	ImageCount           *int64                        `json:"image_count"`
	ImageFacts           *billing.ImageFacts           `json:"image_facts,omitempty"`
	PublicModel          string                        `json:"public_model,omitempty"`
	Quota                string                        `json:"quota"`
	LatencyMS            int64                         `json:"latency_ms"`
	Status               string                        `json:"status"`
	ErrorCode            string                        `json:"error_code"`
}

func NewLogHTTPAdapter(config LogHTTPAdapterConfig) (*LogHTTPAdapter, error) {
	baseURL, err := normalizeBaseURL(config.BaseURL)
	if err != nil {
		return nil, err
	}
	credential := strings.TrimSpace(config.MachineCredential)
	if !validMachineCredential(credential) {
		return nil, ErrInvalidRequest
	}
	if config.Timeout <= 0 {
		config.Timeout = defaultTimeout
	}
	client := config.Client
	if client == nil {
		client = &http.Client{}
	}
	clone := *client
	clone.Timeout = config.Timeout
	clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &LogHTTPAdapter{baseURL: baseURL, machineCredential: credential, client: &clone}, nil
}

func (a *LogHTTPAdapter) ListBillingLogs(ctx context.Context, request ingest.PageRequest) (ingest.Page, error) {
	if a == nil || a.client == nil || request.Start.IsZero() || request.End.IsZero() || request.End.Before(request.Start) || request.Limit < 1 || request.Limit > 1000 {
		return ingest.Page{}, ErrInvalidRequest
	}
	query := url.Values{}
	query.Set("type", "2")
	query.Set("start_timestamp", strconv.FormatInt(request.Start.UTC().Unix(), 10))
	query.Set("end_timestamp", strconv.FormatInt(request.End.UTC().Unix(), 10))
	query.Set("limit", strconv.Itoa(request.Limit))
	if request.After != nil {
		if !request.After.Valid() {
			return ingest.Page{}, ErrInvalidRequest
		}
		query.Set("after_created_at", strconv.FormatInt(request.After.CreatedAt.UTC().Unix(), 10))
		query.Set("after_id", request.After.ID)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+billingLogPath+"?"+query.Encode(), nil)
	if err != nil {
		return ingest.Page{}, ErrInvalidRequest
	}
	httpRequest.Header.Set("Accept", "application/json")
	httpRequest.Header.Set("Authorization", "Bearer "+a.machineCredential)
	response, err := a.client.Do(httpRequest)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ingest.Page{}, err
		}
		return ingest.Page{}, ErrUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		mapped := mapStatus(response.StatusCode)
		if mapped == nil {
			mapped = ErrInvalidResponse
		}
		return ingest.Page{}, mapped
	}
	var decoded billingLogResponse
	if err := decodeStrictJSON(response, &decoded); err != nil {
		return ingest.Page{}, err
	}
	if (decoded.ContractVersion != billingLogContractVersion && decoded.ContractVersion != identityBillingLogContractVersion) || len(decoded.Data) > request.Limit || decoded.HasMore != (decoded.NextCursor != nil) {
		return ingest.Page{}, ErrInvalidResponse
	}
	page := ingest.Page{Rows: make([]ingest.RawRow, 0, len(decoded.Data)), HasMore: decoded.HasMore}
	if len(decoded.HistoryStart) != 0 {
		page.HistoryKnown = true
		if string(decoded.HistoryStart) != "null" {
			var boundary billingLogCursor
			if json.Unmarshal(decoded.HistoryStart, &boundary) != nil || boundary.CreatedAt <= 0 {
				return ingest.Page{}, ErrInvalidResponse
			}
			cursor := ingest.Cursor{CreatedAt: time.Unix(boundary.CreatedAt, 0).UTC(), ID: boundary.ID}
			if !cursor.Valid() {
				return ingest.Page{}, ErrInvalidResponse
			}
			page.HistoryStart = &cursor
		}
	}
	for _, item := range decoded.Data {
		status := billing.RequestStatus(item.Status)
		switch status {
		case billing.RequestSuccess, billing.RequestFailed, billing.RequestTimeout:
		default:
			return ingest.Page{}, fmt.Errorf("%w: unknown billing log status", ErrInvalidResponse)
		}
		if item.CreatedAt <= 0 {
			return ingest.Page{}, ErrInvalidResponse
		}
		requestID := ""
		if item.IdentityRequired || item.RequestPriceIdentity != nil || billing.ImageOperation(item.RequestPath) != "" || item.ImageFacts != nil {
			requestID = item.RequestID
		}
		page.Rows = append(page.Rows, ingest.RawRow{
			IdentityRequired: item.IdentityRequired, RequestPriceIdentity: item.RequestPriceIdentity, ExecutionIdentity: item.ExecutionIdentity,
			ID: item.ID, CreatedAt: time.Unix(item.CreatedAt, 0).UTC(), TokenID: item.TokenID,
			UpstreamModel: item.UpstreamModel, ChannelID: item.ChannelID, ChannelName: item.ChannelName,
			RequestPath: item.RequestPath, IsStream: item.IsStream, PromptTokens: item.PromptTokens,
			CachedPromptTokens: item.CachedPromptTokens, CompletionTokens: item.CompletionTokens,
			ImageCount: item.ImageCount, ImageFacts: item.ImageFacts, PublicModel: item.PublicModel, RequestID: requestID, Quota: item.Quota, LatencyMS: item.LatencyMS,
			Status: status, ErrorCode: item.ErrorCode,
		})
	}
	if decoded.NextCursor != nil {
		cursor := ingest.Cursor{CreatedAt: time.Unix(decoded.NextCursor.CreatedAt, 0).UTC(), ID: decoded.NextCursor.ID}
		if !cursor.Valid() {
			return ingest.Page{}, ErrInvalidResponse
		}
		page.NextCursor = &cursor
	}
	return page, nil
}

var _ ingest.Source = (*LogHTTPAdapter)(nil)
