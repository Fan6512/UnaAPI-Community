package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/imageapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
)

// SettleReservedImage makes the persisted reservation the sole debit owner for
// image logs produced by API keys enrolled in the reservation flow.
func (r *Repository) SettleReservedImage(ctx context.Context, log billing.RequestLog) (billing.SettleResult, bool, error) {
	if log.RequestType != billing.RequestImage {
		return billing.SettleResult{}, false, nil
	}
	failedCharge := log.ImageBillingSnapshot != nil && log.ImageBillingSnapshot.Decision.State == billing.ImageFailedCharged
	var owner string
	err := r.db.QueryRowContext(ctx, "SELECT api_key_id FROM image_api_key_owners WHERE api_key_id=?", log.APIKeyID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		if failedCharge {
			return billing.SettleResult{}, true, billing.ErrSettlementInvalidFact
		}
		return billing.SettleResult{}, false, nil
	}
	if err != nil {
		return billing.SettleResult{}, true, fmt.Errorf("check image reservation owner: %w", err)
	}
	invalid := func(reason string) (billing.SettleResult, bool, error) {
		return billing.SettleResult{}, true, fmt.Errorf("%w: reserved image %s: %s", billing.ErrSettlementInvalidFact, log.ID, reason)
	}
	if log.ImageBillingSnapshot == nil || log.RequestPriceSnapshot == nil || log.ImageBillingSnapshot.Fixed == nil || log.ImageBillingSnapshot.Version != 3 || log.ImageBillingSnapshot.Mode != "historical_revision" {
		return invalid("required pricing snapshot missing")
	}
	image := log.ImageBillingSnapshot
	snapshot := log.RequestPriceSnapshot
	fixed := image.Fixed
	if image.RequestID == "" || image.RequestID != snapshot.Identity.RequestID || image.RequestPath != "/v1/images/generations" || snapshot.RequestPath != image.RequestPath || snapshot.IsStream {
		return invalid("request identity or operation mismatch")
	}
	if snapshot.Pricing.ID == "" || snapshot.Pricing.Revision == 0 || snapshot.Pricing.UnitPrice == nil || snapshot.CostPricing.CostUnitPrice == nil || !reflect.DeepEqual(snapshot.Pricing, snapshot.CostPricing) {
		return invalid("sale and procurement revision mismatch")
	}
	selling, sellErr := billing.ParsePrice(*snapshot.Pricing.UnitPrice, billing.MaxUnitPrice)
	procurement, purchaseErr := billing.ParsePrice(*snapshot.CostPricing.CostUnitPrice, billing.MaxUnitPrice)
	if sellErr != nil || purchaseErr != nil || fixed.PricingID != snapshot.Pricing.ID || fixed.Revision != snapshot.Pricing.Revision || fixed.UnitPrice != selling || fixed.ProcurementPrice != procurement || fixed.Model != log.Model || fixed.UpstreamModel != log.UpstreamModel || log.ChannelID == nil || fixed.ChannelID != *log.ChannelID {
		return invalid("fixed contract differs from logged revision")
	}
	service := imageapi.New(r.db)
	reservation, err := service.GetByFork(ctx, image.RequestID)
	if errors.Is(err, sql.ErrNoRows) {
		return invalid("Fork request has no reservation")
	}
	if err != nil {
		return billing.SettleResult{}, true, fmt.Errorf("load image reservation: %w", err)
	}
	if reservation.UserID != log.UserID || reservation.Model != log.Model || reservation.KeyID != log.APIKeyID || reservation.TokenID != log.NewAPITokenID || reservation.ForkRequestID != image.RequestID || reservation.State != "hold" && reservation.State != "charged" && reservation.State != "released" || reservation.FrozenPricing == nil || !reflect.DeepEqual(*reservation.FrozenPricing, snapshot.Pricing) {
		return invalid("reservation identity or frozen pricing mismatch")
	}
	amount, amountErr := billing.CostToWalletAmount(selling)
	if amountErr != nil || amount <= 0 || reservation.SaleAmount != amount || reservation.Sources.Total() != amount {
		return invalid("frozen amount differs from pricing")
	}
	if fixed.Contract.Scope == "real" {
		if reservation.Fixed == nil || !reflect.DeepEqual(*reservation.Fixed, *fixed) {
			return invalid("executed contract differs from frozen contract")
		}
	} else if reservation.Fixed != nil || selling != 500000 || procurement != 100000 {
		return invalid("invalid mock reservation")
	}
	billable := image.Decision.State == billing.ImageBillable && image.Decision.Quantity == 1 && log.Cost == selling
	confirmedZero := image.Decision.State == billing.ImageConfirmedZero && image.Decision.Quantity == 0 && log.Cost == 0
	if !billable && !confirmedZero && !failedCharge {
		return invalid("image facts do not prove one image or confirmed zero")
	}
	idempotent := true
	if !failedCharge {
		resolved, err := service.ResolveLog(ctx, reservation.RequestID, reservation.RequestID, billable, log.ID)
		if err != nil {
			if errors.Is(err, imageapi.ErrConflict) || errors.Is(err, imageapi.ErrValidation) {
				return billing.SettleResult{}, true, errors.Join(billing.ErrSettlementInvalidFact, err)
			}
			return billing.SettleResult{}, true, fmt.Errorf("resolve image reservation: %w", err)
		}
		idempotent = resolved.Idempotent
	}
	ledger := walletmysql.New(r.db)
	transaction, err := ledger.TransactionByNo(ctx, "image-resolve:"+reservation.RequestID)
	if failedCharge && errors.Is(err, sql.ErrNoRows) {
		return invalid("original failed-image debit missing")
	}
	if err != nil {
		return billing.SettleResult{}, true, fmt.Errorf("verify image settlement binding: %w", err)
	}
	if failedCharge {
		if !reservation.MatchesFailureDebit(transaction) {
			return invalid("original failed-image debit does not match")
		}
		if transaction.RelatedLogID == nil {
			// This only attaches evidence. The existing Wallet debit is immutable.
			_, err = r.db.ExecContext(ctx, `UPDATE transactions SET related_log_id=? WHERE id=? AND related_log_id IS NULL AND user_id=? AND transaction_no=? AND type='consume' AND balance_scope='frozen' AND amount=? AND related_transaction_id=?`,
				log.ID, transaction.ID, log.UserID, transaction.TransactionNo, (-amount).String(), reservation.FreezeID)
			if err != nil {
				return billing.SettleResult{}, true, err
			}
			transaction, err = ledger.TransactionByNo(ctx, transaction.TransactionNo)
			if err != nil {
				return billing.SettleResult{}, true, err
			}
			if !reservation.MatchesFailureDebit(transaction) {
				return invalid("original failed-image debit changed during association")
			}
		}
	}
	if transaction.UserID != log.UserID || transaction.RelatedLogID == nil || *transaction.RelatedLogID != log.ID {
		return invalid("settlement is already bound to a different log")
	}
	result := billing.SettleResult{Transaction: transaction, RebateBasisDelta: transaction.RebateBasisDelta, WalletIdempotent: idempotent}
	if billable || failedCharge {
		if transaction.Amount != -amount || transaction.Type != wallet.TransactionConsume || transaction.BalanceScope != wallet.ScopeFrozen || transaction.Sources != reservation.Sources || transaction.RelatedTransactionID == nil || *transaction.RelatedTransactionID != reservation.FreezeID {
			return invalid("wallet consumption differs from original freeze")
		}
		result.Charged = amount
	}
	return result, true, nil
}
