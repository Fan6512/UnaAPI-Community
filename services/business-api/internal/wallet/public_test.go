package wallet

import "testing"

func TestPublicProjectionRejectsCorruptBalancesAndEnums(t *testing.T) {
	for _, amount := range []Amount{-1, MaxAmount + 1} {
		for _, value := range []Wallet{{Balance: amount}, {FreezeBalance: amount}, {PromoBalance: amount}} {
			if _, err := publicWallet(value); err != errPublicProjection {
				t.Fatalf("wallet=%#v error=%v", value, err)
			}
		}
	}
	valid := Transaction{Type: TransactionConsume, BalanceScope: ScopeAvailable, Amount: -1}
	for name, mutate := range map[string]func(*Transaction){
		"unknown type":  func(v *Transaction) { v.Type = "future_type" },
		"unknown scope": func(v *Transaction) { v.BalanceScope = "future_scope" },
		"balance":       func(v *Transaction) { v.BalanceAfter = -1 },
		"freeze":        func(v *Transaction) { v.FreezeBalanceAfter = -1 },
		"promo":         func(v *Transaction) { v.PromoBalanceAfter = -1 },
		"amount range":  func(v *Transaction) { v.Amount = MaxAmount + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			value := valid
			mutate(&value)
			if _, err := publicPage(Page{Transactions: []Transaction{value}}); err != errPublicProjection {
				t.Fatalf("projection error=%v", err)
			}
		})
	}
	if _, err := publicPage(Page{Transactions: []Transaction{valid}}); err != nil {
		t.Fatalf("signed transaction rejected: %v", err)
	}
}
