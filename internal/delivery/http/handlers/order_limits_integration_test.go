package handlers

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
)

func TestStockSetDiscountsUnitsReservedByPendingOrders(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	// 3 units left to sell plus 2 held by a pending order: 5 on hand.
	userID, productID, orderID := seedPendingOrder(t, pool, 3, 2)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM audit_logs WHERE entity_type='product' AND entity_id=$1", productID)
		cleanupOrderFixture(ctx, pool, orderID, productID, userID)
	})
	handler := AdminAdjustProductStockHandler(&database.DB{Pool: pool}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	params := gin.Params{{Key: "id", Value: utils.EncodeID(productID)}}
	code, out := performAdminRequest(t, handler, http.MethodPost, "/stock", `{"mode":"set","quantity":5,"reason":"conteo"}`, params)
	if code != http.StatusOK {
		t.Fatalf("set stock = %d %v", code, out)
	}
	var stock int
	if err := pool.QueryRow(ctx, "SELECT stock FROM products WHERE id=$1", productID).Scan(&stock); err != nil || stock != 3 {
		t.Fatalf("stock after counting 5 on hand with 2 reserved = %d, %v; want 3", stock, err)
	}
	code, out = performAdminRequest(t, handler, http.MethodPost, "/stock", `{"mode":"set","quantity":1,"reason":"conteo"}`, params)
	if code != http.StatusConflict || out["details"].(map[string]any)["reserved_units"] != float64(2) {
		t.Fatalf("set below reserved = %d %v, want 409 with reserved_units", code, out)
	}
	// When the pending order expires its 2 units return: 5 on hand, not 7.
	if _, err := pool.Exec(ctx, "UPDATE products SET stock=stock+2 WHERE id=$1", productID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT stock FROM products WHERE id=$1", productID).Scan(&stock); err != nil || stock != 5 {
		t.Fatalf("stock after release = %d, want 5", stock)
	}
}

func TestStockSetDiscountsPaidUnitsStillOnHand(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	// 3 units left to sell plus 2 sold and paid, still in the warehouse: 5 on hand.
	userID, productID, orderID := seedPendingOrder(t, pool, 3, 2)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM audit_logs WHERE entity_type='product' AND entity_id=$1", productID)
		_, _ = pool.Exec(ctx, "DELETE FROM shipments WHERE order_id=$1", orderID)
		cleanupOrderFixture(ctx, pool, orderID, productID, userID)
	})
	if _, err := pool.Exec(ctx, "UPDATE orders SET status='paid' WHERE id=$1", orderID); err != nil {
		t.Fatal(err)
	}
	handler := AdminAdjustProductStockHandler(&database.DB{Pool: pool}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	params := gin.Params{{Key: "id", Value: utils.EncodeID(productID)}}
	stockAfterSet := func(quantity int) int {
		t.Helper()
		code, out := performAdminRequest(t, handler, http.MethodPost, "/stock", fmt.Sprintf(`{"mode":"set","quantity":%d,"reason":"conteo"}`, quantity), params)
		if code != http.StatusOK {
			t.Fatalf("set stock %d = %d %v", quantity, code, out)
		}
		var stock int
		if err := pool.QueryRow(ctx, "SELECT stock FROM products WHERE id=$1", productID).Scan(&stock); err != nil {
			t.Fatal(err)
		}
		return stock
	}
	// Paid without a shipment row yet.
	if got := stockAfterSet(5); got != 3 {
		t.Fatalf("paid order without shipment: stock = %d, want 3", got)
	}
	for _, status := range []string{"preparing", "ready_for_dispatch"} {
		if _, err := pool.Exec(ctx, `INSERT INTO shipments(order_id,status) VALUES($1,$2)
			ON CONFLICT (order_id) DO UPDATE SET status=EXCLUDED.status`, orderID, status); err != nil {
			t.Fatal(err)
		}
		if got := stockAfterSet(5); got != 3 {
			t.Fatalf("paid order %s: stock = %d, want 3", status, got)
		}
	}
	// Once shipped the units left the warehouse: everything counted is for sale.
	if _, err := pool.Exec(ctx, "UPDATE shipments SET status='shipped' WHERE order_id=$1", orderID); err != nil {
		t.Fatal(err)
	}
	if got := stockAfterSet(5); got != 5 {
		t.Fatalf("shipped order: stock = %d, want 5", got)
	}
}

