package middleware

import (
	"net/http"
)

// DatabaseSyncMaintenance rejects mutating requests while the local mirror is
// being replaced from the remote primary.
func DatabaseSyncMaintenance(isSyncing func() bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isSyncing == nil || !isSyncing() || isSafeDatabaseSyncMethod(r.Method) {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Retry-After", "5")
			w.Header().Set("X-Maintenance-Mode", "true")
			w.Header().Set("X-Maintenance-Reason", "database_sync")
			writeAPIErrorDetails(w, http.StatusServiceUnavailable, "MAINTENANCE", "Service unavailable", map[string]any{"reason": "database_sync"})
		})
	}
}

func isSafeDatabaseSyncMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}
