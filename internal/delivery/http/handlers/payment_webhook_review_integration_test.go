package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

const paymentReviewTestRecipient = "revision-pagos@selecto.test"

func deliverPaymentWebhook(t *testing.T, pool *pgxpool.Pool, body string) (int, map[string]any) {
	t.Helper()
	cfg := &config.Config{StorefrontURL: "http://localhost:5173", AdminURL: "http://localhost:5174", PaymentReviewAlertEmails: []string{paymentReviewTestRecipient}}
	handler := PaymentWebhookHandler(&database.DB{Pool: pool}, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/payments/webhook", bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")
	handler(c)
	var out map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &out); err != nil {
		t.Fatalf("webhook response is not JSON: %d %s", recorder.Code, recorder.Body.String())
	}
	return recorder.Code, out
}

// assertWebhookAnswer checks the full contract with the payments service: a 2xx
// whose payment_status echoes the delivered status stops its retries.
func assertWebhookAnswer(t *testing.T, code int, out map[string]any, wantStatus, wantPaymentStatus, wantReview string) {
	t.Helper()
	review, _ := out["review"].(string)
	if code != http.StatusOK || out["status"] != wantStatus || out["payment_status"] != wantPaymentStatus || review != wantReview {
		t.Fatalf("webhook answer = %d %v, want 200 status=%q payment_status=%q review=%q", code, out, wantStatus, wantPaymentStatus, wantReview)
	}
}

type paymentReviewState struct {
	events, reviews, audits, alerts, stock int
	orderStatus, eventResult               string
	orderPaymentID                         int64
}

func readPaymentReviewState(t *testing.T, pool *pgxpool.Pool, orderID, productID int, reason string) paymentReviewState {
	t.Helper()
	ctx := context.Background()
	var state paymentReviewState
	queries := []struct {
		sql  string
		args []any
		dest any
	}{
		{"SELECT COUNT(*) FROM payment_webhook_events WHERE order_id=$1 AND status='paid'", []any{orderID}, &state.events},
		{"SELECT COALESCE(MAX(result), '') FROM payment_webhook_events WHERE order_id=$1 AND result LIKE 'review_%'", []any{orderID}, &state.eventResult},
		{"SELECT COUNT(*) FROM order_payment_reviews WHERE order_id=$1 AND reason=$2 AND resolved_at IS NULL", []any{orderID, reason}, &state.reviews},
		{"SELECT COUNT(*) FROM audit_logs WHERE entity_type='order' AND entity_id=$1 AND action='payment_review_required' AND metadata->>'reason'=$2", []any{orderID, reason}, &state.audits},
		{"SELECT COUNT(*) FROM email_outbox WHERE template='payment_review_alert' AND recipient=$1 AND event_key LIKE $2", []any{paymentReviewTestRecipient, fmt.Sprintf("payment-review:%d:%s:%%", orderID, reason)}, &state.alerts},
		{"SELECT stock FROM products WHERE id=$1", []any{productID}, &state.stock},
		{"SELECT status FROM orders WHERE id=$1", []any{orderID}, &state.orderStatus},
		{"SELECT COALESCE(payment_id, 0) FROM orders WHERE id=$1", []any{orderID}, &state.orderPaymentID},
	}
	for _, query := range queries {
		if err := pool.QueryRow(ctx, query.sql, query.args...).Scan(query.dest); err != nil {
			t.Fatalf("read payment review state (%s): %v", query.sql, err)
		}
	}
	return state
}

func cancelExpiredOrderWithPreference(t *testing.T, pool *pgxpool.Pool, orderID int) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "UPDATE orders SET expires_at=TIMESTAMPTZ '2000-01-01 00:00:00+00', active_payment_preference_id='late-paid-pref' WHERE id=$1", orderID); err != nil {
		t.Fatalf("expire order with preference: %v", err)
	}
	if released, err := ReleaseExpiredPendingOrdersWithAudit(ctx, &database.DB{Pool: pool}, 15*time.Minute, 10); err != nil || released < 1 {
		t.Fatalf("release order = %d, %v", released, err)
	}
}

