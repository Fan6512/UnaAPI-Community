package main

import (
	"context"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/reconciliation"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
)

type auditRecorder interface {
	RecordAuditLog(context.Context, risk.AuditLog) error
}

type auditAdapter struct {
	recorder auditRecorder
}

func (a auditAdapter) RecordFinding(ctx context.Context, finding reconciliation.Finding, at time.Time) error {
	after := make(map[string]any, len(finding.Detail)+2)
	for key, value := range finding.Detail {
		after[key] = value
	}
	after["code"] = finding.Code
	after["severity"] = finding.Severity
	return a.recorder.RecordAuditLog(ctx, risk.AuditLog{
		Action: "billing.reconciliation.finding", ResourceType: "billing", ResourceID: finding.ResourceID,
		Before: map[string]any{}, After: after, CreatedAt: at.UTC(),
	})
}