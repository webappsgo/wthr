package middleware

import (
	"net/http"
	"sync/atomic"

	"github.com/webappsgo/wthr/src/config"
)

// ActiveRequestLimitMiddleware rejects work above the live configured cap without queueing it.
func ActiveRequestLimitMiddleware() func(http.Handler) http.Handler {
	var active atomic.Int64
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			limit := config.DefaultLimitsConfig().EffectiveMaxActiveRequests()
			if cfg := config.GetGlobalConfig(); cfg != nil {
				limit = cfg.Server.Limits.EffectiveMaxActiveRequests()
			}
			if active.Add(1) > int64(limit) {
				active.Add(-1)
				w.Header().Set("Retry-After", "1")
				writeAPIError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Server is at capacity")
				return
			}
			defer active.Add(-1)
			next.ServeHTTP(w, r)
		})
	}
}
