package middleware

import (
	"net/http/httptest"
	"testing"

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
