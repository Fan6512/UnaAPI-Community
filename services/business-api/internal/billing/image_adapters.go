package billing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
)

// The release receipt must be produced by the isolated Gateway/Business/Fork E2E.
// An empty entry keeps publication closed even when the adapter has unit tests.
const imageAdapterForkCommit = "6e8414c6fce7a0e181a8eb3cbe0dcf2908f6c8ba"

var imageAdapterReceipts = map[string]ImageAdapterAttestation{}

type ImageAdapterAttestation struct {
	ForkCommit string `json:"fork_commit"`
	Evidence   string `json:"e2e_evidence_sha256"`
}

type ImageExecution struct {
	Profile            string `json:"profile"`
	CapabilitiesDigest string `json:"capabilities_sha256"`
	Size               string `json:"size,omitempty"`
}

func (m ChannelMapping) ImageAdapterAttestation() *ImageAdapterAttestation {
	var e struct {
		Adapter *ImageAdapterAttestation `json:"adapter_attestation"`
	}
	if json.Unmarshal(m.VerificationEvidence, &e) != nil {
		return nil
	}
	return e.Adapter
}

func (m ChannelMapping) HasImageAdapterAttestation() bool {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(m.VerificationEvidence, &envelope) != nil {
		return false
	}
	return envelope["adapter_attestation"] != nil
}

func (m ChannelMapping) verifiedImageAdapter() bool {
	a := m.ImageAdapterAttestation()
	p, err := m.imageExecutionPolicy()
	verified, exists := imageAdapterReceipts[p.Profile]
	contract, contractErr := ParseFixedImageContract(m.VerificationEvidence)
	return a != nil && err == nil && p.Confirmed && exists && verified == *a && a.ForkCommit == imageAdapterForkCommit &&
		contractErr == nil && validImageAdapterBase(contract.BaseURL, p.Profile)
}

type imageExecutionPolicy struct {
	Profile     string          `json:"request_profile"`
	SizeMode    string          `json:"size_mode"`
	DefaultSize *string         `json:"default_size"`
	Allowed     []string        `json:"allowed_sizes"`
	Custom      json.RawMessage `json:"custom_size"`
	RulesSource string          `json:"rules_source"`
	Confirmed   bool            `json:"confirmed"`
}

func (m ChannelMapping) imageExecutionPolicy() (imageExecutionPolicy, error) {
	var p imageExecutionPolicy
	raw := m.imageCapabilities()
	if _, err := validateImageCapabilities(raw); err != nil || json.Unmarshal(raw, &p) != nil {
		return p, ErrValidation
	}
	// Initial contracts cover an explicit finite set or a supplier default.
	if p.SizeMode == "custom_range" || p.SizeMode == "tiers" && p.Profile != "ark_images" {
		return p, ErrValidation
	}
	return p, nil
}

func (m ChannelMapping) ImageExecution(requested string) (*ImageExecution, error) {
	if !m.HasImageAdapterAttestation() {
		if requested != "" || !m.ImageProtocolRunnable() {
			return nil, ErrValidation
		}
		return nil, nil
	}
	if !m.verifiedImageAdapter() {
		return nil, ErrPublicationUnavailable
	}
	p, err := m.imageExecutionPolicy()
	if err != nil {
		return nil, err
	}
	size := requested
	if p.SizeMode == "provider_default" {
		// Preserve omission so the supplier chooses its own default.
		if requested != "" && (p.DefaultSize == nil || requested != trimImageValue(*p.DefaultSize)) {
			return nil, ErrValidation
		}
	} else {
		if size == "" && p.DefaultSize != nil {
			size = trimImageValue(*p.DefaultSize)
		}
		allowed := false
		for _, option := range p.Allowed {
			allowed = allowed || size == trimImageValue(option)
		}
		if !allowed {
			return nil, ErrValidation
		}
	}
	// Hash the complete declaration, including its version and review source.
	var declaration map[string]json.RawMessage
	if err := json.Unmarshal(m.imageCapabilities(), &declaration); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(declaration)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(canonical)
	return &ImageExecution{Profile: p.Profile, CapabilitiesDigest: hex.EncodeToString(digest[:]), Size: size}, nil
}

func validImageAdapterBase(raw, profile string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return false
	}
	path := strings.TrimRight(u.Path, "/")
	switch profile {
	case "ark_images":
		return path == "" || path == "/api/v3"
	case "siliconflow_images":
		return path == "" || path == "/v1"
	case "openai_images":
		return !strings.HasSuffix(path, "/images/generations")
	case "openai_chat_images":
		return path == "" || path == "/v1"
	default:
		return false
	}
}

// ConfirmImageEvidence reconstructs a confirmed contract from the locked planned identity.
func (m ChannelMapping) ConfirmImageEvidence(rulesSource, capabilitySource, contractVersion string) (json.RawMessage, error) {
	contract, err := m.PlannedImageContract()
	p, policyErr := m.imageExecutionPolicy()
	if err != nil || policyErr != nil || !validImageAdapterBase(contract.BaseURL, p.Profile) ||
		(contract.RulesSource != "" && contract.RulesSource != rulesSource) ||
		(contract.ContractVersion != "" && contract.ContractVersion != contractVersion) ||
		(p.RulesSource != "" && p.RulesSource != capabilitySource) {
		return nil, ErrValidation
	}
	contract.State = "confirmed"
	contract.RulesSource = rulesSource
	contract.ContractVersion = contractVersion
	contract.AllAllowedSizesConfirmed = true
	if contract.ValidateWriteSources() != nil || contract.Validate() != nil || contract.ZeroOutputRule != "hold" {
		return nil, ErrValidation
	}
	receipt, exists := imageAdapterReceipts[p.Profile]
	if !exists || receipt.ForkCommit != imageAdapterForkCommit {
		return nil, ErrPublicationUnavailable
	}
	var envelope, capabilities map[string]json.RawMessage
	if json.Unmarshal(m.VerificationEvidence, &envelope) != nil || json.Unmarshal(m.imageCapabilities(), &capabilities) != nil {
		return nil, ErrValidation
	}
	capabilities["confirmed"] = json.RawMessage("true")
	capabilities["rules_source"], _ = json.Marshal(capabilitySource)
	envelope["image_capabilities"], _ = json.Marshal(capabilities)
	envelope["image_contract"], _ = json.Marshal(contract)
	envelope["adapter_attestation"], _ = json.Marshal(receipt)
	raw, err := json.Marshal(envelope)
	if err != nil {
		return nil, err
	}
	m.VerificationEvidence = raw
	if m.Validate() != nil || !m.ImageProtocolRunnable() {
		return nil, ErrValidation
	}
	return raw, nil
}
