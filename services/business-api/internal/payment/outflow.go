package payment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type OutflowKind string

const (
	OutflowRefund     OutflowKind = "refund"
	OutflowWithdrawal OutflowKind = "withdrawal"
)

type OutflowState string

const (
	OutflowReserved  OutflowState = "reserved"
	OutflowUnknown   OutflowState = "unknown"
	OutflowSucceeded OutflowState = "succeeded"
	OutflowFailed    OutflowState = "failed"
)

type OutflowResultStatus string

const (
	OutflowResultPending            OutflowResultStatus = "pending"
	OutflowResultSucceeded          OutflowResultStatus = "succeeded"
	OutflowResultDefinitivelyFailed OutflowResultStatus = "definitively_failed"
	OutflowResultNotFound           OutflowResultStatus = "not_found"
	OutflowResultUnavailable        OutflowResultStatus = "unavailable"
)

type Outflow struct {
	ID                   string
	UserID               string
	Kind                 OutflowKind
	OrderID              string
	Amount               wallet.Amount
	Sources              wallet.SourceAmounts
	PaymentChannel       string `json:"-"`
	PaymentMethod        PaymentMethod
	PaymentOrderNo       string
	PaymentTransactionID string
	State                OutflowState
	FreezeTransactionID  string
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

type OutflowResult struct {
	RequestID            string
	Kind                 OutflowKind
	OrderID              string
	Amount               wallet.Amount
	PaymentChannel       string `json:"-"`
	PaymentMethod        PaymentMethod
	PaymentOrderNo       string
	PaymentTransactionID string
	Status               OutflowResultStatus
}

type OutflowRepository interface {
	ReserveOutflow(context.Context, Outflow) (Outflow, error)
	GetOutflow(context.Context, string) (Outflow, error)
	ClaimOutflow(context.Context, string, time.Time) (Outflow, bool, error)
	ResolveOutflow(context.Context, string, OutflowResult, time.Time) (Outflow, error)
}

// Separate from the real payment Gateway: no real refund/payout adapter is
// registered by this batch. Providers bind responses to the stable request and
// explicitly declare whether replaying Submit is idempotent.
type OutflowGateway interface {
	Submit(context.Context, Outflow) (OutflowResult, error)
	Query(context.Context, Outflow) (OutflowResult, error)
	SupportsIdempotentSubmit() bool
}

type OutflowService struct {
	repo    OutflowRepository
	gateway OutflowGateway
}

func NewOutflowService(repo OutflowRepository, gateway OutflowGateway) (*OutflowService, error) {
	if repo == nil || gateway == nil {
		return nil, ErrValidation
	}
	return &OutflowService{repo: repo, gateway: gateway}, nil
}

// ValidateOutflow validates caller-owned request fields. Original-payment
// routing fields are server snapshots and therefore must not be supplied.
func ValidateOutflow(o Outflow) error {
	if strings.TrimSpace(o.ID) != o.ID || o.ID == "" || len(o.ID) > 32 || o.UserID == "" || len(o.UserID) > 32 || o.Amount <= 0 || o.Amount > wallet.MaxAmount || o.CreatedAt.IsZero() {
		return ErrValidation
	}
	if o.PaymentChannel != "" || o.PaymentMethod != "" || o.PaymentOrderNo != "" || o.PaymentTransactionID != "" {
		return ErrValidation
	}
	if o.Kind != OutflowRefund && o.Kind != OutflowWithdrawal {
		return ErrValidation
	}
	if o.Kind == OutflowRefund && (o.OrderID == "" || len(o.OrderID) > 32) {
		return ErrValidation
	}
	if o.Kind == OutflowWithdrawal && o.OrderID != "" {
		return ErrValidation
	}
	return nil
}

func validatePersistedOutflow(o Outflow) error {
	request := o
	request.PaymentChannel = ""
	request.PaymentMethod = ""
	request.PaymentOrderNo = ""
	request.PaymentTransactionID = ""
	if err := ValidateOutflow(request); err != nil {
		return err
	}
	if o.Kind == OutflowRefund {
		if o.PaymentChannel == "" || (o.PaymentMethod != MethodAlipay && o.PaymentMethod != MethodWechat) || strings.TrimSpace(o.PaymentOrderNo) == "" || strings.TrimSpace(o.PaymentTransactionID) == "" {
			return ErrValidation
		}
	} else if o.PaymentChannel != "" || o.PaymentMethod != "" || o.PaymentOrderNo != "" || o.PaymentTransactionID != "" {
		return ErrValidation
	}
	return nil
}

func OutflowID(id, step string) string {
	sum := sha256.Sum256([]byte("outflow:" + id + ":" + step))
	return hex.EncodeToString(sum[:16])
}

func SameOutflowRequest(a, b Outflow) bool {
	return a.ID == b.ID && a.UserID == b.UserID && a.Kind == b.Kind && a.OrderID == b.OrderID && a.Amount == b.Amount
}

func SameOutflow(a, b Outflow) bool {
	return SameOutflowRequest(a, b) && a.PaymentChannel == b.PaymentChannel && a.PaymentMethod == b.PaymentMethod && a.PaymentOrderNo == b.PaymentOrderNo && a.PaymentTransactionID == b.PaymentTransactionID
}

func ResultForOutflow(o Outflow, status OutflowResultStatus) OutflowResult {
	return OutflowResult{
		RequestID: o.ID, Kind: o.Kind, OrderID: o.OrderID, Amount: o.Amount,
		PaymentChannel: o.PaymentChannel, PaymentMethod: o.PaymentMethod, PaymentOrderNo: o.PaymentOrderNo,
		PaymentTransactionID: o.PaymentTransactionID, Status: status,
	}
}

func ValidateOutflowResult(o Outflow, result OutflowResult) error {
	if err := validatePersistedOutflow(o); err != nil {
		return err
	}
	if result.RequestID != o.ID || result.Kind != o.Kind || result.OrderID != o.OrderID || result.Amount != o.Amount || result.PaymentChannel != o.PaymentChannel || result.PaymentMethod != o.PaymentMethod || result.PaymentOrderNo != o.PaymentOrderNo || result.PaymentTransactionID != o.PaymentTransactionID {
		return ErrValidation
	}
	switch result.Status {
	case OutflowResultPending, OutflowResultSucceeded, OutflowResultDefinitivelyFailed, OutflowResultNotFound, OutflowResultUnavailable:
		return nil
	default:
		return ErrValidation
	}
}

func (s *OutflowService) Request(ctx context.Context, o Outflow) (Outflow, error) {
	if err := ValidateOutflow(o); err != nil {
		return Outflow{}, err
	}
	return s.repo.ReserveOutflow(ctx, o)
}

func (s *OutflowService) Process(ctx context.Context, id string) (Outflow, error) {
	o, err := s.repo.GetOutflow(ctx, id)
	if err != nil {
		return Outflow{}, err
	}
	if o.State == OutflowSucceeded || o.State == OutflowFailed {
		return o, nil
	}

	claimed := false
	if o.State == OutflowReserved {
		o, claimed, err = s.repo.ClaimOutflow(ctx, id, time.Now().UTC())
		if err != nil {
			return Outflow{}, err
		}
	}

	// A callback or another worker may have resolved the outflow after the
	// claim. Re-read before making any provider call.
	o, err = s.repo.GetOutflow(ctx, id)
	if err != nil {
		return Outflow{}, err
	}
	if o.State == OutflowSucceeded || o.State == OutflowFailed {
		return o, nil
	}
	if o.State != OutflowUnknown {
		return Outflow{}, ErrInvalidStatus
	}

	var result OutflowResult
	if claimed {
		result, err = s.gateway.Submit(ctx, o)
	} else {
		result, err = s.gateway.Query(ctx, o)
		if err == nil {
			err = ValidateOutflowResult(o, result)
		}
		if err == nil && result.Status == OutflowResultNotFound && s.gateway.SupportsIdempotentSubmit() {
			o, err = s.repo.GetOutflow(ctx, id)
			if err == nil {
				switch o.State {
				case OutflowSucceeded, OutflowFailed:
					return o, nil
				case OutflowUnknown:
					result, err = s.gateway.Submit(ctx, o)
				default:
					return o, ErrInvalidStatus
				}
			}
		} else if err == nil && result.Status == OutflowResultNotFound {
			return o, ErrOutflowManualReview
		}
	}
	if err != nil {
		return o, err
	}
	if err = ValidateOutflowResult(o, result); err != nil {
		return o, err
	}

	switch result.Status {
	case OutflowResultSucceeded, OutflowResultDefinitivelyFailed:
		return s.repo.ResolveOutflow(ctx, id, result, time.Now().UTC())
	default:
		return o, nil
	}
}
