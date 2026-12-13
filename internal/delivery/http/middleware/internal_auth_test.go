package middleware

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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
	context.Request.Header.Set("X-Service-Signature", "legacy")
	if headers := normalizedInternalAuthHeaders(context); headers.signature != "" {
		t.Fatalf("legacy signature was accepted: %+v", headers)
	}
	context.Request.Header.Set(serviceTimestampHeader, "123")
	context.Request.Header.Set(serviceauth.SignatureV2Header, "signature")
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
	signed := map[string]string{serviceTimestampHeader: ts, serviceauth.SignatureV2Header: v2}
	if code := call(http.MethodPost, "/payments/webhook", signed); code != http.StatusNoContent {
		t.Fatalf("valid v2 = %d, want 204", code)
	}
	if code := call(http.MethodPost, "/payments/other", signed); code != http.StatusUnauthorized {
		t.Fatalf("v2 replayed on another path = %d, want 401", code)
	}
	if code := call(http.MethodPut, "/payments/webhook", signed); code != http.StatusUnauthorized {
		t.Fatalf("v2 replayed with another method = %d, want 401", code)
	}
	// The legacy format, valid for any route, is no longer accepted.
	legacy := hmac.New(sha256.New, []byte(secret))
	legacy.Write([]byte(ts + "."))
	legacy.Write(body)
	if code := call(http.MethodPost, "/payments/webhook", map[string]string{serviceTimestampHeader: ts, "X-Service-Signature": "sha256=" + hex.EncodeToString(legacy.Sum(nil))}); code != http.StatusUnauthorized {
		t.Fatalf("legacy only = %d, want 401", code)
	}
}
