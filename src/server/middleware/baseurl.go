package middleware

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/webappsgo/wthr/src/util"
)

// BaseURLPrefix strips a configured or trusted-proxy path prefix before routing.
func BaseURLPrefix(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := util.RequestBaseURL(r)
		if prefix != "/" && (r.URL.Path == prefix || strings.HasPrefix(r.URL.Path, prefix+"/")) {
			r.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
			if r.URL.Path == "" {
				r.URL.Path = "/"
			}
			r.URL.RawPath = ""
		}
		if prefix == "/" {
			next.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(&baseURLResponseWriter{ResponseWriter: w, prefix: prefix}, r)
	})
}

type baseURLResponseWriter struct {
	http.ResponseWriter
	prefix string
}

func (w *baseURLResponseWriter) WriteHeader(status int) {
	if status >= http.StatusMultipleChoices && status < http.StatusBadRequest {
		location := w.Header().Get("Location")
		if strings.HasPrefix(location, "/") && !strings.HasPrefix(location, "//") &&
			location != w.prefix && !strings.HasPrefix(location, w.prefix+"/") {
			w.Header().Set("Location", w.prefix+location)
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *baseURLResponseWriter) Write(data []byte) (int, error) {
	return w.ResponseWriter.Write(data)
}

func (w *baseURLResponseWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *baseURLResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	return hijacker.Hijack()
}

func (w *baseURLResponseWriter) Push(target string, options *http.PushOptions) error {
	pusher, ok := w.ResponseWriter.(http.Pusher)
	if !ok {
		return http.ErrNotSupported
	}
	return pusher.Push(target, options)
}

func (w *baseURLResponseWriter) ReadFrom(reader io.Reader) (int64, error) {
	if from, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return from.ReadFrom(reader)
	}
	return io.Copy(w.ResponseWriter, reader)
}

func (w *baseURLResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
