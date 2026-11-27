package billing

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"reflect"
	"regexp"
	"strings"
	"time"
)

type ImageDecisionState string

const (
	ImageBillable      ImageDecisionState = "BILLABLE"
	ImageFailedCharged ImageDecisionState = "FAILED_CHARGED"
	ImageConfirmedZero ImageDecisionState = "CONFIRMED_ZERO"
	ImageHold          ImageDecisionState = "HOLD"
)

type ImageDecision struct {
	State    ImageDecisionState `json:"state"`
	Quantity int64              `json:"quantity"`
	Reason   string             `json:"reason,omitempty"`
}

// 本轮只实现隔离合同；真实接受链与供应商收费依据尚未获证。
type ImagePricingContract struct {
	Version          int         `json:"version"`
	FixtureOnly      bool        `json:"fixture_only"`
	Revision         uint64      `json:"revision"`
	PricingID        string      `json:"pricing_id"`
	EvidenceRef      string      `json:"evidence_ref"`
	Currency         string      `json:"currency"`
	Unit             PricingUnit `json:"unit"`
	SellingPrice     *Price      `json:"selling_price"`
	ProcurementPrice *Price      `json:"procurement_price"`
	CostRatio        Ratio       `json:"cost_ratio"`
	Operation        string      `json:"operation"`
	Size             string      `json:"size"`
	SuccessRule      string      `json:"success_rule"`
	ZeroOutputRule   string      `json:"zero_output_rule"`
	InputImageRule   string      `json:"input_image_rule"`
	FailureRule      string      `json:"failure_rule"`
	TimeoutRule      string      `json:"timeout_rule"`
	PartialRule      string      `json:"partial_rule"`
}

func (c ImagePricingContract) Validate() error {
	if c.PricingID == "" || len(c.PricingID) > 32 {
		return fmt.Errorf("%w: image pricing identity missing", ErrValidation)
	}
	if c.Version != 1 || !c.FixtureOnly || c.Revision == 0 || !strings.HasPrefix(c.EvidenceRef, "fixture:") || len(c.EvidenceRef) > 160 || strings.ContainsAny(c.EvidenceRef, "\r\n") || c.Currency != "CNY" || c.Unit != PerImage || c.SellingPrice == nil || c.ProcurementPrice == nil || !validSellingPrice(c.SellingPrice) || !validSellingPrice(c.ProcurementPrice) || c.CostRatio <= 0 || c.CostRatio > 999999 || (c.Operation != "generation" && c.Operation != "edit") || (c.Size != "NOT_APPLICABLE" && !imageSize.MatchString(c.Size)) {
		return fmt.Errorf("%w: unsupported image pricing contract", ErrValidation)
	}
	// 固定有限规则；未知值不推断收费，也不添加通用表达式语言。
	if c.SuccessRule != "final_output" || c.ZeroOutputRule != "confirmed_zero" || c.InputImageRule != "NOT_APPLICABLE" || c.FailureRule != "hold" || c.TimeoutRule != "hold" || c.PartialRule != "hold" {
		return fmt.Errorf("%w: unconfirmed image charge rules", ErrValidation)
	}
	return nil
}

// DecideImageCharge 不使用请求 n、预留量、legacy image_count 或原生 quota 作为账单数量。
func DecideImageCharge(f *ImageFacts, status RequestStatus, isStream bool, path string, c ImagePricingContract) ImageDecision {
	hold := func(reason string) ImageDecision { return ImageDecision{State: ImageHold, Reason: reason} }
	if c.Validate() != nil {
		return hold("contract_unconfirmed")
	}
	return decideImageCharge(f, status, path, c.Operation, c.Size, c.ZeroOutputRule)
}

