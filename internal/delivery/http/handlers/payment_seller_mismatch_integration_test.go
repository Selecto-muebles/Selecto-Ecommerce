package handlers

import (
	"context"
	"fmt"
	"testing"

	"Selecto-Ecommerce/internal/shared/utils"
)

// A payment of one of our orders that another Mercado Pago account collected is
// parked for review: the order stays pending, its stock stays reserved and the
// operators are alerted once, however many times payments re-delivers it.
func TestSellerMismatchPaymentIsParkedWithoutTouchingTheOrder(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 5, 1)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })
	body := fmt.Sprintf(`{"payment_id":880001,"order_id":%q,"amount":100,"status":"seller_mismatch"}`, utils.EncodeID(orderID))
	for attempt := 1; attempt <= 3; attempt++ {
		code, out := deliverPaymentWebhook(t, pool, body)
		assertWebhookAnswer(t, code, out, "pending", "seller_mismatch", "seller_mismatch")
	}
	state := readPaymentReviewState(t, pool, orderID, productID, "seller_mismatch")
	want := paymentReviewState{events: 0, reviews: 1, audits: 1, alerts: 1, stock: 5, orderStatus: "pending", eventResult: "review_seller_mismatch"}
	if state != want {
		t.Fatalf("state after redeliveries = %+v, want %+v", state, want)
	}
}
