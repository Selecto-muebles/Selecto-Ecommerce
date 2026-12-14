package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

// useStoreSettings replaces the singleton settings row for one test and restores
// the previous row afterwards. Handler tests run sequentially in this package.
func useStoreSettings(t *testing.T, pool *pgxpool.Pool, body string) {
	t.Helper()
	ctx := context.Background()
	var previous []byte
	if err := pool.QueryRow(ctx, `SELECT row_to_json(s)::TEXT FROM store_settings s WHERE id`).Scan(&previous); err != nil {
		t.Fatalf("read store settings: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `UPDATE store_settings s SET (support_email, support_whatsapp, support_hours, delivery_timing,
			free_shipping_postal_ranges, out_of_zone_shipping_fee) = (SELECT r.support_email, r.support_whatsapp, r.support_hours,
			r.delivery_timing, r.free_shipping_postal_ranges, r.out_of_zone_shipping_fee
			FROM json_populate_record(NULL::store_settings, $1::json) r) WHERE s.id`, string(previous))
		_, _ = pool.Exec(ctx, `DELETE FROM audit_logs WHERE entity_type='store_settings' AND actor_email='rc2-admin@selecto.test'`)
	})
	code, out := performAdminRequest(t, AdminReplaceStoreSettingsHandler(&database.DB{Pool: pool}, slog.New(slog.NewTextHandler(io.Discard, nil))), http.MethodPut, "/admin/store-settings", body, nil)
	if code != http.StatusOK {
		t.Fatalf("replace store settings = %d %v", code, out)
	}
}

func publicGET(t *testing.T, handler gin.HandlerFunc, target string) (int, http.Header, map[string]any) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, target, nil)
	handler(c)
	var out map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s is not JSON: %d %s", target, recorder.Code, recorder.Body.String())
	}
	return recorder.Code, recorder.Header(), out
}

func TestStoreSettingsAdminReplaceIsAuditedAndPublished(t *testing.T) {
	pool := integrationPool(t)
	db := &database.DB{Pool: pool}
	useStoreSettings(t, pool, `{"support_email":" ventas@example.com ","support_whatsapp":"5491122334455","support_hours":"Lunes a viernes de 9 a 18",
		"delivery_timing":"Entre 3 y 7 días hábiles","free_shipping_postal_ranges":[{"from":1600,"to":1699},{"from":1000,"to":1499}],"out_of_zone_shipping_fee":1500.5}`)

	code, headers, out := publicGET(t, PublicStoreSettingsHandler(db), "/store-settings")
	ranges, _ := out["free_shipping_postal_ranges"].([]any)
	if code != http.StatusOK || headers.Get("Cache-Control") != "public, max-age=60" || out["support_email"] != "ventas@example.com" ||
		out["out_of_zone_shipping_fee"] != 1500.5 || len(ranges) != 2 || ranges[0].(map[string]any)["from"] != float64(1000) || len(out) != 6 {
		t.Fatalf("public store settings = %d %v %v", code, headers, out)
	}
	var audits int
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM audit_logs WHERE action='store_settings_updated'
		AND entity_type='store_settings' AND actor_email='rc2-admin@selecto.test' AND metadata->'after'->>'support_whatsapp'='5491122334455'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("store settings audit rows = %d, %v", audits, err)
	}

	for name, body := range map[string]string{
		"overlapping ranges":  `{"free_shipping_postal_ranges":[{"from":1000,"to":1500},{"from":1400,"to":1600}]}`,
		"fee with 3 decimals": `{"out_of_zone_shipping_fee":10.005}`,
		"invalid whatsapp":    `{"support_whatsapp":"+54 9 11"}`,
		"not an object":       `[]`,
	} {
		code, out := performAdminRequest(t, AdminReplaceStoreSettingsHandler(db, slog.New(slog.NewTextHandler(io.Discard, nil))), http.MethodPut, "/admin/store-settings", body, nil)
		if code != http.StatusBadRequest || out["error_code"] != "invalid_input" {
			t.Fatalf("%s: replace = %d %v, want 400 invalid_input", name, code, out)
		}
	}
	code, out = performAdminRequest(t, AdminGetStoreSettingsHandler(db), http.MethodGet, "/admin/store-settings", "", nil)
	if code != http.StatusOK || out["support_hours"] != "Lunes a viernes de 9 a 18" || out["out_of_zone_shipping_fee"] != 1500.5 {
		t.Fatalf("rejected writes changed the settings: %d %v", code, out)
	}

	quotes := map[string]struct {
		code   int
		postal string
		free   bool
		fee    float64
	}{
		"1425":      {http.StatusOK, "1425", true, 0},
		"C1425ABC":  {http.StatusOK, "1425", true, 0},
		"9410":      {http.StatusOK, "9410", false, 1500.5},
		"12":        {http.StatusBadRequest, "", false, 0},
		"ABCDEFGHI": {http.StatusBadRequest, "", false, 0},
	}
	for postal, want := range quotes {
		code, _, out := publicGET(t, ShippingQuoteHandler(db), "/shipping/quote?postal_code="+postal)
		if code != want.code {
			t.Fatalf("quote %s = %d %v", postal, code, out)
		}
		if code == http.StatusOK && (out["postal_code"] != want.postal || out["free"] != want.free || out["fee"] != want.fee || out["currency"] != "ARS") {
			t.Fatalf("quote %s = %v", postal, out)
		}
		if code == http.StatusBadRequest && out["error_code"] != "invalid_input" {
			t.Fatalf("invalid quote %s = %v", postal, out)
		}
	}
}

func TestCreateOrderChargesShippingOutsideFreeZoneAndPaymentUsesTotal(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	useStoreSettings(t, pool, `{"free_shipping_postal_ranges":[{"from":1000,"to":8999}],"out_of_zone_shipping_fee":1500.50}`)
	email := fmt.Sprintf("shipping-fee-%d@selecto.test", time.Now().UnixNano())
	userID := seedVolumePricingUser(t, pool, email)
	if _, err := pool.Exec(ctx, "UPDATE users SET postal_code='9410', province='Tierra del Fuego' WHERE id=$1", userID); err != nil {
		t.Fatal(err)
	}
	var productID int
	if err := pool.QueryRow(ctx, `INSERT INTO products (name,price,stock,active) VALUES ('Shipping fee product',1000,5,TRUE) RETURNING id`).Scan(&productID); err != nil {
		t.Fatal(err)
	}
	orderID := createVolumePricingOrder(t, pool, email, fmt.Sprintf(`{"items":[{"product_id":%q,"quantity":1}]}`, utils.EncodeID(productID)), http.StatusCreated)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })

	var total, fee float64
	if err := pool.QueryRow(ctx, "SELECT total, shipping_fee FROM orders WHERE id=$1", orderID).Scan(&total, &fee); err != nil || total != 2500.5 || fee != 1500.5 {
		t.Fatalf("order total/shipping = %.2f/%.2f, %v; want 2500.50/1500.50", total, fee, err)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/orders/x", nil)
	order, err := fetchOrder(c, &database.DB{Pool: pool}, orderID, email, false)
	if err != nil || order.Total != 2500.5 || order.Subtotal != 1000 || order.ShippingFee != 1500.5 {
		t.Fatalf("customer order amounts = %+v, %v", order, err)
	}
	adminOrder, err := adminOrderDetail(ctx, &database.DB{Pool: pool}, orderID)
	if err != nil || adminOrder["total"] != 2500.5 || adminOrder["subtotal"] != 1000.0 || adminOrder["shipping_fee"] != 1500.5 {
		t.Fatalf("admin order amounts = %v, %v", adminOrder, err)
	}
	var mailTotal, mailShipping string
	if err := pool.QueryRow(ctx, `SELECT payload->>'total', payload->>'shipping_fee' FROM email_outbox WHERE event_key=$1`, fmt.Sprintf("order-created:%d", orderID)).Scan(&mailTotal, &mailShipping); err != nil || mailTotal != "$ 2500.50" || mailShipping != "$ 1500.50" {
		t.Fatalf("order mail total/shipping = %q/%q, %v", mailTotal, mailShipping, err)
	}

	publicID := utils.EncodeID(orderID)
	code, out := deliverPaymentWebhook(t, pool, fmt.Sprintf(`{"payment_id":%d,"order_id":%q,"amount":1000,"status":"paid"}`, 91000+orderID, publicID))
	assertWebhookAnswer(t, code, out, "pending", "paid", "amount_mismatch")
	code, out = deliverPaymentWebhook(t, pool, fmt.Sprintf(`{"payment_id":%d,"order_id":%q,"amount":2500.5,"status":"paid"}`, 92000+orderID, publicID))
	assertWebhookAnswer(t, code, out, "paid", "paid", "")
	var receiptTotal, receiptShipping int64
	if err := pool.QueryRow(ctx, `SELECT (payload->'receipt'->>'total_cents')::BIGINT, (payload->'receipt'->>'shipping_cents')::BIGINT
		FROM email_outbox WHERE event_key LIKE $1 AND template='payment_status'`, fmt.Sprintf("payment-status:%d:%%:paid", orderID)).Scan(&receiptTotal, &receiptShipping); err != nil || receiptTotal != 250050 || receiptShipping != 150050 {
		t.Fatalf("receipt total/shipping = %d/%d, %v", receiptTotal, receiptShipping, err)
	}
}

func TestCreateOrderInsideFreeZoneAndWithoutRangesKeepsTotals(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	for name, settings := range map[string]string{
		"no ranges":   `{"out_of_zone_shipping_fee":999}`,
		"inside zone": `{"free_shipping_postal_ranges":[{"from":1000,"to":1000}],"out_of_zone_shipping_fee":999}`,
	} {
		t.Run(name, func(t *testing.T) {
			useStoreSettings(t, pool, settings)
			email := fmt.Sprintf("shipping-free-%d@selecto.test", time.Now().UnixNano())
			userID := seedVolumePricingUser(t, pool, email)
			var productID int
			if err := pool.QueryRow(ctx, `INSERT INTO products (name,price,stock,active) VALUES ('Free shipping product',19.99,5,TRUE) RETURNING id`).Scan(&productID); err != nil {
				t.Fatal(err)
			}
			orderID := createVolumePricingOrder(t, pool, email, fmt.Sprintf(`{"items":[{"product_id":%q,"quantity":2}]}`, utils.EncodeID(productID)), http.StatusCreated)
			t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })
			var total, fee float64
			var mailShipping *string
			if err := pool.QueryRow(ctx, `SELECT o.total, o.shipping_fee, e.payload->>'shipping_fee' FROM orders o
				JOIN email_outbox e ON e.event_key='order-created:'||o.id WHERE o.id=$1`, orderID).Scan(&total, &fee, &mailShipping); err != nil {
				t.Fatal(err)
			}
			if total != 37.98 || fee != 0 || mailShipping != nil {
				t.Fatalf("total/shipping/mail = %.2f/%.2f/%v, want 37.98/0/none", total, fee, mailShipping)
			}
		})
	}
}

func TestOrderCreatedBeforeShippingColumnReportsZeroFee(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	userID, productID, orderID := seedPendingOrder(t, pool, 5, 2)
	t.Cleanup(func() { cleanupOrderFixture(ctx, pool, orderID, productID, userID) })
	var email string
	if err := pool.QueryRow(ctx, "SELECT email FROM users WHERE id=$1", userID).Scan(&email); err != nil {
		t.Fatal(err)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/orders/x", nil)
	order, err := fetchOrder(c, &database.DB{Pool: pool}, orderID, email, false)
	if err != nil || order.Total != 200 || order.Subtotal != 200 || order.ShippingFee != 0 {
		t.Fatalf("legacy customer order = %+v, %v", order, err)
	}
	adminOrder, err := adminOrderDetail(ctx, &database.DB{Pool: pool}, orderID)
	if err != nil || adminOrder["subtotal"] != 200.0 || adminOrder["shipping_fee"] != 0.0 {
		t.Fatalf("legacy admin order = %v, %v", adminOrder, err)
	}
}
