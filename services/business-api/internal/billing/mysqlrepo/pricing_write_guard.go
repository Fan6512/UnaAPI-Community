package mysqlrepo

import (
	"context"
	"database/sql"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

// 所有低层写入口参与同一模型 owner；不能借导入或未同步的 Serving=false 绕过执行暂停。
func requireNoActivePriceSwitchTx(ctx context.Context, tx *sql.Tx, model string) error {
	var active sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT active_price_operation_id FROM model_pricing WHERE model=?`, model).Scan(&active); err != nil {
		return err
	}
	if active.Valid {
		return billing.ErrPricingRevisionConflict
	}
	return nil
}

func guardDirectSalesWriteTx(ctx context.Context, tx *sql.Tx, before, after billing.ModelPricing) error {
	if err := requireNoActivePriceSwitchTx(ctx, tx, before.Model); err != nil {
		return err
	}
	if before.V1Status != billing.V1Enabled || !billing.SalesPricingChanged(before, after) {
		return nil
	}
	var submitted bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM channel_mappings WHERE model=? AND newapi_channel_id IS NOT NULL) OR EXISTS(SELECT 1 FROM channel_mirror_operations o JOIN channel_mappings m ON m.id=o.mapping_id WHERE m.model=?)`, before.Model, before.Model).Scan(&submitted); err != nil {
		return err
	}
	if before.Serving || submitted {
		return billing.ErrStateTransition
	}
	return nil
}
