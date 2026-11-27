package wallet

import "time"

type OrderFunds struct {
 OrderID string
 UserID string
 Credited Amount
 Available Amount
 Reserved Amount
 Consumed Amount
 Withdrawn Amount
 Refunded Amount
 CreditedAt time.Time
}
type orderAllocation struct {OrderID string; Amount Amount; Resolved Amount}
