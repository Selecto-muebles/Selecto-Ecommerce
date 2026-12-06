package handlers

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/apperrors"
	"Selecto-Ecommerce/internal/shared/logging"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

// paymentReviewItem is an approved payment that could not be applied to its
// order and waits for an operator decision (confirm the sale or refund).
type paymentReviewItem struct {
	ID                int64      `json:"id"`
	OrderID           string     `json:"order_id"`
	OrderStatus       string     `json:"order_status"`
	Reason            string     `json:"reason"`
	PaymentID         *int64     `json:"payment_id"`
	Provider          string     `json:"payment_provider"`
	ProviderPaymentID string     `json:"provider_payment_id"`
	Amount            *float64   `json:"amount"`
	StatusAtEvent     string     `json:"status_at_event"`
	Status            string     `json:"status"`
	CreatedAt         time.Time  `json:"created_at"`
	ResolvedAt        *time.Time `json:"resolved_at"`
	ResolvedBy        string     `json:"resolved_by"`
	ResolutionNote    string     `json:"resolution_note"`
}

const paymentReviewColumns = `r.id, r.order_id, o.status, r.reason, r.payment_id, COALESCE(r.provider, ''), COALESCE(r.provider_payment_id, ''),
	r.amount_cents, r.status_at_event, r.created_at, r.resolved_at, COALESCE(r.resolved_by, ''), COALESCE(r.resolution_note, '')
	FROM order_payment_reviews r JOIN orders o ON o.id=r.order_id`

type paymentReviewQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func queryPaymentReviews(ctx context.Context, db paymentReviewQuerier, tail string, args ...any) ([]paymentReviewItem, error) {
	rows, err := db.Query(ctx, "SELECT "+paymentReviewColumns+" "+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]paymentReviewItem, 0)
	for rows.Next() {
		var item paymentReviewItem
		var orderID int
		var paymentID, amountCents sql.NullInt64
		var resolvedAt sql.NullTime
		if err := rows.Scan(&item.ID, &orderID, &item.OrderStatus, &item.Reason, &paymentID, &item.Provider, &item.ProviderPaymentID, &amountCents, &item.StatusAtEvent, &item.CreatedAt, &resolvedAt, &item.ResolvedBy, &item.ResolutionNote); err != nil {
			return nil, err
		}
		item.OrderID = utils.EncodeID(orderID)
		item.Status = "open"
		if paymentID.Valid {
			item.PaymentID = &paymentID.Int64
		}
		if amountCents.Valid {
			amount := float64(amountCents.Int64) / 100
			item.Amount = &amount
		}
		if resolvedAt.Valid {
			item.Status = "resolved"
			item.ResolvedAt = &resolvedAt.Time
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// AdminListPaymentReviewsHandler lists payment reviews; status accepts open,
// resolved or empty for both.
func AdminListPaymentReviewsHandler(db *database.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page := adminPagination(c)
		status := strings.TrimSpace(c.Query("status"))
		if status != "" && status != "open" && status != "resolved" {
			apperrors.BadRequest(c, "invalid status")
			return
		}
		const filter = `($1='' OR ($1='open' AND r.resolved_at IS NULL) OR ($1='resolved' AND r.resolved_at IS NOT NULL))`
		var total int
		if err := db.Pool.QueryRow(c, "SELECT COUNT(*) FROM order_payment_reviews r WHERE "+filter, status).Scan(&total); err != nil {
			apperrors.Internal(c)
			return
		}
		items, err := queryPaymentReviews(c, db.Pool, "WHERE "+filter+" ORDER BY r.created_at DESC, r.id DESC LIMIT $2 OFFSET $3", status, page.PageSize, page.Offset)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "page": page.Page, "page_size": page.PageSize, "total": total})
	}
}

type paymentReviewResolveInput struct {
	Note string `json:"note"`
}

// AdminResolvePaymentReviewHandler closes a review with the operator's note. It
// records the decision only: it never changes the order, its stock or the payment.
func AdminResolvePaymentReviewHandler(db *database.DB, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id < 1 {
			apperrors.BadRequest(c, "invalid review id")
			return
		}
		var input paymentReviewResolveInput
		note := ""
		if c.ShouldBindJSON(&input) == nil {
			note = strings.TrimSpace(input.Note)
		}
		if note == "" || len(note) > 2000 {
			apperrors.BadRequest(c, "note is required and must be at most 2000 characters")
			return
		}
		tx, err := db.Pool.Begin(c)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		defer tx.Rollback(c)
		var orderID int
		var reason string
		var resolvedAt sql.NullTime
		if err := tx.QueryRow(c, "SELECT order_id, reason, resolved_at FROM order_payment_reviews WHERE id=$1 FOR UPDATE", id).Scan(&orderID, &reason, &resolvedAt); err != nil {
			handleAdminLookupErr(c, err, "payment review not found")
			return
		}
		if resolvedAt.Valid {
			apperrors.JSON(c, http.StatusConflict, apperrors.CodeConflict, "payment review is already resolved", nil)
			return
		}
		actor := adminActor(c)
		if _, err := tx.Exec(c, "UPDATE order_payment_reviews SET resolved_at=NOW(), resolved_by=$2, resolution_note=$3 WHERE id=$1", id, actor, note); err != nil {
			apperrors.Internal(c)
			return
		}
		if err := writeAuditTx(c, tx, actor, "payment_review_resolved", "order", orderID, gin.H{"review_id": id, "reason": reason, "note": note}); err != nil {
			apperrors.Internal(c)
			return
		}
		items, err := queryPaymentReviews(c, tx, "WHERE r.id=$1", id)
		if err != nil || len(items) != 1 {
			apperrors.Internal(c)
			return
		}
		if err := tx.Commit(c); err != nil {
			apperrors.Internal(c)
			return
		}
		logger.Info(logging.EventAdminPaymentReviewResolved, "review_id", id, "order_id", orderID, "reason", reason)
		c.JSON(http.StatusOK, items[0])
	}
}
