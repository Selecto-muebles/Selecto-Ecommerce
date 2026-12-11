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

	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func performAdminRequest(t *testing.T, handler gin.HandlerFunc, method, target, body string, params gin.Params) (int, map[string]any) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	var reader io.Reader
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	c.Request = httptest.NewRequest(method, target, reader)
	if body != "" {
		c.Request.Header.Set("Content-Type", "application/json")
	}
	c.Params = params
	c.Set("email", "rc2-admin@selecto.test")
	handler(c)
	var out map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &out); err != nil {
		t.Fatalf("admin response is not JSON: %d %s", recorder.Code, recorder.Body.String())
	}
	return recorder.Code, out
}

func openPaymentReviewIDs(t *testing.T, pool *pgxpool.Pool, publicOrderID string) []int64 {
	t.Helper()
	code, out := performAdminRequest(t, AdminListPaymentReviewsHandler(&database.DB{Pool: pool}), http.MethodGet, "/admin/payment-reviews?status=open&page_size=100", "", nil)
	if code != http.StatusOK {
		t.Fatalf("list payment reviews = %d %v", code, out)
	}
	ids := []int64{}
	for _, raw := range out["items"].([]any) {
		item := raw.(map[string]any)
		if item["order_id"] == publicOrderID {
			if item["status"] != "open" || item["resolved_at"] != nil {
				t.Fatalf("open listing returned a resolved review: %v", item)
			}
			ids = append(ids, int64(item["id"].(float64)))
		}
	}
	return ids
}

func TestAdminSeesAndResolvesPaymentReviews(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 5, 2)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })
	publicID := utils.EncodeID(orderID)
	db := &database.DB{Pool: pool}
	orderParams := gin.Params{{Key: "id", Value: publicID}}

	code, order := performAdminRequest(t, AdminGetOrderHandler(db), http.MethodGet, "/admin/orders/"+publicID, "", orderParams)
	if code != http.StatusOK || order["needs_payment_review"] != false || len(order["payment_reviews"].([]any)) != 0 {
		t.Fatalf("order without reviews = %d %v", code, order)
	}

	code, out := deliverPaymentWebhook(t, pool, fmt.Sprintf(`{"payment_id":5001,"order_id":%q,"amount":150,"status":"paid"}`, publicID))
	assertWebhookAnswer(t, code, out, "pending", "paid", "amount_mismatch")

	code, order = performAdminRequest(t, AdminGetOrderHandler(db), http.MethodGet, "/admin/orders/"+publicID, "", orderParams)
	reviews, _ := order["payment_reviews"].([]any)
	if code != http.StatusOK || order["needs_payment_review"] != true || len(reviews) != 1 {
		t.Fatalf("order with open review = %d needs=%v reviews=%v", code, order["needs_payment_review"], reviews)
	}
	review := reviews[0].(map[string]any)
	if review["reason"] != "amount_mismatch" || review["status"] != "open" || review["payment_id"] != float64(5001) || review["amount"] != float64(150) || review["status_at_event"] != "pending" || review["order_id"] != publicID {
		t.Fatalf("review in order detail = %v", review)
	}

	ids := openPaymentReviewIDs(t, pool, publicID)
	if len(ids) != 1 {
		t.Fatalf("open reviews for the order = %v, want exactly one", ids)
	}
	if code, out := performAdminRequest(t, AdminListPaymentReviewsHandler(db), http.MethodGet, "/admin/payment-reviews?status=bogus", "", nil); code != http.StatusBadRequest {
		t.Fatalf("invalid status filter = %d %v", code, out)
	}

	resolve := AdminResolvePaymentReviewHandler(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	reviewParams := gin.Params{{Key: "id", Value: fmt.Sprint(ids[0])}}
	target := fmt.Sprintf("/admin/payment-reviews/%d/resolve", ids[0])
	if code, out := performAdminRequest(t, resolve, http.MethodPost, target, `{"note":"   "}`, reviewParams); code != http.StatusBadRequest {
		t.Fatalf("resolve without note = %d %v, want 400", code, out)
	}
	code, resolved := performAdminRequest(t, resolve, http.MethodPost, target, `{"note":"Devuelto el pago 5001 desde Mercado Pago"}`, reviewParams)
	if code != http.StatusOK || resolved["status"] != "resolved" || resolved["resolved_by"] != "rc2-admin@selecto.test" || resolved["resolution_note"] != "Devuelto el pago 5001 desde Mercado Pago" || resolved["resolved_at"] == nil {
		t.Fatalf("resolve = %d %v", code, resolved)
	}
	if code, out := performAdminRequest(t, resolve, http.MethodPost, target, `{"note":"otra vez"}`, reviewParams); code != http.StatusConflict {
		t.Fatalf("second resolve = %d %v, want 409", code, out)
	}
	if code, out := performAdminRequest(t, resolve, http.MethodPost, "/admin/payment-reviews/0/resolve", `{"note":"x"}`, gin.Params{{Key: "id", Value: "0"}}); code != http.StatusBadRequest {
		t.Fatalf("resolve invalid id = %d %v, want 400", code, out)
	}

	if ids := openPaymentReviewIDs(t, pool, publicID); len(ids) != 0 {
		t.Fatalf("open reviews after resolving = %v, want none", ids)
	}
	code, order = performAdminRequest(t, AdminGetOrderHandler(db), http.MethodGet, "/admin/orders/"+publicID, "", orderParams)
	if code != http.StatusOK || order["needs_payment_review"] != false || len(order["payment_reviews"].([]any)) != 1 {
		t.Fatalf("order after resolving = %d needs=%v", code, order["needs_payment_review"])
	}
	var audits int
	var orderStatus string
	if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM audit_logs WHERE entity_type='order' AND entity_id=$1 AND action='payment_review_resolved' AND actor_email='rc2-admin@selecto.test' AND metadata->>'note' LIKE 'Devuelto%'", orderID).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("resolution audits = %d, %v; want 1", audits, err)
	}
	if err := pool.QueryRow(ctx, "SELECT status FROM orders WHERE id=$1", orderID).Scan(&orderStatus); err != nil || orderStatus != "pending" {
		t.Fatalf("order status after resolving = %s, %v; resolving must not change the order", orderStatus, err)
	}
	// A re-delivery after the resolution answers the same and does not reopen the case.
	code, out = deliverPaymentWebhook(t, pool, fmt.Sprintf(`{"payment_id":5001,"order_id":%q,"amount":150,"status":"paid"}`, publicID))
	assertWebhookAnswer(t, code, out, "pending", "paid", "amount_mismatch")
	if ids := openPaymentReviewIDs(t, pool, publicID); len(ids) != 0 {
		t.Fatalf("re-delivery reopened the review: %v", ids)
	}
}

