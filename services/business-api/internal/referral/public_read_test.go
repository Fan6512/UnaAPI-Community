package referral

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

type dailyReadFailureRepository struct {
	*MemoryStore
	err error
}

func (r dailyReadFailureRepository) ListDailySettlements(context.Context, string, int, *DailySettlementCursor) ([]DailySettlement, error) {
	return nil, r.err
}

func TestDailyReadPreservesProjectionAndRepositoryErrors(t *testing.T) {
	cause := errors.New("sql secret")
	service, err := NewService(dailyReadFailureRepository{MemoryStore: NewMemoryStore(), err: cause})
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.ListDailySettlements(context.Background(), "owner", "", 20)
	if !errors.Is(err, errPublicProjection) || !errors.Is(err, cause) {
		t.Fatalf("error chain=%v", err)
	}
}

func TestPublicOverviewRejectsInvalidOwnerData(t *testing.T) {
	valid := Overview{Profile: Profile{Role: RoleUser, AgentStatus: AgentStatusNone}}
	for name, mutate := range map[string]func(*Overview){
		"role":             func(v *Overview) { v.Profile.Role = "future_role" },
		"agent status":     func(v *Overview) { v.Profile.AgentStatus = "future_status" },
		"negative account": func(v *Overview) { v.CommissionAccount.PendingAmount = -1 },
		"large account":    func(v *Overview) { v.CommissionAccount.AvailableAmount = 1000000000000 },
		"payout method":    func(v *Overview) { v.CurrentRule = &Rule{DefaultPayoutMethod: "future_method"} },
		"negative threshold": func(v *Overview) {
			v.CurrentRule = &Rule{DefaultPayoutMethod: PayoutMethodAlipayManual, WithdrawMinAmount: -1}
		},
		"rate": func(v *Overview) {
			v.CurrentRule = &Rule{DefaultPayoutMethod: PayoutMethodAlipayManual, UserRebateRateBPS: 10001}
		},
	} {
		t.Run(name, func(t *testing.T) {
			value := valid
			mutate(&value)
			if _, err := publicOverview(value); err != errPublicProjection {
				t.Fatalf("error=%v", err)
			}
		})
	}
}

func TestDailyReadPreservesHistoricalFactsAndRejectsCorruption(t *testing.T) {
	store := NewMemoryStore()
	service, _ := NewService(store)
	valid := DailySettlement{ID: "snapshot", InviterUserID: "owner", Date: "2026-09-19", RateBPS: 1250, Basis: 10000, Target: 1000, Applied: 2000, Status: DailyManualReview}
	store.dailySettlements["snapshot"] = valid
	page, err := service.ListDailySettlements(context.Background(), "owner", "", 20)
	if err != nil || len(page.Settlements) != 1 || page.Settlements[0].AppliedAmount != 2000 || page.Settlements[0].TargetAmount != 1000 || page.Settlements[0].RateBPS != 1250 || !reflect.DeepEqual(store.dailySettlements["snapshot"], valid) {
		t.Fatalf("snapshot changed: page=%#v err=%v", page, err)
	}
	for name, mutate := range map[string]func(*DailySettlement){
		"status":  func(v *DailySettlement) { v.Status = "future_status" },
		"basis":   func(v *DailySettlement) { v.Basis = -1 },
		"target":  func(v *DailySettlement) { v.Target = -1 },
		"applied": func(v *DailySettlement) { v.Applied = -1 },
		"rate":    func(v *DailySettlement) { v.RateBPS = 10001 },
		"date":    func(v *DailySettlement) { v.Date = "2026-2-3" },
	} {
		t.Run(name, func(t *testing.T) {
			value := valid
			mutate(&value)
			store.dailySettlements["snapshot"] = value
			if _, err := service.ListDailySettlements(context.Background(), "owner", "", 20); err != errPublicProjection {
				t.Fatalf("error=%v", err)
			}
		})
	}
}
