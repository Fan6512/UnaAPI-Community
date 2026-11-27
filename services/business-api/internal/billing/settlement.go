package billing

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

// ErrSettlementInsufficientBalance 表示普通余额不足，日志保留未结算且不允许透支。
var ErrSettlementInsufficientBalance = errors.New("wallet balance cannot cover settlement")

// ErrSettlementInvalidFact 标记预校验失败或已确认未扣款的账务冲突；未知钱包/DB 错误不归此类。
var ErrSettlementInvalidFact = errors.New("settlement fact requires review")

// TransactionNoPrefix derives the wallet idempotency key from the usage
// fact: one NewAPI log can charge the wallet at most once, ever.
const TransactionNoPrefix = "bill:"

func SettlementTransactionNo(newapiLogID string) string { return TransactionNoPrefix + newapiLogID }

func ValidateSettlementTransactionNo(newapiLogID string) error {
	value := SettlementTransactionNo(newapiLogID)
	if len(value) <= len(TransactionNoPrefix) || len(value) > 64 {
		return fmt.Errorf("%w: settlement transaction_no exceeds wallet column bounds", ErrValidation)
	}
	return nil
}

// CostToWalletAmount converts a micro-yuan cost (DECIMAL(12,6)) to the
// wallet's ten-thousandth-yuan Amount (DECIMAL(12,4)), rounding half-up.
// This is the second and final rounding step of the billing contract; costs
// below 0.00005 yuan settle to zero and are billed without a wallet charge.
func CostToWalletAmount(cost Price) (wallet.Amount, error) {
	if cost < 0 || cost > MaxCost {
		return 0, fmt.Errorf("%w: cost must be within [0, %s]", ErrValidation, MaxCost)
	}
	rounded := divRoundHalfUp(big.NewInt(int64(cost)), big.NewInt(100))
	amount := wallet.Amount(rounded.Int64())
	if amount > wallet.MaxAmount {
		return 0, ErrAmountOverflow
	}
	return amount, nil
}

// WalletConsumer 只提交完整费用；资金来源与幂等结果由 wallet 唯一拥有。
type WalletConsumer interface {
	Consume(context.Context, wallet.WriteCommand) (wallet.ApplyResult, error)
}

type Settlement struct {
	logs             RequestLogRepository
	wallet           WalletConsumer
	businessLocation *time.Location
	now              func() time.Time
	scanMu           sync.Mutex
	scanAfter        []string
}

func NewSettlement(logs RequestLogRepository, consumer WalletConsumer) (*Settlement, error) {
	if logs == nil || consumer == nil {
		return nil, fmt.Errorf("settlement requires request log repository and wallet consumer")
	}
	// 嵌入时区库，部署镜像缺少系统 tzdata 时也使用同一北京时间规则。
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return nil, fmt.Errorf("load settlement business timezone: %w", err)
	}
	return &Settlement{logs: logs, wallet: consumer, businessLocation: location, now: time.Now}, nil
}

type SettleResult struct {
	Charged          wallet.Amount
	RebateBasisDelta wallet.Amount
	Transaction      wallet.Transaction
	WalletIdempotent bool
	AlreadyBilled    bool
}

