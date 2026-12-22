package middleware

import (
	"log/slog"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/trace"
)

// quietPaths are scraped or polled constantly; logging them would bury real
// traffic under health-check noise.
var quietPaths = []string{"/health", "/metrics"}

// Logger emits one structured line per request.
//
// The level tracks the outcome: 5xx is an error, 4xx is a warning, everything
// else is info. That means an alert on `level=error` is meaningful without any
// further filtering.
func Logger(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		// Save the original context before Timeout installs a child and cancels it on return.
		client := c.Request.Context()

		c.Next()

		if isQuiet(c.FullPath()) && c.Writer.Status() < 400 {
			return
		}

		status := c.Writer.Status()
		if client.Err() != nil {
			status = 499
		}
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		attrs := []any{
			slog.String("request_id", GetRequestID(c)),
			slog.String("method", c.Request.Method),
			slog.String("route", route),
			slog.Int("status", status),
			slog.Float64("duration_ms", float64(time.Since(start))/float64(time.Millisecond)),
			slog.Int("bytes", c.Writer.Size()),
		}
		spanContext := trace.SpanContextFromContext(c.Request.Context())
		if spanContext.IsValid() {
			attrs = append(
				attrs,
				slog.String("trace_id", spanContext.TraceID().String()),
				slog.String("span_id", spanContext.SpanID().String()),
			)
		}

		ctx := c.Request.Context()
		switch {
		case status >= 500:
			kind := c.GetString("error_kind")
			if kind == "" {
				kind = "application"
			}
			logger.ErrorContext(ctx, "request", append(attrs, slog.String("error_kind", kind))...)
		case status >= 400:
			logger.WarnContext(ctx, "request", attrs...)
		default:
			logger.InfoContext(ctx, "request", attrs...)
		}
	}
}

func isQuiet(path string) bool {
	for _, prefix := range quietPaths {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}
