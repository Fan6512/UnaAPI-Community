package wallet

// SourceAmounts uses the same fixed precision as the wallet. Activity is never
// eligible for an external outflow. Balance remains recharge + activity; promo
// is the separately displayed rebate balance.
type SourceAmounts struct {
	Recharge Amount `json:"recharge"`
	Activity Amount `json:"activity"`
	Rebate Amount `json:"rebate"`
}

func (s SourceAmounts) Total() Amount { return s.Recharge + s.Activity + s.Rebate }
func (s SourceAmounts) Valid() bool {
	return s.Recharge >= 0 && s.Activity >= 0 && s.Rebate >= 0 && s.Recharge <= MaxAmount && s.Activity <= MaxAmount && s.Rebate <= MaxAmount && s.Total() <= MaxAmount
}
func (w Wallet) AvailableSources() SourceAmounts {
	return SourceAmounts{Recharge:w.RebateEligibleBalance, Activity:w.Balance-w.RebateEligibleBalance, Rebate:w.PromoBalance}
}
func (w Wallet) SpendableBalance() Amount { return w.Balance+w.PromoBalance }
func (w Wallet) FrozenSources() SourceAmounts {
	return SourceAmounts{Recharge:w.RechargeFrozenBalance, Activity:w.FreezeBalance-w.RechargeFrozenBalance-w.PromoFrozenBalance, Rebate:w.PromoFrozenBalance}
}
func takeSources(available SourceAmounts, amount Amount) (SourceAmounts, error) {
	if !available.Valid() || amount <= 0 {
		return SourceAmounts{}, ErrValidation
	}
	if amount > available.Total() {
		return SourceAmounts{}, ErrInsufficientBalance
	}
	result := SourceAmounts{Activity:minAmount(amount, available.Activity)}
	amount -= result.Activity
	result.Recharge = minAmount(amount, available.Recharge)
	result.Rebate = amount-result.Recharge
	return result, nil
}
func minAmount(a,b Amount) Amount { if a < b { return a }; return b }
func subtractSources(a,b SourceAmounts) (SourceAmounts,error) {
	if !a.Valid() || !b.Valid() {
		return SourceAmounts{}, ErrValidation
	}
	n := SourceAmounts{Recharge:a.Recharge-b.Recharge, Activity:a.Activity-b.Activity, Rebate:a.Rebate-b.Rebate}
	if !n.Valid() { return SourceAmounts{},ErrInsufficientBalance }; return n,nil
}
func sumSources(a,b SourceAmounts) (SourceAmounts,error) {
	if !a.Valid() || !b.Valid() {
		return SourceAmounts{}, ErrValidation
	}
	n := SourceAmounts{Recharge:a.Recharge+b.Recharge,Activity:a.Activity+b.Activity,Rebate:a.Rebate+b.Rebate}
	if !n.Valid() { return SourceAmounts{},ErrAmountOverflow }; return n,nil
}

func applySourceTransition(current Wallet, mutation Mutation) (Wallet,Transaction,error) {
	m,err:=NormalizeMutation(mutation)
	if err!=nil { return Wallet{},Transaction{},err }
	a,f:=current.AvailableSources(),current.FrozenSources()
	if !a.Valid() || !f.Valid() { return Wallet{},Transaction{},ErrAmountOverflow }
	t:=Transaction{ID:m.TransactionID,UserID:m.UserID,WalletID:current.ID,Type:m.Type,TransactionNo:m.TransactionNo,RelatedOrderID:m.RelatedOrderID,RelatedLogID:m.RelatedLogID,RelatedTransactionID:m.RelatedTransactionID,FundingSource:m.FundingSource,RebateBusinessDate:m.RebateBusinessDate,CreatedAt:m.CreatedAt.UTC(),RequestedSources:m.Sources,Amount:expectedTransactionAmount(m),BalanceScope:ScopeAvailable}
	s:=m.Sources
	switch m.Type {
	case TransactionRecharge,TransactionRefund:
		if m.FundingSource==FundingSourcePayment { s=SourceAmounts{Recharge:m.Amount} } else { s=SourceAmounts{Activity:m.Amount} }
		a,err=sumSources(a,s)
	case TransactionPromoCredit:
		s=SourceAmounts{Rebate:m.Amount}; a,err=sumSources(a,s); t.BalanceScope=ScopeTransfer
	case TransactionPromoConvert:
		// Rebate is directly spendable. Conversion must not erase its provenance.
		return Wallet{},Transaction{},ErrInvalidFundingSource
	case TransactionAdjust:
		if m.Amount>0 { s=SourceAmounts{Activity:m.Amount}; a,err=sumSources(a,s) } else { s=SourceAmounts{Activity:-m.Amount}; a,err=subtractSources(a,s) }
	case TransactionConsume,TransactionFreeze:
		pool:=a
		if m.ConsumeFrom==ScopeFrozen { pool=f }
		if s.Total()==0 { s,err=takeSources(pool,m.Amount) }
		if err!=nil { break }
		if m.ConsumeFrom==ScopeFrozen { f,err=subtractSources(f,s) } else { a,err=subtractSources(a,s) }
		if err!=nil { break }
		if m.Type==TransactionFreeze { f,err=sumSources(f,s);t.BalanceScope=ScopeTransfer } else { t.BalanceScope=m.ConsumeFrom; t.RebateBasisDelta=s.Recharge }
	case TransactionUnfreeze,TransactionFreezeRefund,TransactionOutflow:
		if s.Total()==0 { return Wallet{},Transaction{},ErrValidation }
		if m.Type==TransactionOutflow && s.Activity!=0 { return Wallet{},Transaction{},ErrInvalidFundingSource }
		f,err=subtractSources(f,s)
		if err==nil && m.Type!=TransactionOutflow { a,err=sumSources(a,s);t.BalanceScope=ScopeTransfer } else { t.BalanceScope=ScopeFrozen }
	case TransactionRebateReverse:
		s=SourceAmounts{Rebate:m.Amount};a,err=subtractSources(a,s);t.BalanceScope=ScopeTransfer
	default: return Wallet{},Transaction{},ErrValidation
	}
	if err!=nil { return Wallet{},Transaction{},err }
	if a.Total()>MaxAmount-f.Total() { return Wallet{},Transaction{},ErrAmountOverflow }
	n:=current
	n.Balance=a.Recharge+a.Activity; n.PromoBalance=a.Rebate; n.RebateEligibleBalance=a.Recharge
	n.FreezeBalance=f.Total();n.RechargeFrozenBalance=f.Recharge;n.PromoFrozenBalance=f.Rebate
	n.Version++;n.UpdatedAt=m.CreatedAt.UTC()
	t.Sources=s;t.RebateEligibleDelta=n.RebateEligibleBalance-current.RebateEligibleBalance
	t.BalanceAfter=n.Balance;t.FreezeBalanceAfter=n.FreezeBalance;t.PromoBalanceAfter=n.PromoBalance;t.RebateEligibleBalanceAfter=n.RebateEligibleBalance
	if t.RebateBasisDelta!=0 && t.RebateBusinessDate==nil { return Wallet{},Transaction{},ErrValidation }
	return n,t,nil
}
