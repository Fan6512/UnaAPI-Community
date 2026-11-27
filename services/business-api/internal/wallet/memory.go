package wallet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"sync"
	"time"
)

type MemoryRepository struct {
	mu               sync.RWMutex
	wallets          map[string]Wallet
	transactions     map[string][]Transaction
	transactionsByNo map[string]Transaction
	transactionsByID map[string]Transaction
	orderFunds       map[string]OrderFunds
	orderAllocations map[string][]orderAllocation
	outboxEvents     map[string]MemoryOutboxEvent
}

type MemoryOutboxEvent struct {
	ID, AggregateID, TransactionID, Status string
	CreatedAt                              time.Time
}

// MemoryMutationTx is a user-scoped staged wallet view. Its state is published
// only after the callback passed to WithMutationTx succeeds.
type MemoryMutationTx struct {
	repo                  *MemoryRepository
	userID                string
	globalTransactionByID map[string]string
	globalOrderOwner      map[string]string
	allTransactions       map[string][]Transaction
	publish               []func()
}

func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{
		wallets: map[string]Wallet{}, transactions: map[string][]Transaction{}, transactionsByNo: map[string]Transaction{}, transactionsByID: map[string]Transaction{},
		orderFunds: map[string]OrderFunds{}, orderAllocations: map[string][]orderAllocation{},
		outboxEvents: map[string]MemoryOutboxEvent{},
	}
}

