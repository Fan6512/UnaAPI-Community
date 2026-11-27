package outbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"
)

type Event struct {
	ID            string
	AggregateType string
	AggregateID   string
	EventType     string
	Payload       json.RawMessage
	Attempts      uint32
	CreatedAt     time.Time
}

// ClaimedEvent 携带本次领取的凭证。ClaimToken 不进入 Event、不进入 Payload，
// 也不传给业务 Handler，避免被业务日志或序列化意外泄露。
type ClaimedEvent struct {
	Event      Event
	ClaimToken string
}

// Lease 是一次领取的所有权声明。LockBefore 是租约有效期下界：
// 只有 locked_at > LockBefore 的 processing 记录才算仍在租约内。
type Lease struct {
	EventID    string
	ClaimToken string
	LockBefore time.Time
	Now        time.Time
}

type Store interface {
	Claim(context.Context, ClaimRequest) ([]ClaimedEvent, error)
	Renew(context.Context, Lease) error
	Complete(context.Context, Lease) error
	Fail(context.Context, Failure) error
}

type ClaimRequest struct {
	EventTypes []string
	EventID    string
	// WorkerID 仅用于非空校验；不写入 locked_by、不参与租约判定，也不输出诊断日志。
	WorkerID   string
	Limit      int
	LockBefore time.Time
	Now        time.Time
}

type Failure struct {
	Lease
	LastError        string
	AvailableAt      time.Time
	DeadLetter       bool
	PreserveAttempts bool
}

type Handler interface {
	Handle(context.Context, Event) error
}
type HandlerFunc func(context.Context, Event) error

func (f HandlerFunc) Handle(ctx context.Context, event Event) error { return f(ctx, event) }

var (
	ErrUnknownEventType = errors.New("unknown outbox event type")
	ErrDeferred         = errors.New("outbox event deferred")
	// ErrLockLost 表示领取凭证已失效：Token 被替换、租约过期或记录已不在 processing。
	// MemoryStore 与 MySQL Repository 必须返回同一错误语义。
	ErrLockLost = errors.New("outbox lock lost")
	// ErrHandlerTimeout 表示 Handler 用尽了租约分配给执行的时间预算。
	ErrHandlerTimeout = errors.New("outbox handler exceeded lease budget")
)

const (
	claimTokenBytes = 16
	// ackBudget 是 Handler 结束后留给定稿（Complete/Fail）的时间窗口。
	ackBudget = 5 * time.Second
)