func TestAdminCancelRequiresForceWhenPaymentWasInitiated(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 5, 2)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })
	if _, err := pool.Exec(ctx, "UPDATE orders SET active_payment_preference_id='pref-live', active_checkout_url='https://checkout.example/live' WHERE id=$1", orderID); err != nil {
		t.Fatalf("set active preference: %v", err)
	}
	publicID := utils.EncodeID(orderID)
	handler := AdminCancelOrderHandler(&database.DB{Pool: pool}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	params := gin.Params{{Key: "id", Value: publicID}}
	target := "/admin/orders/" + publicID + "/cancel"

	for _, body := range []string{"", `{}`, `{"force":false}`} {
		code, out := performAdminRequest(t, handler, http.MethodPost, target, body, params)
		details, _ := out["details"].(map[string]any)
		if code != http.StatusConflict || out["error_code"] != "payment_in_progress" || details["force_required"] != true {
			t.Fatalf("cancel with body %q = %d %v, want 409 payment_in_progress", body, code, out)
		}
		assertOrderCancellationState(t, pool, orderID, productID, "pending", 5, 0)
	}
	if code, out := performAdminRequest(t, handler, http.MethodPost, target, `{"force":"yes"}`, params); code != http.StatusBadRequest {
		t.Fatalf("cancel with invalid payload = %d %v, want 400", code, out)
	}

	code, out := performAdminRequest(t, handler, http.MethodPost, target, `{"force":true}`, params)
	if code != http.StatusOK || out["status"] != "cancelled" {
		t.Fatalf("forced cancel = %d %v", code, out)
	}
	assertOrderCancellationState(t, pool, orderID, productID, "cancelled", 7, 1)
	var forced bool
	var preference string
	if err := pool.QueryRow(ctx, "SELECT (metadata->>'forced')::BOOLEAN, metadata->>'active_payment_preference_id' FROM audit_logs WHERE entity_type='order' AND entity_id=$1 AND action='order_cancelled'", orderID).Scan(&forced, &preference); err != nil || !forced || preference != "pref-live" {
		t.Fatalf("forced cancellation audit = %t/%q, %v", forced, preference, err)
	}

	var activePreference *string
	if err := pool.QueryRow(ctx, "SELECT active_payment_preference_id FROM orders WHERE id=$1", orderID).Scan(&activePreference); err != nil || activePreference != nil {
		t.Fatalf("active preference after forced cancel = %v, %v; want NULL", activePreference, err)
	}

	// The payment started before the cancellation is approved later, with stock still
	// available: the order the admin cancelled on purpose is not revived.
	code, out = deliverPaymentWebhook(t, pool, fmt.Sprintf(`{"payment_id":4001,"order_id":%q,"amount":200,"status":"paid"}`, publicID))
	assertWebhookAnswer(t, code, out, "cancelled", "paid", "paid_on_cancelled_order")
	state := readPaymentReviewState(t, pool, orderID, productID, "paid_on_cancelled_order")
	if state.orderStatus != "cancelled" || state.reviews != 1 || state.stock != 7 {
		t.Fatalf("state after late payment on admin-cancelled order = %+v", state)
	}
}
