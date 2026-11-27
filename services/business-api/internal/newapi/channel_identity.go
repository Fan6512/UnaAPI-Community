package newapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"strings"
)

// NormalizeChannelCommand 与固定七补丁 fork 的规范化及 DTO 字段顺序一致。
func NormalizeChannelCommand(c ApplyChannelCommand) ApplyChannelCommand {
	c.MappingID, c.Model = strings.TrimSpace(c.MappingID), strings.TrimSpace(c.Model)
	c.ChannelName, c.Provider, c.AdapterType = strings.TrimSpace(c.ChannelName), strings.ToLower(strings.TrimSpace(c.Provider)), strings.ToLower(strings.TrimSpace(c.AdapterType))
	c.BaseURL, c.Credential = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/"), strings.TrimSpace(c.Credential)
	c.UpstreamModel, c.CostRatio = strings.TrimSpace(c.UpstreamModel), strings.TrimSpace(c.CostRatio)
	return c
}

// ChannelFingerprint 保留 nil channel_id 的 JSON null，不能用确认后的 ID 重建原指纹。
func ChannelFingerprint(c ApplyChannelCommand) (string, error) {
	c = NormalizeChannelCommand(c)
	b, err := json.Marshal(struct {
		ContractVersion       string                    `json:"contract_version"`
		MappingID             string                    `json:"mapping_id"`
		DesiredVersion        uint64                    `json:"desired_version"`
		ChannelDesiredVersion uint64                    `json:"channel_desired_version"`
		ChannelID             *uint64                   `json:"channel_id"`
		Model                 string                    `json:"model"`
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
	}{channelContractVersion, c.MappingID, c.DesiredVersion, c.ChannelDesiredVersion, c.ChannelID, c.Model, c.ChannelName, c.Provider, c.AdapterType, c.BaseURL, c.Settings, c.Credential, c.UpstreamModel, c.Priority, c.Weight, c.CostRatio, c.Enabled, c.ExecutionPricing})
	if err != nil {
		return "", ErrInvalidRequest
	}
	defer clear(b)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