func TestPaidWebhookWithoutStockOnCancelledOrderIsParkedForReview(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 0, 1)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })
	// A second line that still has stock proves that a partial reservation is undone.
	var availableProductID int
	if err := pool.QueryRow(ctx, "INSERT INTO products (name,price,stock,active) VALUES ('RC2 available',50,4,TRUE) RETURNING id").Scan(&availableProductID); err != nil {
		t.Fatalf("seed second product: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DELETE FROM products WHERE id=$1", availableProductID) })
	if _, err := pool.Exec(ctx, "INSERT INTO order_items (order_id,product_id,quantity,price) VALUES ($1,$2,1,50)", orderID, availableProductID); err != nil {
		t.Fatalf("seed second order item: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE orders SET total=150 WHERE id=$1", orderID); err != nil {
		t.Fatalf("update order total: %v", err)
	}
	cancelExpiredOrderWithPreference(t, pool, orderID)
	// Another customer bought the released unit before the late payment arrived.
	if _, err := pool.Exec(ctx, "UPDATE products SET stock=0 WHERE id=$1", productID); err != nil {
		t.Fatalf("sell out product: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE products SET stock=4 WHERE id=$1", availableProductID); err != nil {
		t.Fatalf("reset second product stock: %v", err)
	}

	body := fmt.Sprintf(`{"payment_id":777001,"payment_provider":"mercadopago","provider_payment_id":"777001","order_id":%q,"amount":150,"status":"paid"}`, utils.EncodeID(orderID))
	for attempt := 1; attempt <= 3; attempt++ {
		code, out := deliverPaymentWebhook(t, pool, body)
		assertWebhookAnswer(t, code, out, "cancelled", "paid", "paid_stock_unavailable")
	}

	state := readPaymentReviewState(t, pool, orderID, productID, "paid_stock_unavailable")
	want := paymentReviewState{events: 1, reviews: 1, audits: 1, alerts: 1, stock: 0, orderStatus: "cancelled", eventResult: "review_paid_stock_unavailable"}
	if state != want {
		t.Fatalf("state after redeliveries = %+v, want %+v", state, want)
	}
	var availableStock int
	if err := pool.QueryRow(ctx, "SELECT stock FROM products WHERE id=$1", availableProductID).Scan(&availableStock); err != nil || availableStock != 4 {
		t.Fatalf("stock of the available line = %d, %v; want 4 (partial reservation must be rolled back)", availableStock, err)
	}
	var provider, providerPaymentID, statusAtEvent string
	var paymentID, amountCents int64
	if err := pool.QueryRow(ctx, "SELECT payment_id, provider, provider_payment_id, amount_cents, status_at_event FROM order_payment_reviews WHERE order_id=$1", orderID).Scan(&paymentID, &provider, &providerPaymentID, &amountCents, &statusAtEvent); err != nil {
		t.Fatalf("read review: %v", err)
	}
	if paymentID != 777001 || provider != "mercadopago" || providerPaymentID != "777001" || amountCents != 15000 || statusAtEvent != "cancelled" {
		t.Fatalf("review = %d/%s/%s/%d/%s, want the payment identity and amount", paymentID, provider, providerPaymentID, amountCents, statusAtEvent)
	}
}

func TestSecondPaymentOnPaidOrderIsParkedAsDuplicate(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 5, 1)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })
	publicID := utils.EncodeID(orderID)

	first := fmt.Sprintf(`{"payment_id":1001,"order_id":%q,"amount":100,"status":"paid"}`, publicID)
	code, out := deliverPaymentWebhook(t, pool, first)
	assertWebhookAnswer(t, code, out, "paid", "paid", "")
	// The same payment again, re-delivered and under its provider identity, stays idempotent.
	code, out = deliverPaymentWebhook(t, pool, first)
	assertWebhookAnswer(t, code, out, "paid", "paid", "")
	code, out = deliverPaymentWebhook(t, pool, fmt.Sprintf(`{"payment_id":1001,"payment_provider":"mercadopago","provider_payment_id":"1001","order_id":%q,"amount":100,"status":"paid"}`, publicID))
	assertWebhookAnswer(t, code, out, "paid", "paid", "")
	if state := readPaymentReviewState(t, pool, orderID, productID, "duplicate_payment"); state.reviews != 0 || state.alerts != 0 {
		t.Fatalf("same payment opened a review: %+v", state)
	}

	second := fmt.Sprintf(`{"payment_id":1002,"order_id":%q,"amount":100,"status":"paid"}`, publicID)
	for attempt := 1; attempt <= 2; attempt++ {
		code, out = deliverPaymentWebhook(t, pool, second)
		assertWebhookAnswer(t, code, out, "paid", "paid", "duplicate_payment")
	}
	state := readPaymentReviewState(t, pool, orderID, productID, "duplicate_payment")
	want := paymentReviewState{events: 3, reviews: 1, audits: 1, alerts: 1, stock: 5, orderStatus: "paid", eventResult: "review_duplicate_payment", orderPaymentID: 1001}
	if state != want {
		t.Fatalf("state after duplicate payment = %+v, want %+v", state, want)
	}
	var auditedPaymentID int64
	if err := pool.QueryRow(ctx, "SELECT (metadata->>'payment_id')::BIGINT FROM audit_logs WHERE entity_type='order' AND entity_id=$1 AND action='payment_review_required'", orderID).Scan(&auditedPaymentID); err != nil || auditedPaymentID != 1002 {
		t.Fatalf("audited duplicate payment = %d, %v; want 1002", auditedPaymentID, err)
	}
}

