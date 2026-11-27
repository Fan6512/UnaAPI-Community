package billing

import (
	"context"
	"errors"
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type reservedImageLogs struct {
	RequestLogRepository
	handled bool
	result  SettleResult
	err     error
	calls   int
}

func (r *reservedImageLogs) SettleReservedImage(context.Context, RequestLog) (SettleResult, bool, error) {
	r.calls++
	return r.result, r.handled, r.err
}

func TestReservedImageSettlementNeverFallsBackToAvailableBalance(t *testing.T) {
	ctx := context.Background()
	base := NewMemory()
	logs := &reservedImageLogs{RequestLogRepository: base, handled: true, result: SettleResult{Charged: 5000}}
	walletService, err := wallet.NewService(wallet.NewMemoryRepository())
	if err != nil {
		t.Fatal(err)
	}
	settlement, err := NewSettlement(logs, walletService)
	if err != nil {
		t.Fatal(err)
	}
	log := validLog("reserved-image-log")
	stored, _, err := base.InsertIdempotent(ctx, log)
	if err != nil {
		t.Fatal(err)
	}
	result, err := settlement.Settle(ctx, stored)
	if err != nil || result.Charged != 5000 || logs.calls != 1 {
		t.Fatalf("reserved settlement result=%+v calls=%d err=%v", result, logs.calls, err)
	}
	if got := balance(t, walletService, stored.UserID); got != 0 {
		t.Fatalf("reserved flow must not take legacy available-balance debit: %s", got)
	}
	unbilled, err := base.ListUnbilled(ctx, 10)
	if err != nil || len(unbilled) != 0 {
		t.Fatalf("reserved log not marked billed: %d %v", len(unbilled), err)
	}
}

func TestReservedImageSettlementErrorDoesNotFallBack(t *testing.T) {
	ctx := context.Background()
	base := NewMemory()
	logs := &reservedImageLogs{RequestLogRepository: base, handled: true, err: errors.Join(ErrSettlementInvalidFact, ErrValidation)}
	walletService, err := wallet.NewService(wallet.NewMemoryRepository())
	if err != nil {
		t.Fatal(err)
	}
	settlement, err := NewSettlement(logs, walletService)
	if err != nil {
		t.Fatal(err)
	}
	log := validLog("reserved-image-unmatched")
	log.Cost = 500000
	stored, _, err := base.InsertIdempotent(ctx, log)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := settlement.Settle(ctx, stored); !errors.Is(err, ErrSettlementInvalidFact) {
		t.Fatalf("expected fail-closed invalid fact, got %v", err)
	}
	if logs.calls != 1 || balance(t, walletService, stored.UserID) != 0 {
		t.Fatal("reserved mismatch reached legacy wallet debit")
	}
	unbilled, err := base.ListUnbilled(ctx, 10)
	if err != nil || len(unbilled) != 1 {
		t.Fatalf("mismatched log should remain unbilled: %d %v", len(unbilled), err)
	}
}
