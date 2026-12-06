package middleware

import (
	"log/slog"
	"net/http"
	"sync"
	"time"

	"Selecto-Ecommerce/internal/shared/logging"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/trace"
)

const (
	rateLimitLogInterval = time.Second
	readLogInterval      = time.Second
)

type requestLogSampler struct {
	mu                   sync.Mutex
	lastRateLimitLog     time.Time
	suppressedRateLimits uint64
	lastReadLog          map[string]time.Time
	suppressedReads      map[string]uint64
}

func (s *requestLogSampler) allow(method, path string, status int, now time.Time) (bool, uint64) {
	if (path == "/health" || path == "/ready") && status < http.StatusInternalServerError {
		return false, 0
	}
	if status == http.StatusTooManyRequests {
		s.mu.Lock()
		defer s.mu.Unlock()

		if !s.lastRateLimitLog.IsZero() && now.Sub(s.lastRateLimitLog) < rateLimitLogInterval {
			s.suppressedRateLimits++
			return false, 0
		}

		suppressed := s.suppressedRateLimits
		s.suppressedRateLimits = 0
		s.lastRateLimitLog = now
		return true, suppressed
	}
	if method != http.MethodGet || status >= http.StatusBadRequest {
		return true, 0
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastReadLog == nil {
		s.lastReadLog = make(map[string]time.Time)
		s.suppressedReads = make(map[string]uint64)
	}
	key := method + " " + path
	if last := s.lastReadLog[key]; !last.IsZero() && now.Sub(last) < readLogInterval {
		s.suppressedReads[key]++
		return false, 0
	}

	suppressed := s.suppressedReads[key]
	s.suppressedReads[key] = 0
	s.lastReadLog[key] = now
	return true, suppressed
}

func RequestContext(logger *slog.Logger) gin.HandlerFunc {
	sampler := &requestLogSampler{}

	return func(c *gin.Context) {
		// Client-supplied identifiers end up in logs, response headers and calls to
		// the payments service: only short opaque tokens are accepted.
		requestID := c.GetHeader("X-Request-ID")
		if !validRequestID(requestID) {
			requestID = utils.NewRequestID()
		}
		correlationID := c.GetHeader("X-Correlation-ID")
		if !validRequestID(correlationID) {
			correlationID = requestID
		}

		c.Set("request_id", requestID)
		c.Set("correlation_id", correlationID)
		c.Writer.Header().Set("X-Request-ID", requestID)
		c.Writer.Header().Set("X-Correlation-ID", correlationID)

		start := time.Now()
		c.Next()
		completedAt := time.Now()
		path := c.FullPath()
		if path == "" {
			path = c.Request.URL.Path
		}
		shouldLog, suppressed := sampler.allow(c.Request.Method, path, c.Writer.Status(), completedAt)
		if !shouldLog {
			return
		}

		fields := []any{
			"request_id", requestID,
			"correlation_id", correlationID,
			"method", c.Request.Method,
			"path", path,
			"status", c.Writer.Status(),
			"latency_ms", completedAt.Sub(start).Milliseconds(),
			"client_ip", c.ClientIP(),
			"suppressed_since_last", suppressed,
			"rate_limit_policy", c.GetString("rate_limit_policy"),
			"verified_edge_client", c.GetString(rateLimitClientKey) != "",
		}
		if span := trace.SpanContextFromContext(c.Request.Context()); span.IsValid() && span.IsSampled() {
			fields = append(fields, "trace_id", span.TraceID().String(), "span_id", span.SpanID().String())
		}
		logger.Info(logging.EventHTTPRouteCompleted, fields...)
	}
}

func RequestID(c *gin.Context) string {
	value, _ := c.Get("request_id")
	if id, ok := value.(string); ok {
		return id
	}
	return ""
}

func CorrelationID(c *gin.Context) string {
	value, _ := c.Get("correlation_id")
	if id, ok := value.(string); ok {
		return id
	}
	return ""
}

func NoCache(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusNoContent)
}

// PrivateResponses marks every answer of an authenticated route as not
// storable, so a shared cache or CDN never keeps a session-dependent response.
// Handlers may still tighten it, never relax it to public.
func PrivateResponses(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Next()
}

func validRequestID(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, char := range value {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_' || char == '.' || char == ':') {
			return false
		}
	}
	return true
}