func TestPaidWebhookAmountMismatchIsParkedForReview(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 5, 2)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })

	body := fmt.Sprintf(`{"payment_id":2001,"order_id":%q,"amount":150,"status":"paid"}`, utils.EncodeID(orderID))
	for attempt := 1; attempt <= 2; attempt++ {
		code, out := deliverPaymentWebhook(t, pool, body)
		assertWebhookAnswer(t, code, out, "pending", "paid", "amount_mismatch")
	}
	state := readPaymentReviewState(t, pool, orderID, productID, "amount_mismatch")
	want := paymentReviewState{events: 1, reviews: 1, audits: 1, alerts: 1, stock: 5, orderStatus: "pending", eventResult: "review_amount_mismatch"}
	if state != want {
		t.Fatalf("state after amount mismatch = %+v, want %+v", state, want)
	}
}

func TestPaidWebhookOnCancelledOrderWithoutPreferenceIsParkedForReview(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 5, 1)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })
	if _, err := pool.Exec(ctx, "UPDATE orders SET status='cancelled', payment_status='cancelled', cancelled_at=NOW() WHERE id=$1", orderID); err != nil {
		t.Fatalf("cancel order: %v", err)
	}

	body := fmt.Sprintf(`{"payment_id":2101,"order_id":%q,"amount":100,"status":"paid"}`, utils.EncodeID(orderID))
	for attempt := 1; attempt <= 2; attempt++ {
		code, out := deliverPaymentWebhook(t, pool, body)
		assertWebhookAnswer(t, code, out, "cancelled", "paid", "paid_on_cancelled_order")
	}
	state := readPaymentReviewState(t, pool, orderID, productID, "paid_on_cancelled_order")
	want := paymentReviewState{events: 1, reviews: 1, audits: 1, alerts: 1, stock: 5, orderStatus: "cancelled", eventResult: "review_paid_on_cancelled_order"}
	if state != want {
		t.Fatalf("state after paid on cancelled order = %+v, want %+v", state, want)
	}
}

func TestRedeliveredPaidEventIgnoredBeforeReviewsReachesReview(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 5, 2)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })
	// Row left by the previous handler version: recorded, ignored, still being retried.
	if _, err := pool.Exec(ctx, "INSERT INTO payment_webhook_events (event_key, payment_id, order_id, status, amount_cents, processed_at, result) VALUES ($1, 2201, $2, 'paid', 15000, NOW(), 'ignored_amount_mismatch')", fmt.Sprintf("2201:%d:paid", orderID), orderID); err != nil {
		t.Fatalf("seed legacy event: %v", err)
	}

	body := fmt.Sprintf(`{"payment_id":2201,"order_id":%q,"amount":150,"status":"paid"}`, utils.EncodeID(orderID))
	for attempt := 1; attempt <= 2; attempt++ {
		code, out := deliverPaymentWebhook(t, pool, body)
		assertWebhookAnswer(t, code, out, "pending", "paid", "amount_mismatch")
	}
	state := readPaymentReviewState(t, pool, orderID, productID, "amount_mismatch")
	want := paymentReviewState{events: 1, reviews: 1, audits: 1, alerts: 1, stock: 5, orderStatus: "pending", eventResult: "review_amount_mismatch"}
	if state != want {
		t.Fatalf("state after legacy redelivery = %+v, want %+v", state, want)
	}
}

func TestWebhookAnswersAlwaysCarryPaymentStatus(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 5, 1)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })
	publicID := utils.EncodeID(orderID)

	failed := fmt.Sprintf(`{"payment_id":3001,"order_id":%q,"amount":100,"status":"failed"}`, publicID)
	code, out := deliverPaymentWebhook(t, pool, failed)
	assertWebhookAnswer(t, code, out, "pending", "failed", "")
	code, out = deliverPaymentWebhook(t, pool, failed) // re-delivery after a lost answer
	assertWebhookAnswer(t, code, out, "pending", "failed", "")

	code, out = deliverPaymentWebhook(t, pool, fmt.Sprintf(`{"payment_id":3002,"order_id":%q,"amount":100,"status":"paid"}`, publicID))
	assertWebhookAnswer(t, code, out, "paid", "paid", "")
	// A cancelled attempt of another payment does not touch the paid order and needs no review.
	cancelled := fmt.Sprintf(`{"payment_id":3003,"order_id":%q,"amount":100,"status":"cancelled"}`, publicID)
	for attempt := 1; attempt <= 2; attempt++ {
		code, out = deliverPaymentWebhook(t, pool, cancelled)
		assertWebhookAnswer(t, code, out, "paid", "cancelled", "")
	}
	var reviews int
	if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM order_payment_reviews WHERE order_id=$1", orderID).Scan(&reviews); err != nil || reviews != 0 {
		t.Fatalf("reviews for non-paid events = %d, %v; want 0", reviews, err)
	}
	var status, paymentStatus string
	var paymentID int64
	if err := pool.QueryRow(ctx, "SELECT status, payment_status, payment_id FROM orders WHERE id=$1", orderID).Scan(&status, &paymentStatus, &paymentID); err != nil || status != "paid" || paymentStatus != "paid" || paymentID != 3002 {
		t.Fatalf("order = %s/%s/%d, %v; want paid/paid/3002", status, paymentStatus, paymentID, err)
	}
}
