package newapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

const canaryPath = "/api/una/internal/canary"
const canaryContractVersion = "una-canary.v1"

// CanaryHTTPAdapterConfig configures the narrow machine-to-machine canary contract.
type CanaryHTTPAdapterConfig struct {
	BaseURL           string
	MachineCredential string
	Timeout           time.Duration
	Client            *http.Client
}

// CanaryHTTPAdapter executes only the fixed NewAPI canary operation. It does
// not accept a request body, upstream address, user token, or channel secret.
type CanaryHTTPAdapter struct {
	baseURL           string
	machineCredential string
	client            *http.Client
}

type canaryRequest struct {
	ChannelID int    `json:"channel_id"`
	Model     string `json:"model"`
}

type canaryResponse struct {
	ContractVersion           string              `json:"contract_version"`
	BillingLogContractVersion string              `json:"billing_log_contract_version"`
	EvidenceRef               string              `json:"evidence_ref"`
	BillingLogID              string              `json:"billing_log_id"`
	PriceSnapshot             canaryPriceSnapshot `json:"price_snapshot"`
}

type canaryPriceSnapshot struct {
	Quota            string  `json:"quota"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	ChannelID        int     `json:"channel_id"`
	Model            string  `json:"model"`
	ModelPrice       float64 `json:"model_price"`
	ModelRatio       float64 `json:"model_ratio"`
	CompletionRatio  float64 `json:"completion_ratio"`
	CacheRatio       float64 `json:"cache_ratio"`
}

func NewCanaryHTTPAdapter(config CanaryHTTPAdapterConfig) (*CanaryHTTPAdapter, error) {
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
	client := http.Client{}
	if config.Client != nil {
		client = *config.Client
	}
	client.Timeout = config.Timeout
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &CanaryHTTPAdapter{baseURL: baseURL, machineCredential: credential, client: &client}, nil
}

// Verify validates the complete response contract before exposing the redacted
// evidence reference to the compatibility worker.
func (a *CanaryHTTPAdapter) Verify(ctx context.Context, check billing.CompatibilityCheck) (string, error) {
	if a == nil || a.client == nil || check.Key.Validate() != nil || strings.TrimSpace(check.Model) == "" {
		return "", ErrInvalidRequest
	}
	channelID, err := strconv.Atoi(check.Key.ChannelID)
	if err != nil || channelID <= 0 {
		return "", ErrInvalidRequest
	}
	payload, err := json.Marshal(canaryRequest{ChannelID: channelID, Model: strings.TrimSpace(check.Model)})
	if err != nil {
		return "", ErrInvalidRequest
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+canaryPath, bytes.NewReader(payload))
	if err != nil {
		return "", ErrInvalidRequest
	}
	req.Header.Set("Authorization", "Bearer "+a.machineCredential)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	response, err := a.client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return "", ErrUnavailable
	}
	defer response.Body.Close()
	if mapped := mapStatus(response.StatusCode); mapped != nil {
		return "", mapped
	}
	if response.StatusCode != http.StatusOK {
		return "", ErrInvalidResponse
	}
	var decoded canaryResponse
	if err := decodeStrictJSON(response, &decoded); err != nil || !validCanaryResponse(decoded, check, channelID) {
		return "", ErrInvalidResponse
	}
	return decoded.EvidenceRef, nil
}

func validCanaryResponse(response canaryResponse, check billing.CompatibilityCheck, channelID int) bool {
	if response.ContractVersion != canaryContractVersion ||
		response.BillingLogContractVersion != check.Key.LogSchemaVersion ||
		!validPositiveID(response.BillingLogID) ||
		response.EvidenceRef != "newapi-canary-log:"+response.BillingLogID {
		return false
	}
	snapshot := response.PriceSnapshot
	if snapshot.ChannelID != channelID || snapshot.Model != strings.TrimSpace(check.Model) ||
		snapshot.PromptTokens < 0 || snapshot.CompletionTokens < 0 || !validQuota(snapshot.Quota) {
		return false
	}
	return snapshot.ModelPrice >= 0 && snapshot.ModelRatio >= 0 && snapshot.CompletionRatio >= 0 && snapshot.CacheRatio >= 0
}

func validPositiveID(value string) bool {
	parsed, err := strconv.ParseUint(value, 10, 64)
	return err == nil && parsed > 0 && value == strconv.FormatUint(parsed, 10)
}

func validQuota(value string) bool {
	parsed, err := strconv.ParseInt(value, 10, 64)
	return err == nil && parsed >= 0 && value == strconv.FormatInt(parsed, 10)
}

var _ interface {
	Verify(context.Context, billing.CompatibilityCheck) (string, error)
} = (*CanaryHTTPAdapter)(nil)
