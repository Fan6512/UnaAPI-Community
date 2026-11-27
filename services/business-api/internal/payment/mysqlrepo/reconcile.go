package mysqlrepo

import (
	"context"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
)

// ScanUncredited keyset-pages all ages: provider QR codes do not expire locally.
func (r *Repository) ScanUncredited(ctx context.Context, after string, limit int) ([]payment.Order, error) {
	if limit < 1 || limit > 100 {
		return nil, payment.ErrValidation
	}
	rows, err := r.db.QueryContext(ctx, `SELECT `+orderColumns+` FROM payment_orders WHERE payment_channel=? AND status IN ('pending','paid') AND order_no>? ORDER BY order_no LIMIT ?`, payment.ChannelYouqianMain, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	orders := make([]payment.Order, 0, limit)
	for rows.Next() {
		order, err := scanOrder(rows)
		if err != nil {
			return nil, err
		}
		orders = append(orders, order)
	}
	return orders, rows.Err()
}
