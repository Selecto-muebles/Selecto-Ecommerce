package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestTraceRequestsPreservesHTTPResponse(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder), sdktrace.WithSampler(sdktrace.AlwaysSample()))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(t.Context())
	})
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(TraceRequests())
	router.GET("/orders/:id", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	request := httptest.NewRequest(http.MethodGet, "/orders/order-123?token=not-for-telemetry", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "{\"ok\":true}" {
		t.Fatalf("tracing changed HTTP behavior: %d %s", response.Code, response.Body.String())
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Name() != "GET /orders/:id" {
		t.Fatalf("expected one span with a route template, got %v", spans)
	}
	for _, field := range spans[0].Attributes() {
		if strings.Contains(field.Value.Emit(), "order-123") || strings.Contains(field.Value.Emit(), "not-for-telemetry") {
			t.Fatalf("trace leaked URL data in %s", field.Key)
		}
	}
}

func TestTraceRequestsFlushesSampledSpansBeforeRequestEnds(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter, sdktrace.WithBatchTimeout(time.Hour)),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(t.Context())
	})
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(TraceRequests())
	router.GET("/health", func(c *gin.Context) { c.Status(http.StatusOK) })
	router.GET("/catalog", func(c *gin.Context) { c.Status(http.StatusOK) })
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/catalog", nil))
	spans := exporter.GetSpans()
	if len(spans) != 1 || spans[0].Name != "GET /catalog" {
		t.Fatalf("sampled request was not exported before returning: %v", spans)
	}
}

func TestTraceRequestsIgnoresClientChosenTraceIdentity(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder), sdktrace.WithSampler(sdktrace.TraceIDRatioBased(0.01)))
	previous := otel.GetTracerProvider()
	previousPropagator := otel.GetTextMapPropagator()
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		otel.SetTextMapPropagator(previousPropagator)
		_ = provider.Shutdown(t.Context())
	})
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(TraceRequests())
	router.GET("/catalog", func(c *gin.Context) { c.Status(http.StatusOK) })
	for i := 0; i < 50; i++ {
		request := httptest.NewRequest(http.MethodGet, "/catalog", nil)
		// Trace ID 0...01 is always below a ratio threshold.
		request.Header.Set("traceparent", "00-00000000000000000000000000000001-0000000000000001-01")
		router.ServeHTTP(httptest.NewRecorder(), request)
	}
	if sampled := len(recorder.Ended()); sampled > 10 {
		t.Fatalf("client-chosen trace IDs forced %d of 50 requests to be sampled", sampled)
	}
}
