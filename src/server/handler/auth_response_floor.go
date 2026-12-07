package handler

import (
	"bytes"
	"net/http"
	"time"
)

const authResponseFloor = 100 * time.Millisecond

type authResponseRecorder struct {
	destination http.ResponseWriter
	headers     http.Header
	status      int
	body        bytes.Buffer
}

func newAuthResponseRecorder(destination http.ResponseWriter) *authResponseRecorder {
	return &authResponseRecorder{
		destination: destination,
		headers:     make(http.Header),
	}
}

func NewAuthResponseFloor(destination http.ResponseWriter) (http.ResponseWriter, func()) {
	started := time.Now()
	recorder := newAuthResponseRecorder(destination)
	return recorder, func() {
		recorder.finish(started)
	}
}

func (w *authResponseRecorder) Header() http.Header {
	return w.headers
}

func (w *authResponseRecorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *authResponseRecorder) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(body)
}

func (w *authResponseRecorder) Unwrap() http.ResponseWriter {
	return w.destination
}

func (w *authResponseRecorder) finish(started time.Time) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.status != http.StatusTooManyRequests {
		if remaining := authResponseFloor - time.Since(started); remaining > 0 {
			time.Sleep(remaining)
		}
	}
	for name, values := range w.headers {
		for _, value := range values {
			w.destination.Header().Add(name, value)
		}
	}
	w.destination.WriteHeader(w.status)
	_, _ = w.destination.Write(w.body.Bytes())
}
