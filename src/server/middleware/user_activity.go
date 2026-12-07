package middleware

import (
	"bufio"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

type activityResponseWriter struct {
	http.ResponseWriter
	status int
}

func (w *activityResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *activityResponseWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(data)
}
func (w *activityResponseWriter) Flush() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}
func (w *activityResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	return hijacker.Hijack()
}
func (w *activityResponseWriter) Push(target string, opts *http.PushOptions) error {
	if pusher, ok := w.ResponseWriter.(http.Pusher); ok {
		return pusher.Push(target, opts)
	}
	return http.ErrNotSupported
}
func (w *activityResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// UserAPIActivity records authenticated request counts without retaining paths, bodies, or IPs.
func UserAPIActivity(store *database.Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userID := int64(reqctx.GetInt(r.Context(), "user_id"))
			if userID <= 0 {
				next.ServeHTTP(w, r)
				return
			}
			wrapped := &activityResponseWriter{ResponseWriter: w}
			next.ServeHTTP(wrapped, r)
			result := "success"
			if wrapped.status >= http.StatusBadRequest {
				result = "failure"
			}
			if err := model.RecordUserAPIRequest(store, userID, result, time.Now().UTC()); err != nil && r.Context().Err() == nil {
				log.Printf("WARNING: failed to record coarse user API activity: %v", err)
			}
		})
	}
}