func TestCreateOrderLimitsUnpaidOrdersAndRejectsFreeProducts(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	email := fmt.Sprintf("hoarder-%d@selecto.test", time.Now().UnixNano())
	userID := seedVolumePricingUser(t, pool, email)
	var productID, freeID int
	if err := pool.QueryRow(ctx, `INSERT INTO products (name,price,stock,active) VALUES ('Hoarded product',10,500,TRUE) RETURNING id`).Scan(&productID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO products (name,price,stock,active) VALUES ('Free product',0,5,TRUE) RETURNING id`).Scan(&freeID); err != nil {
		t.Fatal(err)
	}
	orders := []int{}
	t.Cleanup(func() {
		for _, orderID := range orders {
			cleanupOrderFixture(ctx, pool, orderID, 0, 0)
		}
		cleanupOrderFixture(ctx, pool, 0, freeID, 0)
		cleanupOrderFixture(ctx, pool, 0, productID, userID)
	})
	item := func(id, quantity int) string {
		return fmt.Sprintf(`{"items":[{"product_id":%q,"quantity":%d}]}`, utils.EncodeID(id), quantity)
	}
	createVolumePricingOrder(t, pool, email, item(freeID, 1), http.StatusBadRequest)
	orders = append(orders, createVolumePricingOrder(t, pool, email, item(productID, 60), http.StatusCreated))
	createVolumePricingOrder(t, pool, email, item(productID, 41), http.StatusConflict)
	orders = append(orders, createVolumePricingOrder(t, pool, email, item(productID, 40), http.StatusCreated))
	var otherID int
	if err := pool.QueryRow(ctx, `INSERT INTO products (name,price,stock,active) VALUES ('Other product',10,10,TRUE) RETURNING id`).Scan(&otherID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, 0, otherID, 0) })
	orders = append(orders, createVolumePricingOrder(t, pool, email, item(otherID, 1), http.StatusCreated))
	createVolumePricingOrder(t, pool, email, item(otherID, 1), http.StatusConflict)
	var stock int
	if err := pool.QueryRow(ctx, "SELECT stock FROM products WHERE id=$1", productID).Scan(&stock); err != nil || stock != 400 {
		t.Fatalf("stock after limited orders = %d, %v; want 400", stock, err)
	}
}

func TestAdminCannotPublishProductsWithoutPrice(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	db := &database.DB{Pool: pool}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	code, out := performAdminRequest(t, AdminCreateProductHandler(db, logger), http.MethodPost, "/admin/products", `{"name":"Sin precio","price":0,"stock":1}`, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("create with price 0 = %d %v", code, out)
	}
	if code, out := performAdminRequest(t, CreateProductHandler(db, logger), http.MethodPost, "/products", `{"name":"Sin precio","price":0,"stock":1}`, nil); code != http.StatusBadRequest {
		t.Fatalf("legacy create with price 0 = %d %v", code, out)
	}
	var productID int
	if err := pool.QueryRow(ctx, `INSERT INTO products (name,price,stock,active) VALUES ('Legacy zero price',0,1,FALSE) RETURNING id`).Scan(&productID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DELETE FROM products WHERE id=$1", productID) })
	params := gin.Params{{Key: "id", Value: utils.EncodeID(productID)}}
	if code, out := performAdminRequest(t, AdminUpdateProductStatusHandler(db, logger), http.MethodPatch, "/status", `{"active":true}`, params); code != http.StatusConflict {
		t.Fatalf("activate product without price = %d %v", code, out)
	}
	if code, out := performAdminRequest(t, AdminUpdateProductHandler(db, logger), http.MethodPatch, "/admin/products", `{"price":0}`, params); code != http.StatusBadRequest {
		t.Fatalf("update price to 0 = %d %v", code, out)
	}
}
