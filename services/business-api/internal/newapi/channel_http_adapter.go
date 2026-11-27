package newapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"net/http"
	"strings"
	"time"
)

const channelContractVersion = "una-channel-mirror.v2"
const channelPath = "/api/una/internal/channels"

type ChannelHTTPAdapterConfig struct {
	BaseURL           string
	MachineCredential string
	Timeout           time.Duration
	Client            *http.Client
}

type ChannelHTTPAdapter struct {
	baseURL           string
	machineCredential string
	client            *http.Client
}

type applyChannelRequest struct {
	ContractVersion       string                    `json:"contract_version"`
	MappingID             string                    `json:"mapping_id"`
	Model                 string                    `json:"model"`
	DesiredVersion        uint64                    `json:"desired_version"`
	ChannelDesiredVersion uint64                    `json:"channel_desired_version"`
	ChannelID             *uint64                   `json:"channel_id,omitempty"`
	ChannelName           string                    `json:"channel_name"`
	Provider              string                    `json:"provider"`
	AdapterType           string                    `json:"adapter_type"`
	BaseURL               string                    `json:"base_url"`
	Settings              json.RawMessage           `json:"settings"`
	Credential            string                    `json:"credential"`
	UpstreamModel         string                    `json:"upstream_model"`
	Priority              int64                     `json:"priority"`
	Weight                int64                     `json:"weight"`
	CostRatio             string                    `json:"cost_ratio"`
	Enabled               bool                      `json:"enabled"`
	ExecutionPricing      *billing.ExecutionPricing `json:"execution_pricing,omitempty"`
}

type applyChannelResponse struct {
	ExecutionGate           *billing.ExecutionGateProof `json:"execution_gate,omitempty"`
	ContractVersion         string                      `json:"contract_version"`
	ChannelID               uint64                      `json:"channel_id"`
	DesiredVersion          uint64                      `json:"desired_version"`
	ExecutionPricingVersion uint64                      `json:"execution_pricing_version,omitempty"`
}

func NewChannelHTTPAdapter(config ChannelHTTPAdapterConfig) (*ChannelHTTPAdapter, error) {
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
	return &ChannelHTTPAdapter{baseURL: baseURL, machineCredential: credential, client: &clone}, nil
}

func (a *ChannelHTTPAdapter) ApplyChannel(ctx context.Context, command ApplyChannelCommand) (AppliedChannel, error) {
	if a == nil || a.client == nil || command.DesiredVersion == 0 || command.ChannelDesiredVersion == 0 || command.Priority < 0 || command.Weight < 1 ||
		strings.TrimSpace(command.MappingID) == "" || strings.TrimSpace(command.Model) == "" || strings.TrimSpace(command.ChannelName) == "" ||
		strings.TrimSpace(command.Provider) == "" || strings.TrimSpace(command.AdapterType) == "" || strings.TrimSpace(command.BaseURL) == "" ||
		strings.TrimSpace(command.UpstreamModel) == "" || strings.TrimSpace(command.CostRatio) == "" || strings.TrimSpace(command.Credential) == "" ||
		len(command.Credential) > 8192 || !json.Valid(command.Settings) {
		return AppliedChannel{}, ErrInvalidRequest
	}
	payload, err := json.Marshal(applyChannelRequest{
		ContractVersion: channelContractVersion, MappingID: command.MappingID, Model: command.Model,
		DesiredVersion: command.DesiredVersion, ChannelDesiredVersion: command.ChannelDesiredVersion, ChannelID: command.ChannelID,
		ChannelName: command.ChannelName, Provider: command.Provider, AdapterType: command.AdapterType, BaseURL: command.BaseURL,
		Settings: command.Settings, Credential: command.Credential, UpstreamModel: command.UpstreamModel, Priority: command.Priority,
		Weight: command.Weight, CostRatio: command.CostRatio, Enabled: command.Enabled, ExecutionPricing: command.ExecutionPricing,
	})
	if err != nil {
		return AppliedChannel{}, ErrInvalidRequest
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, a.baseURL+channelPath, bytes.NewReader(payload))
	if err != nil {
		return AppliedChannel{}, ErrInvalidRequest
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+a.machineCredential)
	response, err := a.client.Do(request)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return AppliedChannel{}, err
		}
		return AppliedChannel{}, ErrUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		mapped := mapStatus(response.StatusCode)
		if mapped == nil {
			mapped = ErrInvalidResponse
		}
		return AppliedChannel{}, mapped
	}
	var decoded applyChannelResponse
	if err := decodeStrictJSON(response, &decoded); err != nil || decoded.ContractVersion != channelContractVersion ||
		decoded.ChannelID == 0 || decoded.DesiredVersion != command.DesiredVersion {
		return AppliedChannel{}, ErrInvalidResponse
	}
	// 旧服务忽略新增字段时必须拒绝确认；较新模型价格可覆盖陈旧操作，但不能回滚。
	if command.ExecutionPricing != nil && decoded.ExecutionPricingVersion < command.ExecutionPricing.Version {
		return AppliedChannel{}, ErrInvalidResponse
	}
	if e := command.ExecutionPricing; e != nil && e.IdentityRequired && !decoded.ExecutionGate.Matches(e) {
		return AppliedChannel{}, ErrInvalidResponse
	}
	return AppliedChannel{ChannelID: decoded.ChannelID, ExecutionGate: decoded.ExecutionGate}, nil
}
