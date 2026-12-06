package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"Selecto-Ecommerce/internal/infrastructure/database"

	"github.com/gin-gonic/gin"
)

func TestCustomerOrdersShowPurchaseSnapshotAndArePaged(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 5, 1)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })
	var secondOrder int
	if err := pool.QueryRow(ctx, "INSERT INTO orders (user_id,status,payment_status,total) VALUES ($1,'cancelled','cancelled',100) RETURNING id", userID).Scan(&secondOrder); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DELETE FROM orders WHERE id=$1", secondOrder) })
	if _, err := pool.Exec(ctx, "UPDATE order_items SET product_name_snapshot='Nombre al comprar' WHERE order_id=$1", orderID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE products SET name='Nombre nuevo' WHERE id=$1", productID); err != nil {
		t.Fatal(err)
	}
	var email string
	if err := pool.QueryRow(ctx, "SELECT email FROM users WHERE id=$1", userID).Scan(&email); err != nil {
		t.Fatal(err)
	}
	db := &database.DB{Pool: pool}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/orders/x", nil)
	order, err := fetchOrder(c, db, orderID, email, false)
	if err != nil || len(order.Items) != 1 || order.Items[0].Name != "Nombre al comprar" {
		t.Fatalf("customer order items = %+v, %v; want the purchase-time name", order, err)
	}
	list := func(query string) []OrderResponse {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/my-orders"+query, nil)
		c.Set("email", email)
		GetMyOrdersHandler(db)(c)
		var orders []OrderResponse
		if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &orders) != nil {
			t.Fatalf("/my-orders%s = %d %s", query, recorder.Code, recorder.Body.String())
		}
		return orders
	}
	if all := list(""); len(all) != 2 || all[1].ShippingAddress != nil {
		t.Fatalf("/my-orders = %d orders", len(all))
	}
	if page := list("?limit=1&offset=1"); len(page) != 1 {
		t.Fatalf("/my-orders page = %d orders, want 1", len(page))
	}
}
