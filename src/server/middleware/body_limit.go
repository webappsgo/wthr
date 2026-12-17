// Package middleware - Request body size limiter per AI.md requirements
package middleware

import (
	"net/http"

	"github.com/webappsgo/wthr/src/config"
)

// BodySizeLimit constants per AI.md requirements
const (
	// DefaultMaxBodySize is 10MB per AI.md requirements
	DefaultMaxBodySize = 10 << 20
)

// BodySizeLimitMiddleware limits request body size per AI.md requirements
// Default: 10MB (max_body_size: 10MB)
func BodySizeLimitMiddleware(maxSize int64) func(http.Handler) http.Handler {
	return bodySizeLimitMiddleware(func() int64 { return maxSize })
}

// ConfiguredBodySizeLimitMiddleware reads the merged limit on every request so reloads apply immediately.
func ConfiguredBodySizeLimitMiddleware() func(http.Handler) http.Handler {
	return bodySizeLimitMiddleware(func() int64 {
		if cfg := config.GetGlobalConfig(); cfg != nil {
			return cfg.Server.Limits.EffectiveMaxBodyBytes()
		}
		return DefaultMaxBodySize
	})
}

func bodySizeLimitMiddleware(maxSize func() int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			limit := maxSize()
			if limit <= 0 {
				limit = DefaultMaxBodySize
			}
			// Skip body size check for GET, HEAD, OPTIONS requests
			if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
				next.ServeHTTP(w, r)
				return
			}

			// Check Content-Length header if present
			if r.ContentLength > limit {
				writeAPIError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Request body too large")
				return
			}

			// Wrap body with size limiter
			r.Body = http.MaxBytesReader(w, r.Body, limit)

			next.ServeHTTP(w, r)
		})
	}
}
