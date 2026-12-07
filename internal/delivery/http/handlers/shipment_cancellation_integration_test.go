package handlers

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
)

func TestCancellingShipmentOfPaidOrderRestoresStockAndOpensRefundReview(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 3, 2)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM shipments WHERE order_id=$1", orderID)
		cleanupOrderFixture(ctx, pool, orderID, productID, userID)
	})
	if _, err := pool.Exec(ctx, "UPDATE orders SET status='paid', payment_status='paid', payment_id=$2, paid_at=NOW() WHERE id=$1", orderID, 770000+orderID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO shipments (order_id, status) VALUES ($1, 'preparing')", orderID); err != nil {
		t.Fatal(err)
	}
	handler := AdminUpdateShipmentHandler(&database.DB{Pool: pool}, &config.Config{StorefrontURL: "http://localhost:5173"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	params := gin.Params{{Key: "id", Value: utils.EncodeID(orderID)}}
	for attempt := 0; attempt < 2; attempt++ {
		code, out := performAdminRequest(t, handler, http.MethodPatch, "/shipment", `{"status":"cancelled"}`, params)
		if code != http.StatusOK {
			t.Fatalf("cancel shipment = %d %v", code, out)
		}
	}
	var stock, reviews int
	var amount int64
	if err := pool.QueryRow(ctx, "SELECT stock FROM products WHERE id=$1", productID).Scan(&stock); err != nil || stock != 5 {
		t.Fatalf("stock after cancelling an undispatched shipment = %d, %v; want 5", stock, err)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*), MAX(amount_cents) FROM order_payment_reviews WHERE order_id=$1 AND reason='shipment_cancelled' AND resolved_at IS NULL`, orderID).Scan(&reviews, &amount); err != nil || reviews != 1 || amount != 20000 {
		t.Fatalf("refund reviews = %d amount %d, %v; want one review for 200.00", reviews, amount, err)
	}
}