func decideImageCharge(f *ImageFacts, status RequestStatus, path, operation, size, zeroRule string) ImageDecision {
	hold := func(reason string) ImageDecision { return ImageDecision{State: ImageHold, Reason: reason} }
	if f == nil || f.Validate() != nil {
		return hold("facts_missing_or_invalid")
	}
	if status != RequestSuccess || f.State != "complete" || f.Source != "response_data" || f.Submission != "responded" || f.Reason != "" || f.OutputCount == nil {
		return hold("final_response_unconfirmed")
	}
	if ImageOperation(path) != operation || f.Operation != operation {
		return hold("operation_mismatch")
	}
	if f.DeclaredCount != nil && *f.DeclaredCount != *f.OutputCount || f.ObservedItems != nil && *f.ObservedItems != *f.OutputCount || *f.OutputCount > 128 {
		return hold("output_count_conflict")
	}
	if int64(len(f.OutputSizes)) > *f.OutputCount {
		return hold("output_size_count_conflict")
	}
	if size != "NOT_APPLICABLE" {
		if f.RequestedSize != size {
			return hold("size_unconfirmed")
		}
		if *f.OutputCount > 0 && (f.OutputSpecSource != "decoded_payload" || int64(len(f.OutputSizes)) != *f.OutputCount) {
			return hold("output_size_unconfirmed")
		}
		for _, size := range f.OutputSizes {
			if size != f.RequestedSize {
				return hold("output_size_mismatch")
			}
		}
	}
	if *f.OutputCount == 0 {
		if zeroRule != "confirmed_zero" {
			return hold("zero_output_unconfirmed")
		}
		return ImageDecision{State: ImageConfirmedZero}
	}
	return ImageDecision{State: ImageBillable, Quantity: *f.OutputCount}
}

