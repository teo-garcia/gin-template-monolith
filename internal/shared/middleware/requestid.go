// Package middleware holds the cross-cutting request pipeline: correlation,
// logging, the response envelope, error translation, CORS, security headers,
// rate limiting, and timeouts.
package middleware

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	// RequestIDHeader is the portfolio-wide correlation header.
	RequestIDHeader = "X-Request-ID"
	// RequestIDKey is the Gin context key the rest of the service reads.
	RequestIDKey = "requestID"
	// startTimeKey records when the request entered the pipeline.
	startTimeKey = "requestStart"
)

// RequestID adopts an inbound X-Request-ID or generates one, exposes it on the
// context for logs and envelopes, and echoes it back on the response.
//
// Accepting the client's value is what makes a trace stitch together across
// services; generating one guarantees every log line has something to join on.
// A client value is kept only when it is a short token of letters, digits, dot,
// underscore, or hyphen, so it can never inject markup or log lines.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(RequestIDHeader)
		if !validRequestID(id) {
			id = uuid.NewString()
		}
		c.Set(RequestIDKey, id)
		c.Header(RequestIDHeader, id)
		c.Next()
	}
}

// GetRequestID returns the correlation ID for the current request.
func GetRequestID(c *gin.Context) string {
	if id, ok := c.Get(RequestIDKey); ok {
		if s, ok := id.(string); ok {
			return s
		}
	}
	return ""
}

// validRequestID reports whether id matches ^[A-Za-z0-9._-]{1,128}$.
func validRequestID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9',
			ch == '.', ch == '_', ch == '-':
		default:
			return false
		}
	}
	return true
}