// NewClaimToken 生成 128 bit 随机领取凭证，hex 编码为 32 字符。
func NewClaimToken() (string, error) {
	var buf [claimTokenBytes]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate outbox claim token: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

type Dispatcher struct {
	Store       Store
	Handlers    map[string]Handler
	EventID     string
	WorkerID    string
	BatchSize   int
	LockTimeout time.Duration
	MaxAttempts uint32
	BaseBackoff time.Duration
	MaxBackoff  time.Duration
	Now         func() time.Time
}

func (d *Dispatcher) ProcessOnce(ctx context.Context) (int, error) {
	if d.Store == nil || d.WorkerID == "" {
		return 0, errors.New("outbox store and worker id are required")
	}
	now := d.currentTime()
	batch := d.BatchSize
	if batch <= 0 {
		batch = 50
	}
	lockTimeout := d.LockTimeout
	if lockTimeout <= 0 {
		lockTimeout = 30 * time.Second
	}
	handlerTimeout, ackTimeout := leaseBudgets(lockTimeout)
	eventTypes := make([]string, 0, len(d.Handlers))
	for eventType := range d.Handlers {
		eventTypes = append(eventTypes, eventType)
	}
	sort.Strings(eventTypes)
	if len(eventTypes) == 0 {
		return 0, errors.New("at least one outbox handler is required")
	}
	claimed, err := d.Store.Claim(ctx, ClaimRequest{EventTypes: eventTypes, EventID: d.EventID, WorkerID: d.WorkerID, Limit: batch, LockBefore: now.Add(-lockTimeout), Now: now})
	if err != nil {
		return 0, fmt.Errorf("claim outbox events: %w", err)
	}
	processed := 0
	var joined error
	for _, item := range claimed {
		if ctx.Err() != nil {
			break // 父 Context 已取消：不再启动新 Handler，剩余事件由租约过期后接管
		}
		// 批量领取后逐个续租：拿不到有效租约就绝不执行 Handler。
		if err := d.Store.Renew(ctx, d.leaseFor(item, lockTimeout)); err != nil {
			if errors.Is(err, ErrLockLost) {
				continue // 不执行、不 Fail，交由后续领取恢复
			}
			joined = errors.Join(joined, fmt.Errorf("renew outbox event %s: %w", item.Event.ID, err))
			continue // 状态未知，不能按未确认状态写 Fail
		}
		processed++
		if err := d.dispatch(ctx, item, lockTimeout, handlerTimeout, ackTimeout); err != nil {
			joined = errors.Join(joined, err)
		}
	}
	return processed, joined
}

// dispatch 执行单个已续租事件，并用独立 ACK 窗口完成或记录失败。
func (d *Dispatcher) dispatch(ctx context.Context, item ClaimedEvent, lockTimeout, handlerTimeout, ackTimeout time.Duration) error {
	handleErr := d.runHandler(ctx, d.Handlers[item.Event.EventType], item.Event, handlerTimeout)
	if handleErr == nil {
		ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ackTimeout)
		completeErr := d.Store.Complete(ackCtx, d.leaseFor(item, lockTimeout))
		cancel()
		if completeErr != nil {
			return fmt.Errorf("complete outbox event %s: %w", item.Event.ID, completeErr)
		}
		return nil
	}
	maxAttempts := d.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = 8
	}
	deferred := errors.Is(handleErr, ErrDeferred)
	dead := !deferred && item.Event.Attempts >= maxAttempts
	failedAt := d.currentTime()
	failure := Failure{
		Lease:            Lease{EventID: item.Event.ID, ClaimToken: item.ClaimToken, LockBefore: failedAt.Add(-lockTimeout), Now: failedAt},
		LastError:        truncate(handleErr.Error(), 1000),
		DeadLetter:       dead,
		PreserveAttempts: deferred,
	}
	if !dead {
		failure.AvailableAt = failedAt.Add(d.backoff(item.Event.Attempts))
	}
	ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ackTimeout)
	defer cancel()
	if failErr := d.Store.Fail(ackCtx, failure); failErr != nil {
		return fmt.Errorf("fail outbox event %s: %w", item.Event.ID, failErr)
	}
	return nil
}

func (d *Dispatcher) runHandler(ctx context.Context, handler Handler, event Event, timeout time.Duration) error {
	if handler == nil {
		return ErrUnknownEventType
	}
	handlerCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	handleErr := handler.Handle(handlerCtx, event)
	if handleErr == nil && handlerCtx.Err() != nil {
		// Handler 声称成功但执行预算已耗尽：不得据此确认事件。
		return fmt.Errorf("%w after %s", ErrHandlerTimeout, timeout)
	}
	return handleErr
}

func (d *Dispatcher) leaseFor(item ClaimedEvent, lockTimeout time.Duration) Lease {
	now := d.currentTime()
	return Lease{EventID: item.Event.ID, ClaimToken: item.ClaimToken, LockBefore: now.Add(-lockTimeout), Now: now}
}

// leaseBudgets 把租约拆成 Handler 执行预算与 ACK 预算。
// 合同要求 HandlerTimeout = LockTimeout - 5s；租约过短时把 ACK 预算收缩到一半，
// 保证 Handler 仍有正预算，同时始终留出独立的确认窗口。
func leaseBudgets(lockTimeout time.Duration) (handler, ack time.Duration) {
	ack = ackBudget
	if ack*2 > lockTimeout {
		ack = lockTimeout / 2
	}
	handler = lockTimeout - ack
	if handler <= 0 {
		handler = lockTimeout / 2
	}
	return handler, ack
}

func (d *Dispatcher) currentTime() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

func (d *Dispatcher) backoff(attempt uint32) time.Duration {
	base := d.BaseBackoff
	if base <= 0 {
		base = time.Second
	}
	max := d.MaxBackoff
	if max <= 0 {
		max = 5 * time.Minute
	}
	exponent := float64(attempt)
	if exponent > 20 {
		exponent = 20
	}
	delay := time.Duration(float64(base) * math.Pow(2, exponent-1))
	if delay < base {
		delay = base
	}
	if delay > max {
		delay = max
	}
	return delay
}

func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}
