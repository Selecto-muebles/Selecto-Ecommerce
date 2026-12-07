package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"Selecto-Ecommerce/internal/config"

	"github.com/gin-gonic/gin"
)

func TestAdminPaymentsProxyRejectsPathTraversal(t *testing.T) {
	handler := AdminPaymentsProxyHandler(&config.Config{PaymentsServiceURL: "http://127.0.0.1:1"}, "/internal/admin/payments/:payment_id")
	for _, value := range []string{"..", ".", "../../internal/x", "a/b", "id with space"} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/admin/payments/x", nil)
		c.Params = gin.Params{{Key: "payment_id", Value: value}}
		handler(c)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("payment_id %q = %d, want 400", value, recorder.Code)
		}
	}
}

func TestCheckoutRejectionExposesOnlyThePaymentsErrorCode(t *testing.T) {
	payload := map[string]any{"error_code": "INVALID_SELLER", "error": "seller 12345 token APP_USR-secret expired"}
	if code := paymentsErrorCode(payload); code != "INVALID_SELLER" {
		t.Fatalf("error code = %q", code)
	}
	if code := paymentsErrorCode(map[string]any{"error_code": "<b>html</b>"}); code != "" {
		t.Fatalf("unsafe error code forwarded: %q", code)
	}
}
