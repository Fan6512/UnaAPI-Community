package billing

import "time"

// RequestPriceIdentity 是 Fork 服务端接受事实，不接收用户传来的金额或档位。
type RequestPriceIdentity struct {
	Version               int       `json:"version"`
	RequestID             string    `json:"request_id"`
	AcceptedAt            time.Time `json:"accepted_at"`
	PublicModel           string    `json:"public_model"`
	PricingID             string    `json:"pricing_id"`
	PricingRevision       uint64    `json:"pricing_revision"`
	AcceptanceOperationID string    `json:"acceptance_operation_id"`
	GateGeneration        uint64    `json:"gate_generation"`
}

// ExecutionIdentity 指向成功尝试的已应用镜像，不替代首次接受的销售版本。
type ExecutionIdentity struct {
	OperationID    string `json:"operation_id"`
	MappingID      string `json:"mapping_id"`
	MappingVersion uint64 `json:"mapping_version"`
}

func (e *ExecutionIdentity) Validate() error {
	if e == nil || !imageBindingID.MatchString(e.OperationID) || !imageBindingID.MatchString(e.MappingID) || e.MappingVersion == 0 {
		return ErrValidation
	}
	return nil
}

func (p *RequestPriceIdentity) Validate() error {
	if p == nil || p.Version != 1 || !imageBindingID.MatchString(p.RequestID) || !imageBindingID.MatchString(p.PublicModel) || !imageBindingID.MatchString(p.PricingID) || !imageBindingID.MatchString(p.AcceptanceOperationID) || p.PricingRevision == 0 || p.GateGeneration == 0 || p.AcceptedAt.IsZero() {
		return ErrValidation
	}
	_, offset := p.AcceptedAt.Zone()
	if offset != 0 {
		return ErrValidation
	}
	return nil
}
