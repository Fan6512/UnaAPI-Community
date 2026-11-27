package wallet

// ValidateResolution limits every source to the original freeze minus its
// earlier resolutions. It permits partial consume followed by partial release.
func ValidateResolution(original Transaction,resolved []Transaction,m Mutation) error {
 if original.UserID!=m.UserID || original.Type!=TransactionFreeze{return ErrValidation}
 remaining:=original.Sources
 var err error
 for _,t:=range resolved {remaining,err=subtractSources(remaining,t.Sources);if err!=nil{return ErrAmountOverflow}}
 if m.Sources.Total()!=m.Amount{return ErrValidation}

	// A partial consume keeps the reservation's original source order. Callers
	// cannot select recharge first and manufacture a larger rebate basis.
	if m.Type == TransactionConsume && m.ConsumeFrom == ScopeFrozen {
		expected, takeErr := takeSources(remaining, m.Amount)
		if takeErr != nil {
			return takeErr
		}
		if m.Sources != expected {
			return ErrInvalidFundingSource
		}
	}
 _,err=subtractSources(remaining,m.Sources);return err
}
func IsResolution(m Mutation)bool{return m.Type==TransactionUnfreeze||m.Type==TransactionFreezeRefund||m.Type==TransactionOutflow||(m.Type==TransactionConsume&&m.ConsumeFrom==ScopeFrozen)}
