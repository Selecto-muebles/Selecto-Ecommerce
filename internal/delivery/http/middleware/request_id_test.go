package middleware

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRequestContextReplacesUnsafeRequestIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(RequestContext(slog.New(slog.NewTextHandler(io.Discard, nil))))
	router.GET("/x", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for value, keep := range map[string]bool{
		"req-123_abc.def:1":                true,
		"bad id with spaces":               false,
		"<script>":                         false,
		strings.Repeat("a", 129):           false,
		"line\r\nX-Injected: 1":            false,
		"0f8fad5b-d9cb-469f-a165-70867728": true,
	} {
		request := httptest.NewRequest(http.MethodGet, "/x", nil)
		request.Header["X-Request-Id"] = []string{value}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		got := recorder.Header().Get("X-Request-ID")
		if (got == value) != keep || got == "" {
			t.Fatalf("X-Request-ID %q answered as %q (keep=%v)", value, got, keep)
		}
	}
}
