package middleware

import (
	"bytes"
	"net/http"
	"time"
)

const adminLoginResponseFloor = 100 * time.Millisecond

type adminLoginResponseRecorder struct {
	destination http.ResponseWriter
	headers     http.Header
	status      int
	body        bytes.Buffer
}

func newAdminLoginResponseFloor(destination http.ResponseWriter) (http.ResponseWriter, func()) {
	started := time.Now()
	recorder := &adminLoginResponseRecorder{destination: destination, headers: make(http.Header)}
	return recorder, func() {
		if recorder.status == 0 {
			recorder.status = http.StatusOK
		}
		if recorder.status != http.StatusTooManyRequests {
			if remaining := adminLoginResponseFloor - time.Since(started); remaining > 0 {
				time.Sleep(remaining)
			}
		}
		for name, values := range recorder.headers {
			for _, value := range values {
				recorder.destination.Header().Add(name, value)
			}
		}
		recorder.destination.WriteHeader(recorder.status)
		_, _ = recorder.destination.Write(recorder.body.Bytes())
	}
}

func (w *adminLoginResponseRecorder) Header() http.Header {
	return w.headers
}

func (w *adminLoginResponseRecorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *adminLoginResponseRecorder) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(body)
}

func (w *adminLoginResponseRecorder) Unwrap() http.ResponseWriter {
	return w.destination
}
