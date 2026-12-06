package http

import (
	"slices"
	"testing"

	"Selecto-Ecommerce/internal/config"
)

func TestCorsNoLongerAllowsCutoverSignatureHeaders(t *testing.T) {
	headers := corsConfig(&config.Config{AppEnv: "production"}).AllowHeaders
	if !slices.Contains(headers, "Idempotency-Key") || !slices.Contains(headers, "Authorization") {
		t.Fatalf("CORS lost required headers: %v", headers)
	}
	for _, legacy := range []string{"X-Selecto-Signature", "X-Selecto-Timestamp", "X-Destry-Signature", "X-Destry-Timestamp"} {
		if slices.Contains(headers, legacy) {
			t.Fatalf("CORS still allows %s", legacy)
		}
	}
}