func (r *MemoryRepository) WithMutationTx(ctx context.Context, userID string, fn func(*MemoryMutationTx) error) error {
	if userID == "" || fn == nil {
		return ErrValidation
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	staged := NewMemoryRepository()
	if current, ok := r.wallets[userID]; ok {
		staged.wallets[userID] = current
	}
	for _, transaction := range r.transactions[userID] {
		cloned := cloneTransaction(transaction)
		staged.transactions[userID] = append(staged.transactions[userID], cloned)
		staged.transactionsByID[cloned.ID] = cloned
	}
	for transactionNo, transaction := range r.transactionsByNo {
		staged.transactionsByNo[transactionNo] = cloneTransaction(transaction)
	}
	globalTransactionByID := make(map[string]string, len(r.transactionsByID))
	for transactionID, transaction := range r.transactionsByID {
		globalTransactionByID[transactionID] = transaction.TransactionNo
	}
	globalOrderOwner := make(map[string]string, len(r.orderFunds))
	for orderID, funds := range r.orderFunds {
		globalOrderOwner[orderID] = funds.UserID
		if funds.UserID == userID {
			staged.orderFunds[orderID] = funds
		}
	}
	allTransactions := make(map[string][]Transaction, len(r.transactions))
	for owner, transactions := range r.transactions {
		for _, transaction := range transactions {
			allTransactions[owner] = append(allTransactions[owner], cloneTransaction(transaction))
		}
	}
	for id, event := range r.outboxEvents {
		staged.outboxEvents[id] = event
	}
	for transactionID := range staged.transactionsByID {
		staged.orderAllocations[transactionID] = append([]orderAllocation(nil), r.orderAllocations[transactionID]...)
	}

	view := &MemoryMutationTx{
		repo: staged, userID: userID,
		globalTransactionByID: globalTransactionByID,
		globalOrderOwner:      globalOrderOwner,
		allTransactions:       allTransactions,
	}
	if err := fn(view); err != nil {
		return err
	}

	if current, ok := staged.wallets[userID]; ok {
		r.wallets[userID] = current
	}
	r.transactions[userID] = append([]Transaction(nil), staged.transactions[userID]...)
	for _, transaction := range staged.transactions[userID] {
		persisted := cloneTransaction(transaction)
		r.transactionsByNo[persisted.TransactionNo] = persisted
		r.transactionsByID[persisted.ID] = persisted
		r.orderAllocations[persisted.ID] = append([]orderAllocation(nil), staged.orderAllocations[persisted.ID]...)
	}
	for orderID, funds := range r.orderFunds {
		if funds.UserID == userID {
			delete(r.orderFunds, orderID)
		}
	}
	for orderID, funds := range staged.orderFunds {
		r.orderFunds[orderID] = funds
	}
	for id, event := range staged.outboxEvents {
		r.outboxEvents[id] = event
	}
	for _, publish := range view.publish {
		publish()
	}
	return nil
}

func (tx *MemoryMutationTx) ApplyMutation(mutation Mutation) (ApplyResult, error) {
	if mutation.UserID != tx.userID {
		return ApplyResult{}, ErrValidation
	}
	normalized, err := NormalizeMutation(mutation)
	if err != nil {
		return ApplyResult{}, err
	}
	if transactionNo, ok := tx.globalTransactionByID[normalized.TransactionID]; ok && transactionNo != normalized.TransactionNo {
		return ApplyResult{}, ErrIdempotencyConflict
	}
	if normalized.Type == TransactionRecharge && normalized.FundingSource == FundingSourcePayment && normalized.RelatedOrderID != nil {
		if owner, ok := tx.globalOrderOwner[*normalized.RelatedOrderID]; ok && owner != normalized.UserID {
			return ApplyResult{}, ErrIdempotencyConflict
		}
	}
	return tx.repo.applyMutationLocked(normalized)
}

func (tx *MemoryMutationTx) TransactionByNo(transactionNo string) (Transaction, bool) {
	transaction, ok := tx.repo.transactionsByNo[transactionNo]
	if !ok || transaction.UserID != tx.userID {
		return Transaction{}, false
	}
	return cloneTransaction(transaction), true
}

func (tx *MemoryMutationTx) OrderFunds(orderID string) (OrderFunds, bool) {
	funds, ok := tx.repo.orderFunds[orderID]
	return funds, ok
}

func (tx *MemoryMutationTx) Wallet() (Wallet, bool) {
	value, ok := tx.repo.wallets[tx.userID]
	return value, ok
}

// OnPublish 把外部内存事实并入同一个不可失败的发布点。回调不得执行 I/O。
func (tx *MemoryMutationTx) OnPublish(publish func()) {
	if publish != nil {
		tx.publish = append(tx.publish, publish)
	}
}

// RebateBasis 聚合调用期间已锁定的真实钱包流水快照。
func (tx *MemoryMutationTx) RebateBasis(userID string, start, _ time.Time) Amount {
	var total Amount
	for _, transaction := range tx.allTransactions[userID] {
		if transaction.RebateBusinessDate == nil {
			continue
		}
		if transaction.RebateBusinessDate.Format("2006-01-02") == start.Format("2006-01-02") {
			total += transaction.RebateBasisDelta
		}
	}
	return total
}

func (r *MemoryRepository) EligibleRebateBasis(_ context.Context, start, _ time.Time) map[string]Amount {
	r.mu.RLock()
	defer r.mu.RUnlock()
	totals := make(map[string]Amount)
	for userID, transactions := range r.transactions {
		for _, transaction := range transactions {
			if transaction.RebateBusinessDate != nil && transaction.RebateBusinessDate.Format("2006-01-02") == start.Format("2006-01-02") {
				totals[userID] += transaction.RebateBasisDelta
			}
		}
	}
	return totals
}

func (r *MemoryRepository) OutboxEvent(id string) (MemoryOutboxEvent, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	event, ok := r.outboxEvents[id]
	return event, ok
}

func (r *MemoryRepository) HasPendingOutboxForTransaction(transactionID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, event := range r.outboxEvents {
		if event.TransactionID == transactionID && event.Status == "pending" {
			return true
		}
	}
	return false
}
func (r *MemoryRepository) GetByUser(_ context.Context, userID string) (Wallet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.walletByUser(userID), nil
}
func (r *MemoryRepository) ListTransactions(_ context.Context, userID string, limit int, cursor *Cursor) ([]Transaction, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	stored := r.transactions[userID]
	all := make([]Transaction, len(stored))
	for i := range stored {
		all[i] = cloneTransaction(stored[i])
	}
	sort.Slice(all, func(i, j int) bool {
		left, right := all[i], all[j]
		if left.CreatedAt.Equal(right.CreatedAt) {
			return left.ID > right.ID
		}
		return left.CreatedAt.After(right.CreatedAt)
	})
	out := make([]Transaction, 0, limit)
	for _, item := range all {
		if cursor != nil && !(item.CreatedAt.Before(cursor.CreatedAt) || (item.CreatedAt.Equal(cursor.CreatedAt) && item.ID < cursor.ID)) {
			continue
		}
		out = append(out, item)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}
func (r *MemoryRepository) ApplyMutation(_ context.Context, mutation Mutation) (ApplyResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, err := NormalizeMutation(mutation)
	if err != nil {
		return ApplyResult{}, err
	}
	return r.applyMutationLocked(m)
}

func (r *MemoryRepository) applyMutationLocked(m Mutation) (ApplyResult, error) {
	if existing, ok := r.transactionsByNo[m.TransactionNo]; ok {
		if !SameMutation(existing, m) {
			return ApplyResult{}, ErrIdempotencyConflict
		}
		return ApplyResult{Wallet: r.walletByUser(m.UserID), Transaction: cloneTransaction(existing), Idempotent: true}, nil
	}
	if existing, ok := r.transactionsByID[m.TransactionID]; ok && existing.TransactionNo != m.TransactionNo {
		return ApplyResult{}, ErrIdempotencyConflict
	}
	current := r.walletByUser(m.UserID)
	if IsResolution(m) {
		if m.RelatedTransactionID == nil {
			return ApplyResult{}, ErrValidation
		}
		original, ok := r.transactionsByID[*m.RelatedTransactionID]
		if !ok {
			return ApplyResult{}, ErrNotFound
		}
		var resolved []Transaction
		for _, t := range r.transactions[m.UserID] {
			if t.RelatedTransactionID != nil && *t.RelatedTransactionID == *m.RelatedTransactionID {
				resolved = append(resolved, t)
			}
		}
		if err := ValidateResolution(original, resolved, m); err != nil {
			return ApplyResult{}, err
		}
	}
	next, transaction, err := ApplyTransition(current, m)
	if err != nil {
		return ApplyResult{}, err
	}
	if err = r.allocateOrdersLocked(m, transaction); err != nil {
		return ApplyResult{}, err
	}
	persisted := cloneTransaction(transaction)
	r.wallets[m.UserID] = next
	r.transactionsByNo[m.TransactionNo] = persisted
	r.transactionsByID[transaction.ID] = persisted
	r.transactions[m.UserID] = append(r.transactions[m.UserID], persisted)
	r.outboxEvents[m.OutboxEventID] = MemoryOutboxEvent{ID: m.OutboxEventID, AggregateID: next.ID, TransactionID: transaction.ID, Status: "pending", CreatedAt: m.CreatedAt}
	return ApplyResult{Wallet: next, Transaction: cloneTransaction(persisted)}, nil
}

func (r *MemoryRepository) GetOrderFunds(_ context.Context, id string) (OrderFunds, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	o, ok := r.orderFunds[id]
	if !ok {
		return OrderFunds{}, ErrNotFound
	}
	return o, nil
}
func (r *MemoryRepository) allocateOrdersLocked(m Mutation, t Transaction) error {
	amount := t.Sources.Recharge
	if amount == 0 {
		return nil
	}
	funds := make(map[string]OrderFunds, len(r.orderFunds))
	for k, v := range r.orderFunds {
		funds[k] = v
	}
	allocations := make(map[string][]orderAllocation, len(r.orderAllocations))
	for k, v := range r.orderAllocations {
		allocations[k] = append([]orderAllocation(nil), v...)
	}
	if m.Type == TransactionRecharge && m.FundingSource == FundingSourcePayment {
		if m.RelatedOrderID == nil {
			return ErrValidation
		}
		if _, ok := funds[*m.RelatedOrderID]; ok {
			return ErrIdempotencyConflict
		}
		funds[*m.RelatedOrderID] = OrderFunds{OrderID: *m.RelatedOrderID, UserID: m.UserID, Credited: amount, Available: amount, CreditedAt: m.CreatedAt}
	} else if m.Type == TransactionFreeze || (m.Type == TransactionConsume && m.ConsumeFrom != ScopeFrozen) {
		var orders []OrderFunds
		for _, o := range funds {
			if o.UserID == m.UserID && o.Available > 0 && (m.RelatedOrderID == nil || o.OrderID == *m.RelatedOrderID) {
				orders = append(orders, o)
			}
		}
		sort.Slice(orders, func(i, j int) bool {
			if orders[i].CreditedAt.Equal(orders[j].CreditedAt) {
				return orders[i].OrderID < orders[j].OrderID
			}
			return orders[i].CreditedAt.Before(orders[j].CreditedAt)
		})
		remaining := amount
		for _, o := range orders {
			if remaining == 0 {
				break
			}
			a := minAmount(remaining, o.Available)
			o.Available -= a
			if m.Type == TransactionFreeze {
				o.Reserved += a
			} else {
				o.Consumed += a
			}
			funds[o.OrderID] = o
			allocations[m.TransactionID] = append(allocations[m.TransactionID], orderAllocation{OrderID: o.OrderID, Amount: a})
			remaining -= a
		}
		if remaining != 0 {
			return ErrInsufficientBalance
		}
	} else if IsResolution(m) {
		if m.RelatedTransactionID == nil {
			return ErrValidation
		}
		parts := allocations[*m.RelatedTransactionID]
		remaining := amount
		for i, p := range parts {
			if remaining == 0 {
				break
			}
			a := minAmount(remaining, p.Amount-p.Resolved)
			o := funds[p.OrderID]
			if o.Reserved < a {
				return ErrAmountOverflow
			}
			o.Reserved -= a
			if m.Type == TransactionConsume {
				o.Consumed += a
			} else if m.Type == TransactionOutflow {
				if m.FundingSource == FundingSourceRefund {
					o.Refunded += a
				} else {
					o.Withdrawn += a
				}
			} else {
				o.Available += a
			}
			funds[p.OrderID] = o
			parts[i].Resolved += a
			remaining -= a
		}
		if remaining != 0 {
			return ErrInsufficientBalance
		}
		allocations[*m.RelatedTransactionID] = parts
	}
	r.orderFunds = funds
	r.orderAllocations = allocations
	return nil
}
func (r *MemoryRepository) walletByUser(userID string) Wallet {
	if value, ok := r.wallets[userID]; ok {
		return value
	}
	sum := sha256.Sum256([]byte("wallet:" + userID))
	value := Wallet{ID: hex.EncodeToString(sum[:16]), UserID: userID, Version: 1, UpdatedAt: time.Now().UTC()}
	r.wallets[userID] = value
	return value
}
