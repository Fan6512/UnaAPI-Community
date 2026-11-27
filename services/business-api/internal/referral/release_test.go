package referral

import (
	"testing"
)

func TestRebateAmountFromBasisUsesSingleDomainFormula(t *testing.T) {
	if got := RebateAmountFromBasis(10_001, 500); got != 500 {
		t.Fatalf("unexpected rounded rebate amount: %d", got)
	}
}
