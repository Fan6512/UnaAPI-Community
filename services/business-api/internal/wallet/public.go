package wallet

import (
	"errors"
	"time"
)

var errPublicProjection = errors.New("invalid wallet public projection")

// PublicWallet 是 Business API 的稳定公开钱包视图，不暴露资金来源桶。
type PublicWallet struct {
	ID            string    `json:"id"`
	Balance       Amount    `json:"balance"`
	FreezeBalance Amount    `json:"freeze_balance"`
	PromoBalance  Amount    `json:"promo_balance"`
	Version       uint64    `json:"version"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// PublicTransaction 只保留 Console 已使用及解释公开余额所需的字段。
type PublicTransaction struct {
	ID                 string          `json:"id"`
	Type               TransactionType `json:"type"`
	BalanceScope       BalanceScope    `json:"balance_scope"`
	Amount             Amount          `json:"amount"`
	BalanceAfter       Amount          `json:"balance_after"`
	FreezeBalanceAfter Amount          `json:"freeze_balance_after"`
	PromoBalanceAfter  Amount          `json:"promo_balance_after"`
	TransactionNo      string          `json:"transaction_no"`
	RelatedOrderID     *string         `json:"related_order_id,omitempty"`
	RelatedLogID       *string         `json:"related_log_id,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
}

type PublicPage struct {
	Transactions []PublicTransaction `json:"transactions"`
	NextCursor   string              `json:"next_cursor,omitempty"`
}

func publicWallet(value Wallet) (PublicWallet, error) {
	if !publicBalance(value.Balance) || !publicBalance(value.FreezeBalance) || !publicBalance(value.PromoBalance) {
		return PublicWallet{}, errPublicProjection
	}
	return PublicWallet{
		ID: value.ID, Balance: value.Balance, FreezeBalance: value.FreezeBalance,
		PromoBalance: value.PromoBalance, Version: value.Version, UpdatedAt: value.UpdatedAt,
	}, nil
}

func publicBalance(value Amount) bool { return value >= 0 && value <= MaxAmount }

func publicPage(page Page) (PublicPage, error) {
	items := make([]PublicTransaction, 0, len(page.Transactions))
	for _, item := range page.Transactions {
		switch item.Type {
		case TransactionRecharge, TransactionConsume, TransactionFreeze, TransactionUnfreeze, TransactionFreezeRefund, TransactionRefund, TransactionAdjust, TransactionPromoCredit, TransactionPromoConvert, TransactionRebateReverse, TransactionOutflow:
		default:
			return PublicPage{}, errPublicProjection
		}
		switch item.BalanceScope {
		case ScopeAvailable, ScopeFrozen, ScopeTransfer:
		default:
			return PublicPage{}, errPublicProjection
		}
		if item.Amount < -MaxAmount || item.Amount > MaxAmount || !publicBalance(item.BalanceAfter) || !publicBalance(item.FreezeBalanceAfter) || !publicBalance(item.PromoBalanceAfter) {
			return PublicPage{}, errPublicProjection
		}
		items = append(items, PublicTransaction{
			ID: item.ID, Type: item.Type, BalanceScope: item.BalanceScope, Amount: item.Amount,
			BalanceAfter: item.BalanceAfter, FreezeBalanceAfter: item.FreezeBalanceAfter,
			PromoBalanceAfter: item.PromoBalanceAfter, TransactionNo: item.TransactionNo,
			RelatedOrderID: item.RelatedOrderID, RelatedLogID: item.RelatedLogID, CreatedAt: item.CreatedAt,
		})
	}
	return PublicPage{Transactions: items, NextCursor: page.NextCursor}, nil
}
