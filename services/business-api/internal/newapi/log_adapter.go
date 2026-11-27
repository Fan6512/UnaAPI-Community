package newapi

import (
	"context"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
)

// BillingLogAdapter 是内部只读计费日志边界；实现不得使用管理员 session cookie。
type BillingLogAdapter interface {
	ListBillingLogs(context.Context, ingest.PageRequest) (ingest.Page, error)
}

type DisabledBillingLogAdapter struct{}

func (DisabledBillingLogAdapter) ListBillingLogs(context.Context, ingest.PageRequest) (ingest.Page, error) {
	return ingest.Page{}, ErrNotConfigured
}