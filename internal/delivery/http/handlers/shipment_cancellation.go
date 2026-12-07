package handlers

import (
	"context"
	"fmt"

	"Selecto-Ecommerce/internal/domain"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	paymentservice "Selecto-Ecommerce/internal/service/payments"

	"github.com/jackc/pgx/v5"
)

// settleCancelledShipment runs when the delivery of a paid order is cancelled.
// The goods never left when the shipment was still being prepared, so their
// units return to stock. The money is still held: the order stays paid and a
// manual review is opened in the same queue as other payment exceptions, so an
// operator refunds the customer or arranges the delivery. It reports whether
// stock was restored.
func settleCancelledShipment(ctx context.Context, tx pgx.Tx, orderID int, from domain.ShipmentStatus) (bool, error) {
	restored := from == domain.ShipmentStatusPreparing || from == domain.ShipmentStatusReadyForDispatch
	if restored {
		if err := postgresrepo.RestoreOrderStock(ctx, tx, orderID); err != nil {
			return false, err
		}
	}
	var payment paymentservice.Identity
	var totalCents int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(payment_id, 0), COALESCE(payment_provider, ''), COALESCE(provider_payment_id, ''),
		ROUND(total * 100)::BIGINT FROM orders WHERE id=$1`, orderID).Scan(&payment.PaymentID, &payment.Provider, &payment.ProviderPaymentID, &totalCents); err != nil {
		return false, err
	}
	key := fmt.Sprintf("order:%d", orderID)
	if payment.Known() {
		key = payment.Key()
	}
	_, err := tx.Exec(ctx, `INSERT INTO order_payment_reviews (order_id, reason, payment_key, payment_id, provider, provider_payment_id, amount_cents, status_at_event)
		VALUES ($1, $2, $3, NULLIF($4::BIGINT, 0::BIGINT), NULLIF($5, ''), NULLIF($6, ''), $7, $8)
		ON CONFLICT (order_id, reason, payment_key) DO NOTHING`,
		orderID, paymentservice.ReviewShipmentCancelled, key, payment.PaymentID, payment.Provider, payment.ProviderPaymentID, totalCents, domain.OrderStatusPaid)
	return restored, err
}
