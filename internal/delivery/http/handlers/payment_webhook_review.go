package handlers

import (
	"context"
	"errors"
	"fmt"

	"Selecto-Ecommerce/internal/config"
	mailinfra "Selecto-Ecommerce/internal/infrastructure/email"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	paymentservice "Selecto-Ecommerce/internal/service/payments"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

var paymentReviewReasonLabels = map[string]string{
	paymentservice.ReviewDuplicatePayment:     "Segundo pago aprobado sobre una orden que ya estaba pagada",
	paymentservice.ReviewPaidStockUnavailable: "Pago aprobado sobre una orden cancelada, sin stock para reactivarla",
	paymentservice.ReviewAmountMismatch:       "El monto cobrado no coincide con el total de la orden",
	paymentservice.ReviewPaidOnCancelledOrder: "Pago aprobado sobre una orden cancelada o rechazada",
	paymentservice.ReviewShipmentCancelled:    "Envío cancelado de una orden pagada: devolver el dinero o resolver la entrega",
	paymentservice.ReviewSellerMismatch:       "Pago aprobado que cobró otra cuenta de Mercado Pago: la orden no se marcó como pagada",
}

type paymentReviewInput struct {
	OrderID       int
	Reason        string
	Payment       paymentservice.Identity
	Amount        *float64
	StatusAtEvent string
	EventKey      string
}

// recordPaymentReview parks an approved payment for manual review inside the
// webhook transaction. The order and its stock are left untouched. Re-delivery of
// the same event finds the existing review and neither audits nor alerts again.
func recordPaymentReview(ctx context.Context, tx pgx.Tx, cfg *config.Config, input paymentReviewInput) (bool, []int64, error) {
	var amount any
	amountLabel := "no informado"
	if input.Amount != nil {
		amount = *input.Amount
		amountLabel = fmt.Sprintf("$ %.2f", *input.Amount)
	}
	paymentKey := input.Payment.Key()
	var reviewID int64
	created := true
	err := tx.QueryRow(ctx, `INSERT INTO order_payment_reviews (order_id, reason, payment_key, payment_id, provider, provider_payment_id, amount_cents, status_at_event)
		VALUES ($1, $2, $3, NULLIF($4::BIGINT, 0::BIGINT), NULLIF($5, ''), NULLIF($6, ''), CASE WHEN $7::NUMERIC IS NULL THEN NULL ELSE ROUND($7::NUMERIC * 100)::BIGINT END, $8)
		ON CONFLICT (order_id, reason, payment_key) DO NOTHING
		RETURNING id`,
		input.OrderID, input.Reason, paymentKey, input.Payment.PaymentID, input.Payment.Provider, input.Payment.ProviderPaymentID, amount, input.StatusAtEvent,
	).Scan(&reviewID)
	if errors.Is(err, pgx.ErrNoRows) {
		created = false
	} else if err != nil {
		return false, nil, err
	}
	if _, err := tx.Exec(ctx, "UPDATE payment_webhook_events SET processed_at=NOW(), result=$1 WHERE event_key=$2", "review_"+input.Reason, input.EventKey); err != nil {
		return false, nil, err
	}
	if !created {
		return false, nil, nil
	}
	if err := writeAuditTx(ctx, tx, "payments-service", "payment_review_required", "order", input.OrderID, gin.H{
		"review_id": reviewID, "reason": input.Reason, "payment_id": input.Payment.PaymentID, "payment_provider": input.Payment.Provider,
		"provider_payment_id": input.Payment.ProviderPaymentID, "amount": amount, "order_status": input.StatusAtEvent,
	}); err != nil {
		return false, nil, err
	}
	label := paymentReviewReasonLabels[input.Reason]
	if label == "" {
		label = input.Reason
	}
	publicID := utils.EncodeID(input.OrderID)
	recipients, err := paymentReviewAlertRecipients(ctx, tx, cfg)
	if err != nil {
		return false, nil, err
	}
	outboxIDs := make([]int64, 0, len(recipients))
	for _, recipient := range recipients {
		outboxID, err := mailinfra.EnqueueReturningID(ctx, tx, fmt.Sprintf("payment-review:%d:%s:%s:%s", input.OrderID, input.Reason, paymentKey, recipient), recipient, "payment_review_alert", map[string]any{
			"order_id": publicID, "reason": input.Reason, "reason_label": label, "order_status": input.StatusAtEvent,
			"payment_reference": paymentKey, "amount": amountLabel, "url": cfg.AdminURL,
		})
		if err != nil {
			return false, nil, err
		}
		outboxIDs = append(outboxIDs, outboxID)
	}
	return true, outboxIDs, nil
}

// paymentReviewAlertRecipients returns PAYMENT_REVIEW_ALERT_EMAIL when it is set.
// Otherwise every admin account is alerted, so a review never goes unnoticed for
// lack of configuration. Users have no "disabled" flag: the admin role is what
// grants access to the backoffice, so it is also what receives the alert.
func paymentReviewAlertRecipients(ctx context.Context, tx pgx.Tx, cfg *config.Config) ([]string, error) {
	if len(cfg.PaymentReviewAlertEmails) > 0 {
		return cfg.PaymentReviewAlertEmails, nil
	}
	rows, err := tx.Query(ctx, "SELECT email FROM users WHERE role='admin' AND BTRIM(email) <> '' ORDER BY id")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// duplicatePaymentEventState decides how to answer an event that was already
// recorded. Events that were applied or already parked for review are answered
// without side effects. An approved payment that an earlier version recorded but
// neither applied nor reviewed is processed again so that it reaches the review
// queue instead of being acknowledged silently.
func duplicatePaymentEventState(ctx context.Context, tx pgx.Tx, eventKey string, orderID int, paymentKey, status string) (bool, string, error) {
	if status != "paid" && status != paymentservice.StatusSellerMismatch {
		return false, "", nil
	}
	var reason string
	err := tx.QueryRow(ctx, "SELECT reason FROM order_payment_reviews WHERE order_id=$1 AND payment_key=$2 ORDER BY id LIMIT 1", orderID, paymentKey).Scan(&reason)
	if err == nil {
		return false, reason, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, "", err
	}
	var result string
	if err := tx.QueryRow(ctx, "SELECT COALESCE(result, '') FROM payment_webhook_events WHERE event_key=$1", eventKey).Scan(&result); err != nil {
		return false, "", err
	}
	return result != "paid", "", nil
}

// reserveOrderStockInSavepoint reserves the order stock inside a savepoint. On
// any failure the savepoint is rolled back, so no partial reservation survives
// and the surrounding transaction can still commit. A stock rejection is
// reported as postgresrepo.ErrInsufficientStock.
func reserveOrderStockInSavepoint(ctx context.Context, tx pgx.Tx, orderID int) error {
	savepoint, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if err := postgresrepo.ReserveOrderStock(ctx, savepoint, orderID); err != nil {
		if rollbackErr := savepoint.Rollback(ctx); rollbackErr != nil {
			return errors.Join(rollbackErr, err)
		}
		return err
	}
	return savepoint.Commit(ctx)
}

// recordNonPaidPaymentEvent stores a failed or cancelled payment on an order that
// is not paid, without changing the order status, and queues the customer notice.
// It returns the failing stage alongside the error for the handler log.
func recordNonPaidPaymentEvent(ctx context.Context, tx pgx.Tx, cfg *config.Config, orderID int, payment paymentservice.Identity, newStatus, currentStatus, customerEmail, eventKey string) (int64, string, error) {
	if _, err := tx.Exec(ctx, `UPDATE orders
			 SET payment_status=$1,
			     payment_id=NULLIF($2::BIGINT, 0::BIGINT),
			     payment_provider=NULLIF($3, ''),
			     provider_payment_id=NULLIF($4, '')
			 WHERE id=$5`, newStatus, payment.PaymentID, payment.Provider, payment.ProviderPaymentID, orderID); err != nil {
		return 0, "nonpaid_order_update", err
	}
	if _, err := tx.Exec(ctx, "UPDATE payment_webhook_events SET processed_at=NOW(), result=$1 WHERE event_key=$2", newStatus, eventKey); err != nil {
		return 0, "nonpaid_event_mark", err
	}
	outboxID, err := enqueuePaymentStatusEmail(ctx, tx, cfg, orderID, payment.PaymentID, customerEmail, newStatus)
	if err != nil {
		return 0, "nonpaid_email_enqueue", err
	}
	if _, err := tx.Exec(ctx, "INSERT INTO audit_logs (actor_email, action, entity_type, entity_id, metadata) VALUES ($1, $2, $3, $4, $5)",
		"payments-service", "payment_webhook_recorded", "order", orderID,
		fmt.Sprintf(`{"payment_id":%d,"payment_status":%q,"order_status":%q}`, payment.PaymentID, newStatus, currentStatus)); err != nil {
		return 0, "nonpaid_audit_insert", err
	}
	return outboxID, "", nil
}
