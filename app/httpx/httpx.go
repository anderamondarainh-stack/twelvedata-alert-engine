// Package httpx holds the few HTTP conventions every controller shares: one
// error shape and one time format.
package httpx

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// TimeLayout is RFC 3339 in UTC with fixed milliseconds, e.g.
// 2026-12-12T15:00:00.480Z. The width is fixed on purpose: some RFC 3339
// parsers reject fractions that are not exactly 3 or 6 digits.
const TimeLayout = "2006-01-02T15:04:05.000Z"

// Time is a time.Time that travels as TimeLayout.
type Time struct{ time.Time }

// MarshalJSON implements json.Marshaler.
func (t Time) MarshalJSON() ([]byte, error) {
	return []byte(`"` + t.UTC().Format(TimeLayout) + `"`), nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (t *Time) UnmarshalJSON(b []byte) error {
	if len(b) < 2 || b[0] != '"' {
		return &time.ParseError{Value: string(b), Message: ": time must be an RFC 3339 string"}
	}
	v, err := time.Parse(time.RFC3339Nano, string(b[1:len(b)-1]))
	if err != nil {
		return err
	}
	t.Time = v.UTC()
	return nil
}

// Error writes the one error shape of the API: {"error": "what to fix"}.
func Error(c *gin.Context, status int, msg string) {
	c.AbortWithStatusJSON(status, gin.H{"error": msg})
}

// BadRequest is Error with 400.
func BadRequest(c *gin.Context, msg string) { Error(c, http.StatusBadRequest, msg) }

// Recover turns a panic in a handler into a 500 in the API's error shape.
func Recover() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in handler", "path", c.Request.URL.Path, "panic", r)
				Error(c, http.StatusInternalServerError, "internal error")
			}
		}()
		c.Next()
	}
}

// Log writes one line per request that failed or was slow; healthy traffic
// stays out of the log so it does not cost latency under load.
func Log() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		if d := time.Since(start); c.Writer.Status() >= 500 || d > time.Second {
			slog.Warn("http", "method", c.Request.Method, "path", c.Request.URL.Path,
				"status", c.Writer.Status(), "took", d.Round(time.Millisecond))
		}
	}
}

// LimitBody caps request bodies.
func LimitBody(n int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, n)
		c.Next()
	}
}