// Settle charges one ingested usage fact and marks it billed, exactly once.
//
// Ordering is wallet first, MarkBilled second: a crash between the two steps
// retries into a wallet replay (same transaction_no) followed by the pending
// MarkBilled, so no path can charge twice or bill an uncharged log. Whether a
// failed/timeout request costs money is decided at ingest time in log.Cost;
// settlement charges exactly what the fact says and bills zero-cost logs
// without touching the wallet.
func (s *Settlement) Settle(ctx context.Context, log RequestLog) (SettleResult, error) {
	if err := log.Validate(); err != nil {
		return SettleResult{}, errors.Join(ErrSettlementInvalidFact, err)
	}
	if log.ID == "" {
		return SettleResult{}, errors.Join(ErrSettlementInvalidFact, fmt.Errorf("%w: settlement requires a stored log id", ErrValidation))
	}
	if err := ValidateSettlementTransactionNo(log.NewAPILogID); err != nil {
		return SettleResult{}, errors.Join(ErrSettlementInvalidFact, err)
	}
	if log.IsBilled {
		return SettleResult{AlreadyBilled: true}, nil
	}
	if reserved, ok := s.logs.(interface {
		SettleReservedImage(context.Context, RequestLog) (SettleResult, bool, error)
	}); ok {
		result, handled, err := reserved.SettleReservedImage(ctx, log)
		if err != nil {
			return SettleResult{}, err
		}
		if handled {
			if err := s.logs.MarkBilled(ctx, log.ID, s.now().UTC()); err != nil {
				if errors.Is(err, ErrAlreadyBilled) {
					result.AlreadyBilled = true
					return result, nil
				}
				return SettleResult{}, err
			}
			return result, nil
		}
	}
	charge, err := CostToWalletAmount(log.Cost)
	if err != nil {
		return SettleResult{}, errors.Join(ErrSettlementInvalidFact, err)
	}
	result := SettleResult{Charged: charge}
	if charge > 0 {
		// 消费归属日取请求创建时间，不取结算执行时间或机器本地时区。
		created := log.CreatedAt.In(s.businessLocation)
		businessDate := time.Date(created.Year(), created.Month(), created.Day(), 0, 0, 0, 0, s.businessLocation)
		applied, err := s.wallet.Consume(ctx, wallet.WriteCommand{
			UserID:             log.UserID,
			TransactionNo:      SettlementTransactionNo(log.NewAPILogID),
			Amount:             charge,
			RelatedLogID:       &log.ID,
			RebateBusinessDate: &businessDate,
		})
		if err != nil {
			if errors.Is(err, wallet.ErrInsufficientBalance) {
				return SettleResult{}, fmt.Errorf("%w: log %s", ErrSettlementInsufficientBalance, log.ID)
			}
			if errors.Is(err, wallet.ErrIdempotencyConflict) {
				// 钱包已确认旧流水语义冲突且本次未写入；只阻塞此用户，不改旧账。
				return SettleResult{}, errors.Join(ErrSettlementInvalidFact, err)
			}
			return SettleResult{}, fmt.Errorf("settle wallet charge: %w", err)
		}
		// 重放必须消费已保存的流水快照，不根据此刻余额重新推算返利基数。
		result.WalletIdempotent = applied.Idempotent
		result.Transaction = applied.Transaction
		result.RebateBasisDelta = applied.Transaction.RebateBasisDelta
	}
	if err := s.logs.MarkBilled(ctx, log.ID, s.now().UTC()); err != nil {
		// A concurrent or crashed-and-retried settler can only have marked the
		// log billed after the same transaction_no charged the wallet, so an
		// already-billed log is a converged success, never a lost charge.
		if errors.Is(err, ErrAlreadyBilled) {
			result.AlreadyBilled = true
			return result, nil
		}
		return SettleResult{}, err
	}
	return result, nil
}

// SettleUnbilled 按属主轮转，每用户只处理最早未结算事实。
// 确定的坏事实与余额不足仅阻塞所属用户；未知扣款或数据库故障立即停止本批。
func (s *Settlement) SettleUnbilled(ctx context.Context, limit int) (settled int, skippedInsufficient int, err error) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	logs, err := s.logs.ListUnbilled(ctx, limit, s.scanAfter...)
	if err != nil {
		return 0, 0, err
	}
	if len(logs) == 0 && len(s.scanAfter) > 0 {
		// 到达末尾才回绕，避免超过 batchSize 的异常账户永久饿死后续用户。
		s.scanAfter = nil
		logs, err = s.logs.ListUnbilled(ctx, limit)
		if err != nil {
			return 0, 0, err
		}
	}
	var factErrors error
	for _, log := range logs {
		if _, err := s.Settle(ctx, log); err != nil {
			if errors.Is(err, ErrSettlementInsufficientBalance) {
				skippedInsufficient++
				continue
			}
			if errors.Is(err, ErrSettlementInvalidFact) {
				factErrors = errors.Join(factErrors, fmt.Errorf("log %s: %w", log.ID, err))
				continue
			}
			// DB/扣款结果未知时不前移扫描位置，先重试本批并由钱包幂等收敛。
			return settled, skippedInsufficient, errors.Join(factErrors, err)
		}
		settled++
	}
	if len(logs) > 0 {
		last := logs[len(logs)-1]
		s.scanAfter = []string{last.UserID}
	}
	return settled, skippedInsufficient, factErrors
}
