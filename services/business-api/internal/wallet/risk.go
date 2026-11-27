package wallet

import "errors"

// ErrRiskRestricted leaves balances unchanged while referral recovery is open.
var ErrRiskRestricted = errors.New("wallet conversion restricted by referral review")
