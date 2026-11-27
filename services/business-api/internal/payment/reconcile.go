package payment

import "context"

// ReconcileOrders uses the same ownership checks, authentication and settlement as a user query.
func ReconcileOrders(ctx context.Context, service Service, orders []Order) (checked, credited, failed int) {
	for _, order := range orders {
		if ctx.Err() != nil {
			return checked, credited, failed
		}
		checked++
		if order.PaymentChannel != ChannelYouqianMain || (order.Status != StatusPending && order.Status != StatusPaid) {
			continue
		}
		result, err := service.QueryOrderStatus(ctx, order.UserID, order.OrderNo)
		if err != nil {
			failed++
		} else if result.Status == StatusCredited {
			credited++
		}
	}
	return checked, credited, failed
}
