package payment

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

var ErrInvalidCursor = errors.New("invalid payment cursor")
var errPublicProjection = errors.New("invalid payment public projection")

type RechargeRecord struct {
	OrderID    string        `json:"-"`
	CreditedAt time.Time     `json:"credited_at"`
	Amount     wallet.Amount `json:"amount"`
	Source     string        `json:"source"`
}

type RechargeRecordCursor struct {
	CreditedAt time.Time
	OrderID    string
}

type CreditedRechargeReader interface {
	ListCreditedRecharges(context.Context, string, int, *RechargeRecordCursor) ([]RechargeRecord, error)
}

type RechargeRecordPage struct {
	Records    []RechargeRecord `json:"records"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

type rechargeCursorPayload struct {
	CreditedAt string `json:"credited_at"`
	OrderID    string `json:"order_id"`
}

func (s *service) ListRechargeRecords(ctx context.Context, userID, cursor string, limit int) (RechargeRecordPage, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return RechargeRecordPage{}, ErrValidation
	}
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		return RechargeRecordPage{}, ErrValidation
	}
	decoded, err := decodeRechargeCursor(cursor)
	if err != nil {
		return RechargeRecordPage{}, err
	}
	reader, ok := s.repo.(CreditedRechargeReader)
	if !ok {
		return RechargeRecordPage{}, errPublicProjection
	}
	items, err := reader.ListCreditedRecharges(ctx, userID, limit+1, decoded)
	if err != nil {
		return RechargeRecordPage{}, fmt.Errorf("%w: %w", errPublicProjection, err)
	}
	if items == nil {
		items = []RechargeRecord{}
	}
	for _, item := range items {
		if item.Amount < 0 || item.Amount > wallet.MaxAmount || (item.Source != "recharge" && item.Source != "recharge_code") {
			return RechargeRecordPage{}, errPublicProjection
		}
	}
	page := RechargeRecordPage{Records: items}
	if len(items) > limit {
		page.Records = items[:limit]
		last := page.Records[len(page.Records)-1]
		page.NextCursor = encodeRechargeCursor(RechargeRecordCursor{CreditedAt: last.CreditedAt, OrderID: last.OrderID})
	}
	return page, nil
}

func encodeRechargeCursor(cursor RechargeRecordCursor) string {
	raw, _ := json.Marshal(rechargeCursorPayload{CreditedAt: cursor.CreditedAt.UTC().Format(time.RFC3339Nano), OrderID: cursor.OrderID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeRechargeCursor(value string) (*RechargeRecordCursor, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if len(value) > 512 {
		return nil, ErrInvalidCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, ErrInvalidCursor
	}
	var payload rechargeCursorPayload
	if json.Unmarshal(raw, &payload) != nil || strings.TrimSpace(payload.OrderID) == "" || len(payload.OrderID) > 32 {
		return nil, ErrInvalidCursor
	}
	creditedAt, err := time.Parse(time.RFC3339Nano, payload.CreditedAt)
	if err != nil {
		return nil, ErrInvalidCursor
	}
	return &RechargeRecordCursor{CreditedAt: creditedAt.UTC(), OrderID: payload.OrderID}, nil
}
