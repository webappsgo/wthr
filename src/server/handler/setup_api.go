package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/webappsgo/wthr/src/server/route"
)

type setupAPIResponseWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newSetupAPIResponseWriter() *setupAPIResponseWriter {
	return &setupAPIResponseWriter{header: make(http.Header)}
}

func (w *setupAPIResponseWriter) Header() http.Header { return w.header }

func (w *setupAPIResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *setupAPIResponseWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(data)
}

func (w *setupAPIResponseWriter) statusCode() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func setupAPIForm(r *http.Request, allowed ...string) (url.Values, error) {
	if !strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return nil, fmt.Errorf("content type must be application/json")
	}
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fields); err != nil {
		return nil, fmt.Errorf("invalid JSON request body")
	}
	if fields == nil {
		return nil, fmt.Errorf("JSON request body must be an object")
	}
	allowedFields := make(map[string]struct{}, len(allowed))
	for _, name := range allowed {
		allowedFields[name] = struct{}{}
	}
	values := make(url.Values, len(fields))
	for name, raw := range fields {
		if _, ok := allowedFields[name]; !ok {
			return nil, fmt.Errorf("unknown field %q", name)
		}
		var value interface{}
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, fmt.Errorf("invalid field %q", name)
		}
		if value == nil {
			return nil, fmt.Errorf("field %q cannot be null", name)
		}
		switch value.(type) {
		case string:
		case bool:
			if name != "two_factor" && name != "enable_ssl" && name != "enable_letsencrypt" {
				return nil, fmt.Errorf("field %q must be a string", name)
			}
		default:
			return nil, fmt.Errorf("field %q must be a string or boolean", name)
		}
		values.Set(name, fmt.Sprint(value))
	}
	return values, nil
}

// SetupAPIFormStep adapts a server-rendered setup step to its JSON API route.
func SetupAPIFormStep(target http.HandlerFunc, relativePath, nextPath string, allowed ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		values, err := setupAPIForm(r, allowed...)
		if err != nil {
			RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.validation_failed"))
			return
		}

		stepRequest := r.Clone(r.Context())
		stepRequest.URL = new(url.URL)
		*stepRequest.URL = *r.URL
		stepRequest.URL.Path = relativePath
		stepRequest.Body = io.NopCloser(strings.NewReader(values.Encode()))
		stepRequest.Header = r.Header.Clone()
		stepRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		stepRequest.Header.Set("Accept", "application/json")
		capture := newSetupAPIResponseWriter()
		target(capture, stepRequest)

		for name, headerValues := range capture.header {
			if strings.EqualFold(name, "Content-Length") || strings.EqualFold(name, "Content-Type") || strings.EqualFold(name, "Set-Cookie") {
				continue
			}
			for _, value := range headerValues {
				w.Header().Add(name, value)
			}
		}
		status := capture.statusCode()
		if status >= http.StatusBadRequest {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(status)
			_, _ = w.Write(capture.body.Bytes())
			return
		}
		if strings.Contains(relativePath, "/totp/") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(capture.body.Bytes())
			return
		}
		if strings.Contains(strings.ToLower(capture.header.Get("Content-Type")), "application/json") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(capture.body.Bytes())
			return
		}
		writeJSON(w, http.StatusOK, route.SetupStepResponse{OK: true, Data: route.SetupNextData{Next: nextPath}})
	}
}

// SetupAPIAccount creates the primary admin and withholds its token until the
// dedicated one-time token step.
func SetupAPIAccount(target http.HandlerFunc, nextPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
			RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.validation_failed"))
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 1<<20))
		if err != nil {
			RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.validation_failed"))
			return
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
			RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.validation_failed"))
			return
		}
		allowed := map[string]struct{}{
			"username": {}, "email": {}, "password": {}, "confirm_password": {},
		}
		for name := range fields {
			if _, ok := allowed[name]; !ok {
				RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.invalid_request"), map[string]interface{}{"field": name, "rule": "unknown"})
				return
			}
		}
		capture := newSetupAPIResponseWriter()
		request := r.Clone(r.Context())
		request.Header = r.Header.Clone()
		request.Header.Set("Accept", "application/json")
		request.Body = io.NopCloser(bytes.NewReader(body))
		target(capture, request)
		status := capture.statusCode()
		if status >= http.StatusBadRequest {
			for name, values := range capture.header {
				if strings.EqualFold(name, "Set-Cookie") {
					continue
				}
				for _, value := range values {
					w.Header().Add(name, value)
				}
			}
			w.WriteHeader(status)
			_, _ = w.Write(capture.body.Bytes())
			return
		}
		for name, values := range capture.header {
			if strings.EqualFold(name, "Set-Cookie") {
				continue
			}
			for _, value := range values {
				w.Header().Add(name, value)
			}
		}
		_ = nextPath
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(capture.body.Bytes())
	}
}

// SetupAPIToken returns the handler's one-time generated token disclosure.
func SetupAPIToken(target http.HandlerFunc, nextPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		capture := newSetupAPIResponseWriter()
		request := r.Clone(r.Context())
		request.Header = r.Header.Clone()
		request.Header.Set("Accept", "application/json")
		target(capture, request)
		if capture.statusCode() >= http.StatusBadRequest {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(capture.statusCode())
			_, _ = w.Write(capture.body.Bytes())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(capture.statusCode())
		_, _ = w.Write(capture.body.Bytes())
	}
}

// SetupAPIComplete completes setup and returns a JSON status response.
func SetupAPIComplete(target http.HandlerFunc, nextPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		capture := newSetupAPIResponseWriter()
		request := r.Clone(r.Context())
		request.Header = r.Header.Clone()
		request.Header.Set("Accept", "application/json")
		target(capture, request)
		if capture.statusCode() >= http.StatusBadRequest {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(capture.statusCode())
			_, _ = w.Write(capture.body.Bytes())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(capture.body.Bytes())
	}
}