var imageBindingID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,100}$`)
var imageBindingTokenID = regexp.MustCompile(`^[1-9][0-9]{0,63}$`)

type ImageRequestBinding struct {
	RequestID      string               `json:"request_id"`
	NewAPITokenID  string               `json:"newapi_token_id"`
	UserID         string               `json:"user_id"`
	APIKeyID       string               `json:"api_key_id"`
	PublicModel    string               `json:"public_model"`
	UpstreamModel  string               `json:"upstream_model"`
	ChannelID      uint64               `json:"channel_id"`
	AcceptedAt     time.Time            `json:"accepted_at"`
	RequestedCount int64                `json:"requested_count"`
	RequestedSize  string               `json:"requested_size,omitempty"`
	Contract       ImagePricingContract `json:"contract"`
}

func (b ImageRequestBinding) Validate() error {
	if !imageBindingID.MatchString(b.RequestID) || !imageBindingTokenID.MatchString(b.NewAPITokenID) || b.UserID == "" || len(b.UserID) > 32 || b.APIKeyID == "" || len(b.APIKeyID) > 32 || b.PublicModel == "" || len(b.PublicModel) > 100 || b.UpstreamModel == "" || len(b.UpstreamModel) > 100 || strings.ContainsAny(b.PublicModel+b.UpstreamModel, "\r\n") || b.ChannelID == 0 || b.AcceptedAt.IsZero() || b.RequestedCount < 1 || b.RequestedCount > 128 || b.RequestedSize != "" && !imageSize.MatchString(b.RequestedSize) {
		return fmt.Errorf("%w: incomplete image request binding", ErrValidation)
	}
	return b.Contract.Validate()
}

type ImageBillingSnapshot struct {
	Version          int                 `json:"version"`
	Mode             string              `json:"mode,omitempty"`
	Fixed            *FixedImageSnapshot `json:"fixed,omitempty"`
	RequestID        string              `json:"request_id,omitempty"`
	Binding          ImageRequestBinding `json:"binding"`
	Facts            *ImageFacts         `json:"facts"`
	RequestPath      string              `json:"request_path"`
	IsStream         bool                `json:"is_stream"`
	LegacyImageCount *int64              `json:"legacy_image_count,omitempty"`
	Decision         ImageDecision       `json:"decision"`
}

func ImageAmounts(quantity int64, c ImagePricingContract) (selling, upstream, margin Price, err error) {
	if err = c.Validate(); err != nil {
		return
	}
	return imageAmounts(quantity, *c.SellingPrice, *c.ProcurementPrice, c.CostRatio)
}

func imageAmounts(quantity int64, sellingPrice, procurementPrice Price, ratio Ratio) (selling, upstream, margin Price, err error) {
	if ratio <= 0 || ratio > 999999 {
		return 0, 0, 0, ErrValidation
	}
	if selling, err = ComputeUnitCost(quantity, sellingPrice); err != nil {
		return
	}
	var base Price
	if base, err = ComputeUnitCost(quantity, procurementPrice); err != nil {
		return
	}
	upstream, err = boundedCost(divRoundHalfUp(new(big.Int).Mul(big.NewInt(int64(base)), big.NewInt(int64(ratio))), bigRatioScale))
	margin = selling - upstream
	return
}

func (s *ImageBillingSnapshot) ValidateLog(l RequestLog) error {
	if s != nil && s.Version == 3 && s.Mode == "historical_revision" && s.Fixed != nil && l.RequestPriceSnapshot != nil {
		return l.RequestPriceSnapshot.ValidateLog(l)
	}
	if s != nil && s.Version == 2 && s.Mode == "fixed_contract" && s.Fixed != nil {
		return s.Fixed.ValidateLog(l, s)
	}
	if s == nil || s.Version != 1 || s.Binding.Validate() != nil || s.Facts == nil || s.Facts.RequestedCount != s.Binding.RequestedCount || s.Facts.RequestedSize != s.Binding.RequestedSize || s.Binding.AcceptedAt.After(l.CreatedAt) || s.Binding.NewAPITokenID != l.NewAPITokenID || s.Binding.UserID != l.UserID || s.Binding.APIKeyID != l.APIKeyID || s.Binding.PublicModel != l.Model || s.Binding.UpstreamModel != l.UpstreamModel || l.ChannelID == nil || s.Binding.ChannelID != *l.ChannelID || l.RequestType != RequestImage {
		return fmt.Errorf("%w: image binding mismatch", ErrValidation)
	}
	decision := DecideImageCharge(s.Facts, l.Status, s.IsStream, s.RequestPath, s.Binding.Contract)
	if decision.State == ImageHold || decision != s.Decision || l.ImageCount == nil || *l.ImageCount != decision.Quantity {
		return fmt.Errorf("%w: image charge not confirmed", ErrValidation)
	}
	selling, upstream, margin, err := ImageAmounts(decision.Quantity, s.Binding.Contract)
	if err != nil {
		return err
	}
	if l.Cost != selling || l.UpstreamCost == nil || *l.UpstreamCost != upstream || l.GrossMargin == nil || *l.GrossMargin != margin || l.UnitPriceSnapshot == nil || *l.UnitPriceSnapshot != *s.Binding.Contract.SellingPrice || l.InputPriceSnapshot != nil || l.OutputPriceSnapshot != nil || l.CachedInputPriceSnapshot != nil {
		return fmt.Errorf("%w: image monetary snapshot mismatch", ErrValidation)
	}
	return nil
}

func EncodeImageSnapshot(s *ImageBillingSnapshot) ([]byte, error) {
	if s == nil {
		return nil, nil
	}
	return json.Marshal(s)
}

func DecodeImageSnapshot(raw []byte) (*ImageBillingSnapshot, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var s ImageBillingSnapshot
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return nil, fmt.Errorf("%w: invalid image snapshot", ErrValidation)
	}
	var extra any
	if d.Decode(&extra) != io.EOF || (s.Version != 1 && s.Version != 2 && s.Version != 3) {
		return nil, fmt.Errorf("%w: unsupported image snapshot", ErrValidation)
	}
	if s.Version == 2 && (s.Mode != "fixed_contract" || s.Fixed == nil || s.RequestID == "" || !reflect.DeepEqual(s.Binding, ImageRequestBinding{})) || s.Version == 1 && (s.Mode != "" || s.Fixed != nil) {
		return nil, fmt.Errorf("%w: image snapshot mode mismatch", ErrValidation)
	}
	if s.Version == 3 && (s.Mode != "historical_revision" || s.Fixed == nil || s.RequestID == "" || !reflect.DeepEqual(s.Binding, ImageRequestBinding{})) {
		return nil, ErrValidation
	}
	return &s, nil
}

func SameImageSnapshot(a, b *ImageBillingSnapshot) bool { return reflect.DeepEqual(a, b) }

func SameImageRequestFact(a, b RequestLog) bool {
	// 已结算标志和内部随机 ID 不属于源消费事实。
	a.ID = ""
	b.ID = ""
	a.IsBilled = false
	b.IsBilled = false
	a.BilledAt = nil
	b.BilledAt = nil
	a.CreatedAt = a.CreatedAt.UTC().Truncate(time.Second)
	b.CreatedAt = b.CreatedAt.UTC().Truncate(time.Second)
	return reflect.DeepEqual(a, b)
}
