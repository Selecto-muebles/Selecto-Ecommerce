package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/domain"
	"Selecto-Ecommerce/internal/infrastructure/database"
	mailinfra "Selecto-Ecommerce/internal/infrastructure/email"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	paymentservice "Selecto-Ecommerce/internal/service/payments"
	"Selecto-Ecommerce/internal/shared/apperrors"
	"Selecto-Ecommerce/internal/shared/logging"
	"Selecto-Ecommerce/internal/shared/money"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type PaymentWebhookInput struct {
	PaymentID         int64          `json:"payment_id"`
	PaymentProvider   string         `json:"payment_provider"`
	ProviderPaymentID string         `json:"provider_payment_id"`
	OrderID           utils.PublicID `json:"order_id" binding:"required"`
	Amount            *float64       `json:"amount"`
	Status            string         `json:"status"`
}

func PaymentWebhookHandler(db *database.DB, cfg *config.Config, logger *slog.Logger, notifiers ...mailinfra.DispatchNotifier) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input PaymentWebhookInput
		if err := c.ShouldBindJSON(&input); err != nil {
			apperrors.BadRequest(c, "invalid payload")
			return
		}

		orderID := input.OrderID.Int()
		if orderID <= 0 || (input.PaymentID <= 0 && (input.PaymentProvider == "" || input.ProviderPaymentID == "")) {
			apperrors.BadRequest(c, "payment identity and order_id are required")
			return
		}

		newStatus, err := paymentservice.NormalizeStatus(input.Status)
		if err != nil {
			apperrors.BadRequest(c, "invalid status")
			return
		}

		logger.Info(logging.EventPaymentWebhookReceived, "payment_id", input.PaymentID, "payment_provider", input.PaymentProvider, "provider_payment_id", input.ProviderPaymentID, "order_id", orderID, "public_id", utils.EncodeID(orderID), "status", newStatus)
		internal := func(stage string, err error) {
			fields := []any{"stage", stage, "error_type", fmt.Sprintf("%T", err), "order_id", orderID}
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) {
				fields = append(fields, "pg_code", pgErr.Code, "pg_constraint", pgErr.ConstraintName, "pg_column", pgErr.ColumnName)
			}
			logger.Error("payment_webhook_internal_error", fields...)
			apperrors.Internal(c)
		}

		tx, err := db.Pool.Begin(c)
		if err != nil {
			internal("begin", err)
			return
		}
		defer tx.Rollback(c)

		var currentStatus string
		var orderTotal money.Cents
		var customerEmail string
		var storedPayment paymentservice.Identity
		var activePreferenceID sql.NullString
		err = tx.QueryRow(
			c,
			"SELECT o.status, ROUND(o.total * 100)::BIGINT, COALESCE(o.payment_id, 0), COALESCE(o.payment_provider, ''), COALESCE(o.provider_payment_id, ''), o.active_payment_preference_id, u.email FROM orders o JOIN users u ON u.id=o.user_id WHERE o.id=$1 FOR UPDATE OF o",
			orderID,
		).Scan(&currentStatus, &orderTotal, &storedPayment.PaymentID, &storedPayment.Provider, &storedPayment.ProviderPaymentID, &activePreferenceID, &customerEmail)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				apperrors.JSON(c, http.StatusNotFound, apperrors.CodeNotFound, "order not found", nil)
				return
			}
			internal("order_lock", err)
			return
		}

		var amountValue interface{}
		if input.Amount != nil {
			amountValue = *input.Amount
		}
		incomingPayment := paymentservice.Identity{PaymentID: input.PaymentID, Provider: input.PaymentProvider, ProviderPaymentID: input.ProviderPaymentID}
		eventKey := fmt.Sprintf("%s:%d:%s", incomingPayment.Key(), orderID, newStatus)
		commandTag, err := tx.Exec(
			c,
			`INSERT INTO payment_webhook_events (event_key, payment_id, payment_provider, provider_payment_id, order_id, status, amount_cents)
			 VALUES ($1, NULLIF($2::BIGINT, 0::BIGINT), NULLIF($3, ''), NULLIF($4, ''), $5, $6, CASE WHEN $7::NUMERIC IS NULL THEN NULL ELSE ROUND($7::NUMERIC * 100)::BIGINT END)
			 ON CONFLICT (event_key) DO NOTHING`,
			eventKey,
			input.PaymentID,
			input.PaymentProvider,
			input.ProviderPaymentID,
			orderID,
			newStatus,
			amountValue,
		)
		if err != nil {
			internal("event_insert", err)
			return
		}
		// Every answer given once the event is durably recorded carries payment_status:
		// the payments service retries until it sees the status it delivered.
		respond := func(stage string, body gin.H) {
			if err := tx.Commit(c); err != nil {
				internal(stage, err)
				return
			}
			c.JSON(http.StatusOK, body)
		}
		// review parks an approved payment that cannot be applied: the event, an audit
		// row, the review record and the operator alert commit together and the answer
		// is terminal, so the charge is never lost in a retry loop.
		review := func(reason string) {
			created, outboxIDs, err := recordPaymentReview(c, tx, cfg, paymentReviewInput{OrderID: orderID, Reason: reason, Payment: incomingPayment, Amount: input.Amount, StatusAtEvent: currentStatus, EventKey: eventKey})
			if err != nil {
				internal("review_"+reason, err)
				return
			}
			if err := tx.Commit(c); err != nil {
				internal("review_commit", err)
				return
			}
			if created {
				for _, outboxID := range outboxIDs {
					mailinfra.NotifyAfterCommit(c.Request.Context(), outboxID, notifiers...)
				}
				logger.Error(logging.EventPaymentWebhookReviewRequired, "reason", reason, "payment_id", input.PaymentID, "payment_provider", input.PaymentProvider, "provider_payment_id", input.ProviderPaymentID, "order_id", orderID, "public_id", utils.EncodeID(orderID), "order_status", currentStatus)
			}
			c.JSON(http.StatusOK, gin.H{"status": currentStatus, "payment_status": newStatus, "review": reason})
		}

		if commandTag.RowsAffected() == 0 {
			reprocess, reviewReason, err := duplicatePaymentEventState(c, tx, eventKey, orderID, incomingPayment.Key(), newStatus)
			if err != nil {
				internal("duplicate_lookup", err)
				return
			}
			if !reprocess {
				body := gin.H{"status": currentStatus, "payment_status": newStatus}
				if reviewReason != "" {
					body["review"] = reviewReason
				}
				respond("duplicate_commit", body)
				return
			}
		}

		// Another Mercado Pago account collected this payment: the store did not
		// receive the money, so the order stays as it is and an operator decides.
		if newStatus == paymentservice.StatusSellerMismatch {
			review(paymentservice.ReviewSellerMismatch)
			return
		}

		if currentStatus == string(domain.OrderStatusPaid) {
			if newStatus == "paid" && storedPayment.Known() && !storedPayment.SamePayment(incomingPayment) {
				review(paymentservice.ReviewDuplicatePayment)
				return
			}
			logger.Info(logging.EventPaymentWebhookIgnoredPaid, "payment_id", input.PaymentID, "order_id", orderID, "requested_status", newStatus)
			respond("already_paid_commit", gin.H{"status": "paid", "payment_status": newStatus})
			return
		}

		if newStatus != "paid" {
			outboxID, stage, err := recordNonPaidPaymentEvent(c, tx, cfg, orderID, incomingPayment, newStatus, currentStatus, customerEmail, eventKey)
			if err != nil {
				internal(stage, err)
				return
			}
			if err := tx.Commit(c); err != nil {
				internal("nonpaid_commit", err)
				return
			}
			mailinfra.NotifyAfterCommit(c.Request.Context(), outboxID, notifiers...)

			logger.Info(logging.EventPaymentWebhookRecorded, "payment_id", input.PaymentID, "order_id", orderID, "public_id", utils.EncodeID(orderID), "payment_status", newStatus, "order_status", currentStatus)

			c.JSON(http.StatusOK, gin.H{"status": currentStatus, "payment_status": newStatus})
			return
		}

		recoveringPaidOrder := paymentservice.CanRecoverPaidOrder(domain.OrderStatus(currentStatus), activePreferenceID.Valid && activePreferenceID.String != "")
		if !domain.CanTransitionOrder(domain.OrderStatus(currentStatus), domain.OrderStatusPaid) && !recoveringPaidOrder {
			logger.Info(logging.EventPaymentWebhookIgnoredTransition, "payment_id", input.PaymentID, "order_id", orderID, "current_status", currentStatus, "requested_status", newStatus)
			review(paymentservice.ReviewPaidOnCancelledOrder)
			return
		}

		if !paymentservice.AmountMatches(input.Amount, orderTotal) {
			if input.Amount == nil {
				logger.Warn(logging.EventPaymentWebhookAmountRejected, "payment_id", input.PaymentID, "order_id", orderID, "expected_cents", int64(orderTotal), "reason", "missing_amount")
			} else {
				logger.Warn(logging.EventPaymentWebhookAmountRejected, "payment_id", input.PaymentID, "order_id", orderID, "expected_cents", int64(orderTotal), "received_amount", *input.Amount, "reason", "amount_mismatch")
			}
			review(paymentservice.ReviewAmountMismatch)
			return
		}

		if recoveringPaidOrder {
			// The savepoint undoes a partial reservation without losing the event row.
			if err := reserveOrderStockInSavepoint(c, tx, orderID); errors.Is(err, postgresrepo.ErrInsufficientStock) {
				logger.Error(logging.EventPaymentWebhookStockFailed, "payment_id", input.PaymentID, "order_id", orderID, "error", err)
				review(paymentservice.ReviewPaidStockUnavailable)
				return
			} else if err != nil {
				internal("stock_recovery", err)
				return
			}
		}

		_, err = tx.Exec(
			c,
			`UPDATE orders
					 SET status=$1,
					     payment_status=$1,
					     payment_id=NULLIF($2::BIGINT, 0::BIGINT),
					     payment_provider=NULLIF($3, ''),
					     provider_payment_id=NULLIF($4, ''),
					     paid_at=CASE WHEN $1='paid' THEN NOW() ELSE paid_at END,
					     cancelled_at=CASE WHEN $1='paid' THEN NULL WHEN $1 IN ('failed', 'cancelled') THEN NOW() ELSE cancelled_at END
					 WHERE id=$5`,
			newStatus,
			input.PaymentID,
			input.PaymentProvider,
			input.ProviderPaymentID,
			orderID,
		)
		if err != nil {
			internal("paid_order_update", err)
			return
		}
		if _, err := tx.Exec(c, "INSERT INTO shipments (order_id, status) VALUES ($1, $2) ON CONFLICT (order_id) DO NOTHING", orderID, domain.ShipmentStatusPreparing); err != nil {
			internal("shipment_insert", err)
			return
		}

		if _, err := tx.Exec(
			c,
			"UPDATE payment_webhook_events SET processed_at=NOW(), result=$1 WHERE event_key=$2",
			newStatus,
			eventKey,
		); err != nil {
			internal("paid_event_mark", err)
			return
		}
		outboxID, err := enqueuePaymentStatusEmail(c, tx, cfg, orderID, input.PaymentID, customerEmail, newStatus)
		if err != nil {
			internal("paid_email_enqueue", err)
			return
		}
		if _, err := tx.Exec(
			c,
			"INSERT INTO audit_logs (actor_email, action, entity_type, entity_id, metadata) VALUES ($1, $2, $3, $4, $5)",
			"payments-service",
			"payment_webhook_applied",
			"order",
			orderID,
			fmt.Sprintf(`{"payment_id":%d,"status":%q}`, input.PaymentID, newStatus),
		); err != nil {
			internal("paid_audit_insert", err)
			return
		}

		if err := tx.Commit(c); err != nil {
			internal("paid_commit", err)
			return
		}
		mailinfra.NotifyAfterCommit(c.Request.Context(), outboxID, notifiers...)

		logger.Info(logging.EventPaymentWebhookApplied, "payment_id", input.PaymentID, "order_id", orderID, "public_id", utils.EncodeID(orderID), "status", newStatus)

		c.JSON(http.StatusOK, gin.H{"status": newStatus, "payment_status": newStatus})
	}
}
