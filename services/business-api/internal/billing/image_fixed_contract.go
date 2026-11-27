package billing

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"runtime"
	"strings"
	"time"
)

var ErrImagePricingFrozen = errors.New("published image pricing identity is immutable")

func AllowMockImageContract() bool {
	return imageMockAllowed(runtime.GOOS, os.Getenv("UNA_AB_ISOLATED"))
}
func imageMockAllowed(goos, isolated string) bool { return goos == "linux" && isolated == "1" }
func IsMockImageEvidence(raw json.RawMessage) bool {
	var e struct {
		Contract struct {
			Scope string `json:"scope"`
		} `json:"image_contract"`
	}
	return json.Unmarshal(raw, &e) == nil && e.Contract.Scope == "isolated_mock"
}

// 真实合同没有可编辑倍率；成本倍率只由成功 Mapping 拥有。
type FixedImageContract struct {
	Version                  int         `json:"version"`
	State                    string      `json:"state"`
	Scope                    string      `json:"scope"`
	Supplier                 string      `json:"supplier"`
	UpstreamModel            string      `json:"upstream_model"`
	ChannelID                string      `json:"channel_id"`
	BaseURL                  string      `json:"base_url"`
	CredentialFingerprint    string      `json:"credential_fingerprint"`
	Currency                 string      `json:"currency"`
	Unit                     PricingUnit `json:"unit"`
	Operation                string      `json:"operation"`
	Size                     string      `json:"size"`
	AllAllowedSizesConfirmed bool        `json:"all_allowed_sizes_confirmed"`
	PriceSource              string      `json:"price_source"`
	RulesSource              string      `json:"rules_source"`
	ContractVersion          string      `json:"contract_version"`
	EffectiveFrom            time.Time   `json:"effective_from"`
	EffectiveUntil           *time.Time  `json:"effective_until,omitempty"`
	SuccessRule              string      `json:"success_rule"`
	ZeroOutputRule           string      `json:"zero_output_rule"`
	FailureRule              string      `json:"failure_rule"`
	TimeoutRule              string      `json:"timeout_rule"`
	PartialRule              string      `json:"partial_rule"`
	InputImageRule           string      `json:"input_image_rule"`
}

func (c FixedImageContract) Validate() error {
	if c.State != "confirmed" || !c.AllAllowedSizesConfirmed || c.RulesSource == "" || c.ContractVersion == "" {
		return ErrValidation
	}
	return c.validateFields()
}

func (c FixedImageContract) validateFields() error {
	if c.BaseURL == "" || len(c.BaseURL) > 500 {
		return ErrValidation
	}
	if c.Version != 1 || (c.Scope != "real" && c.Scope != "isolated_mock") || c.Supplier == "" || c.UpstreamModel == "" || c.ChannelID == "" || len(c.CredentialFingerprint) != 64 || c.Currency != "CNY" || c.Unit != PerImage || c.Operation != "generation" || c.Size != "NOT_APPLICABLE" || c.PriceSource == "" || c.EffectiveFrom.IsZero() || c.EffectiveUntil != nil && !c.EffectiveUntil.After(c.EffectiveFrom) || c.SuccessRule != "final_output" || (c.ZeroOutputRule != "confirmed_zero" && c.ZeroOutputRule != "hold") || c.FailureRule != "hold" || c.TimeoutRule != "hold" || c.PartialRule != "hold" || c.InputImageRule != "NOT_APPLICABLE" {
		return ErrValidation
	}
	for _, value := range []string{c.Supplier, c.UpstreamModel, c.ChannelID, c.PriceSource, c.RulesSource, c.ContractVersion} {
		if len(value) > 500 || strings.ContainsAny(value, "\r\n") {
			return ErrValidation
		}
	}
	return nil
}

// ValidateWriteSources applies to newly written contracts. Historical snapshots
// continue to use Validate, including their original source strings.
func (c FixedImageContract) ValidateWriteSources() error {
	if trimImageValue(c.PriceSource) == "" {
		return ErrValidation
	}
	for _, source := range []string{c.RulesSource, c.ContractVersion} {
		if (c.State == "confirmed" || source != "") && trimImageValue(source) == "" {
			return ErrValidation
		}
	}
	return nil
}

func (c FixedImageContract) ValidateAcceptedAt(at time.Time) error {
	if c.Validate() != nil || at.IsZero() || at.Before(c.EffectiveFrom) || c.EffectiveUntil != nil && !at.Before(*c.EffectiveUntil) || c.Scope == "isolated_mock" && !AllowMockImageContract() {
		return ErrValidation
	}
	return nil
}

func ParseFixedImageContract(evidence json.RawMessage) (FixedImageContract, error) {
	c, err := decodeFixedImageContract(evidence)
	if err != nil {
		return c, err
	}
	return c, c.Validate()
}

