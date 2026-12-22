package middleware

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/trace"
)

func TestLoggerCorrelatesTraceWithoutSensitiveRequestData(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	router := gin.New()
	router.Use(Logger(logger))
	router.GET("/tasks/:id", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	traceID := trace.TraceID{1}
	spanID := trace.SpanID{2}
	spanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID,
		SpanID:  spanID,
	})
	request := httptest.NewRequest(http.MethodGet, "/tasks/123?token=secret", http.NoBody)
	request.RemoteAddr = "203.0.113.10:1234"
	request = request.WithContext(trace.ContextWithSpanContext(request.Context(), spanContext))
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	var event map[string]any
	if err := json.Unmarshal(output.Bytes(), &event); err != nil {
		t.Fatalf("decode log event: %v", err)
	}
	if event["trace_id"] != traceID.String() {
		t.Fatalf("trace_id = %v, want %s", event["trace_id"], traceID.String())
	}
	if event["span_id"] != spanID.String() {
		t.Fatalf("span_id = %v, want %s", event["span_id"], spanID.String())
	}
	if event["route"] != "/tasks/:id" {
		t.Fatalf("route = %v, want /tasks/:id", event["route"])
	}
	if _, exists := event["query"]; exists {
		t.Fatal("query must not be logged")
	}
	if _, exists := event["ip"]; exists {
		t.Fatal("client IP must not be logged")
	}
}

func TestSafeRequestEvents(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var out bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&out, nil))
	r := gin.New()
	r.Use(RequestID(), Logger(logger), Recovery(), ErrorHandler())
	r.GET("/tasks/:id", func(c *gin.Context) {
		switch c.Param("id") {
		case "private-panic":
			panic("private-panic-value")
		case "private-failure":
			_ = c.Error(errors.New("private-driver-error"))
		case "private-invalid":
			c.Status(422)
		default:
			c.Status(200)
		}
	})
	for _, tc := range []struct {
		path   string
		status int
		level  string
	}{
		{"/tasks/private-value", 200, "INFO"},
		{"/tasks/private-invalid", 422, "WARN"},
		{"/tasks/private-failure", 500, "ERROR"},
		{"/tasks/private-panic", 500, "ERROR"},
		{"/private-route", 404, "WARN"},
		{"/health/private-route", 404, "WARN"},
	} {
		out.Reset()
		req := httptest.NewRequest(http.MethodGet, tc.path+"?q=private-query", http.NoBody)
		req.Header.Set(RequestIDHeader, "probe-id")
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		var event map[string]any
		if err := json.Unmarshal(out.Bytes(), &event); err != nil || bytes.Contains(out.Bytes(), []byte("private-")) {
			t.Fatalf("expected one redacted event for status %d", tc.status)
		}
		if _, ok := event["duration_ms"].(float64); !ok || event["request_id"] != "probe-id" || event["status"] != float64(tc.status) || event["level"] != tc.level || event["msg"] != "request" || res.Code != tc.status {
			t.Fatalf("unexpected event %v", event)
		}
		if tc.status == 500 && event["error_kind"] == nil {
			t.Fatal("missing failure category")
		}
	}
}
