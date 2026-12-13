package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/shared/serviceauth"

	"github.com/gin-gonic/gin"
)

func TestNormalizedInternalAuthHeadersIgnoresCutoverAliases(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = httptest.NewRequest("POST", "/payments/webhook", nil)
	context.Request.Header.Set("X-Selecto-Timestamp", "123")
	context.Request.Header.Set("X-Selecto-Signature", "signature")
	context.Request.Header.Set("X-Destry-Timestamp", "123")
	context.Request.Header.Set("X-Destry-Signature", "signature")
	if headers := normalizedInternalAuthHeaders(context); headers.timestamp != "" || headers.signature != "" {
		t.Fatalf("legacy headers were accepted: %+v", headers)
	}
	context.Request.Header.Set(serviceTimestampHeader, "123")
	context.Request.Header.Set(serviceSignatureHeader, "signature")
	if headers := normalizedInternalAuthHeaders(context); headers.timestamp != "123" || headers.signature != "signature" {
		t.Fatalf("service headers = %+v", headers)
	}
}

func TestInternalWebhookAuthBindsV2SignatureToMethodAndPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secret = "internal-secret-with-at-least-32-chars"
	body := []byte(`{"order_id":"1"}`)
	call := func(method, target string, headers map[string]string) int {
		recorder := httptest.NewRecorder()
		router := gin.New()
		router.Any("/*path", InternalWebhookAuth(secret, 5*time.Minute), func(c *gin.Context) { c.Status(http.StatusNoContent) })
		req := httptest.NewRequest(method, target, bytes.NewReader(body))
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		router.ServeHTTP(recorder, req)
		return recorder.Code
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	v2 := "sha256=" + serviceauth.SignatureV2(secret, http.MethodPost, "/payments/webhook", ts, body)
	legacy := "sha256=" + serviceauth.Signature(secret, ts, body)
	signed := map[string]string{serviceTimestampHeader: ts, serviceSignatureHeader: legacy, serviceauth.SignatureV2Header: v2}
	if code := call(http.MethodPost, "/payments/webhook", signed); code != http.StatusNoContent {
		t.Fatalf("valid v2 = %d, want 204", code)
	}
	if code := call(http.MethodPost, "/payments/other", signed); code != http.StatusUnauthorized {
		t.Fatalf("v2 replayed on another path = %d, want 401", code)
	}
	if code := call(http.MethodPut, "/payments/webhook", signed); code != http.StatusUnauthorized {
		t.Fatalf("v2 replayed with another method = %d, want 401", code)
	}
	// During the rollout a caller without v2 (payments not yet deployed) still works.
	if code := call(http.MethodPost, "/payments/webhook", map[string]string{serviceTimestampHeader: ts, serviceSignatureHeader: legacy}); code != http.StatusNoContent {
		t.Fatalf("legacy only = %d, want 204", code)
	}
}
