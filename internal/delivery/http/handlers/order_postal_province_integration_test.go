package handlers

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
)

// A customer whose postal code belongs to another province cannot buy until
// the address is fixed; the storefront reads this exact message to point at
// the postal code field. The rejection is logged with only the two fields.
func TestCreateOrderRejectsPostalCodeFromAnotherProvince(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	email := fmt.Sprintf("postal-province-%d@selecto.test", time.Now().UnixNano())
	userID := seedVolumePricingUser(t, pool, email)
	if _, err := pool.Exec(ctx, "UPDATE users SET postal_code='1425', province='Córdoba' WHERE id=$1", userID); err != nil {
		t.Fatal(err)
	}
	var productID int
	if err := pool.QueryRow(ctx, `INSERT INTO products (name,price,stock,active) VALUES ('Postal province product',1000,5,TRUE) RETURNING id`).Scan(&productID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, 0, productID, userID) })

	var logs bytes.Buffer
	handler := CreateOrderHandler(&database.DB{Pool: pool}, &config.Config{OrderPendingTTL: 15 * time.Minute, StorefrontURL: "http://localhost:5173"}, slog.New(slog.NewTextHandler(&logs, nil)))
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(fmt.Sprintf(`{"terms_version":"1.0","items":[{"product_id":%q,"quantity":1}]}`, utils.EncodeID(productID))))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("Idempotency-Key", fmt.Sprintf("test-order-%d", time.Now().UnixNano()))
	c.Set("email", email)
	handler(c)

	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), `"error":"postal code does not match province"`) {
		t.Fatalf("create order = %d %s, want 400 postal code does not match province", recorder.Code, recorder.Body.String())
	}
	var stock, orders int
	if err := pool.QueryRow(ctx, "SELECT stock, (SELECT COUNT(*) FROM orders WHERE user_id=$2) FROM products WHERE id=$1", productID, userID).Scan(&stock, &orders); err != nil || stock != 5 || orders != 0 {
		t.Fatalf("stock/orders = %d/%d, %v; want 5/0", stock, orders, err)
	}
	if line := logs.String(); !strings.Contains(line, "order_postal_province_mismatch") || !strings.Contains(line, "postal_code=1425") || strings.Contains(line, email) {
		t.Fatalf("log = %q, want the mismatch event without the email", line)
	}
}