func decodeFixedImageContract(evidence json.RawMessage) (FixedImageContract, error) {
	var envelope struct {
		Contract json.RawMessage `json:"image_contract"`
	}
	if json.Unmarshal(evidence, &envelope) != nil || len(envelope.Contract) == 0 {
		return FixedImageContract{}, ErrValidation
	}
	var c FixedImageContract
	d := json.NewDecoder(bytes.NewReader(envelope.Contract))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF {
		return c, ErrValidation
	}
	return c, nil
}

func ImagePriceIdentityEqual(a, b ModelPricing) bool {
	// 售价由修订历史拥有；采购价格和上游身份仍不可原地替换。
	return a.ID == b.ID && a.Model == b.Model && a.Provider == b.Provider && a.Type == b.Type && a.Unit == b.Unit && reflect.DeepEqual(a.CostUnitPrice, b.CostUnitPrice) && reflect.DeepEqual(a.InputPrice, b.InputPrice) && reflect.DeepEqual(a.OutputPrice, b.OutputPrice) && reflect.DeepEqual(a.CostInputPrice, b.CostInputPrice) && reflect.DeepEqual(a.CostOutputPrice, b.CostOutputPrice) && a.CacheHitRatio == b.CacheHitRatio && reflect.DeepEqual(a.CostCacheHitRatio, b.CostCacheHitRatio)
}

type FixedImageSnapshot struct {
	Execution        *ImageExecution    `json:"execution,omitempty"`
	ParametersDigest string             `json:"parameters_sha256,omitempty"`
	PricingID        string             `json:"pricing_id"`
	Revision         uint64             `json:"revision"`
	Supplier         string             `json:"supplier"`
	Model            string             `json:"model"`
	UpstreamModel    string             `json:"upstream_model"`
	MappingID        string             `json:"mapping_id"`
	MappingVersion   uint64             `json:"mapping_version"`
	ChannelID        uint64             `json:"channel_id"`
	UnitPrice        Price              `json:"unit_price"`
	ProcurementPrice Price              `json:"procurement_price"`
	CostRatio        Ratio              `json:"cost_ratio_snapshot"`
	PublishedAt      time.Time          `json:"published_at"`
	Contract         FixedImageContract `json:"contract"`
}

func (s FixedImageSnapshot) Decide(f *ImageFacts, status RequestStatus, path string) ImageDecision {
	if s.Contract.Validate() != nil {
		return ImageDecision{State: ImageHold, Reason: "contract_unconfirmed"}
	}
	// 真实合同的部分输出及提交数量冲突保留待核对，零图仍由合同决定。
	if s.Contract.Scope == "real" && (f == nil || f.SubmittedCount == nil || *f.SubmittedCount != f.RequestedCount || f.ObservedItems == nil || f.OutputCount == nil || *f.OutputCount > 0 && *f.OutputCount != *f.SubmittedCount) {
		return ImageDecision{State: ImageHold, Reason: "output_submission_unconfirmed"}
	}
	if s.Execution != nil && (len(s.ParametersDigest) != 64 || f == nil || f.RequestedSize != s.Execution.Size) {
		return ImageDecision{State: ImageHold, Reason: "size_submission_unconfirmed"}
	}
	return decideImageCharge(f, status, path, s.Contract.Operation, s.Contract.Size, s.Contract.ZeroOutputRule)
}
func (s FixedImageSnapshot) Amounts(quantity int64) (Price, Price, Price, error) {
	if s.Contract.Validate() != nil {
		return 0, 0, 0, ErrValidation
	}
	return imageAmounts(quantity, s.UnitPrice, s.ProcurementPrice, s.CostRatio)
}

func (s FixedImageSnapshot) ValidateLog(l RequestLog, snapshot *ImageBillingSnapshot) error {
	if !imageBindingID.MatchString(snapshot.RequestID) {
		return ErrValidation
	}
	if s.Contract.Validate() != nil || s.PricingID == "" || s.Revision == 0 || s.MappingID == "" || s.MappingVersion == 0 || s.PublishedAt.IsZero() || !l.CreatedAt.After(s.PublishedAt) || l.CreatedAt.Before(s.Contract.EffectiveFrom) || s.Contract.EffectiveUntil != nil && !l.CreatedAt.Before(*s.Contract.EffectiveUntil) || s.Supplier != s.Contract.Supplier || s.UpstreamModel != s.Contract.UpstreamModel || l.Model != s.Model || l.UpstreamModel != s.UpstreamModel || l.ChannelID == nil || *l.ChannelID != s.ChannelID || l.RequestType != RequestImage {
		return ErrValidation
	}
	decision := s.Decide(snapshot.Facts, l.Status, snapshot.RequestPath)
	if decision.State == ImageHold || decision != snapshot.Decision || l.ImageCount == nil || *l.ImageCount != decision.Quantity {
		return ErrValidation
	}
	selling, upstream, margin, err := s.Amounts(decision.Quantity)
	if err != nil {
		return err
	}
	if l.Cost != selling || l.UpstreamCost == nil || *l.UpstreamCost != upstream || l.GrossMargin == nil || *l.GrossMargin != margin || l.UnitPriceSnapshot == nil || *l.UnitPriceSnapshot != s.UnitPrice {
		return ErrValidation
	}
	return nil
}
