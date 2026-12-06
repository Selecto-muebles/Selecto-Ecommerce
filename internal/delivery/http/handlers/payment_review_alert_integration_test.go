package handlers

import (
	"bytes"
	"context"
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
)

func TestPaymentReviewAlertsEveryAdminWhenNoRecipientIsConfigured(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 5, 2)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })
	suffix := time.Now().UnixNano()
	admins := []string{fmt.Sprintf("alert-admin-a-%d@selecto.test", suffix), fmt.Sprintf("alert-admin-b-%d@selecto.test", suffix)}
	customer := fmt.Sprintf("alert-customer-%d@selecto.test", suffix)
	for _, email := range admins {
		if _, err := pool.Exec(ctx, "INSERT INTO users (email,password,role) VALUES ($1,'unused','admin')", email); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, "INSERT INTO users (email,password,role) VALUES ($1,'unused','user')", customer); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE email=ANY($1)", append(admins, customer))
	})

	cfg := &config.Config{StorefrontURL: "http://localhost:5173", AdminURL: "http://localhost:5174"}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	body := fmt.Sprintf(`{"payment_id":%d,"order_id":%q,"amount":150,"status":"paid"}`, 3000+orderID, utils.EncodeID(orderID))
	c.Request = httptest.NewRequest(http.MethodPost, "/payments/webhook", bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")
	PaymentWebhookHandler(&database.DB{Pool: pool}, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))(c)
	if recorder.Code != http.StatusOK {
		t.Fatalf("webhook = %d %s", recorder.Code, recorder.Body.String())
	}
	for _, recipient := range append(admins, customer) {
		var alerts int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM email_outbox WHERE template='payment_review_alert' AND recipient=$1
			AND event_key LIKE $2`, recipient, fmt.Sprintf("payment-review:%d:%%", orderID)).Scan(&alerts); err != nil {
			t.Fatal(err)
		}
		want := 1
		if recipient == customer {
			want = 0
		}
		if alerts != want {
			t.Fatalf("alerts for %s = %d, want %d", recipient, alerts, want)
		}
	}
}
