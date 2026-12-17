package middleware

import (
	"net/http"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/buildstamp"
)

// BuildStampHeader identifies the running build on API and server-sent event
// responses so open clients can recover after an update.
func BuildStampHeader() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiPrefix := "/api/"
			if cfg := config.GetGlobalConfig(); cfg != nil {
				apiPrefix = strings.TrimRight(cfg.GetAPIPath(), "/") + "/"
			}
			if strings.HasPrefix(r.URL.Path, apiPrefix) || strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
				w.Header().Set("X-Build", buildstamp.Stamp())
			}
			next.ServeHTTP(w, r)
		})
	}
}
