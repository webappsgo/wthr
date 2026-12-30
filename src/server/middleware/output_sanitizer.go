package middleware

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"

	"github.com/webappsgo/wthr/src/mode"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

var (
	outputPrivateIPv4 = regexp.MustCompile(`(?:10\.(?:\d{1,3}\.){2}\d{1,3}|172\.(?:1[6-9]|2[0-9]|3[01])\.(?:\d{1,3}\.)\d{1,3}|192\.168\.(?:\d{1,3}\.)\d{1,3}|127\.(?:\d{1,3}\.){2}\d{1,3}|169\.254\.(?:\d{1,3}\.)\d{1,3})`)
	outputURLPattern  = regexp.MustCompile(`https?://[^\s"<>]+`)
	outputPathPattern = regexp.MustCompile(`(?:[A-Za-z]:\\[^\s"<>]+|/(?:bin|boot|config|data|dev|etc|home|lib|media|mnt|opt|proc|root|run|sbin|srv|sys|tmp|usr|var|private|Users|logs)/[^\s"<>]+)`)
)

// PublicOutputSanitizer redacts unsafe values in JSON responses after handlers
// have serialized them and before the compression middleware sends them.
func PublicOutputSanitizer() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capture := &sanitizingResponseWriter{destination: w}
			shape := &serverroute.ResponseShapeCapture{}
			next.ServeHTTP(capture, r.WithContext(serverroute.WithResponseShapeCapture(r.Context(), shape)))
			if shape.Set {
				capture.route = &shape.Route
			}
			capture.finish()
		})
	}
}

type sanitizingResponseWriter struct {
	destination http.ResponseWriter
	body        bytes.Buffer
	status      int
	decided     bool
	jsonBody    bool
	route       *serverroute.Route
}

func (w *sanitizingResponseWriter) Header() http.Header { return w.destination.Header() }

func (w *sanitizingResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *sanitizingResponseWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if !w.decided {
		contentType := strings.ToLower(w.Header().Get("Content-Type"))
		w.jsonBody = strings.Contains(contentType, "application/json") || strings.Contains(contentType, "+json")
		if contentType == "" {
			trimmed := bytes.TrimSpace(body)
			w.jsonBody = len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid(trimmed)
			if w.jsonBody {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
			}
		}
		w.decided = true
		if !w.jsonBody {
			w.commit()
		}
	}
	if w.jsonBody {
		return w.body.Write(body)
	}
	return w.destination.Write(body)
}

func (w *sanitizingResponseWriter) Flush() {
	if !w.decided {
		contentType := strings.ToLower(w.Header().Get("Content-Type"))
		w.jsonBody = strings.Contains(contentType, "application/json") || strings.Contains(contentType, "+json")
		w.decided = w.jsonBody
	}
	if w.decided && w.jsonBody {
		return
	}
	w.commit()
	if flusher, ok := w.destination.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *sanitizingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.destination.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	return hijacker.Hijack()
}

func (w *sanitizingResponseWriter) Push(target string, options *http.PushOptions) error {
	pusher, ok := w.destination.(http.Pusher)
	if !ok {
		return http.ErrNotSupported
	}
	return pusher.Push(target, options)
}

func (w *sanitizingResponseWriter) Unwrap() http.ResponseWriter { return w.destination }

func (w *sanitizingResponseWriter) commit() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.destination.WriteHeader(w.status)
}

func (w *sanitizingResponseWriter) finish() {
	if !w.decided {
		w.commit()
		return
	}
	if !w.jsonBody {
		return
	}
	body, err := sanitizePublicJSON(w.body.Bytes(), mode.IsDebugEnabled(), w.route)
	if err != nil {
		w.Header().Del("Content-Length")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.status = http.StatusInternalServerError
		w.commit()
		_, _ = w.destination.Write([]byte("{\"ok\":false,\"error\":\"SERVER_ERROR\",\"message\":\"Internal server error\"}\n"))
		return
	}
	w.Header().Del("Content-Length")
	w.commit()
	_, _ = w.destination.Write(body)
}

func sanitizePublicJSON(input []byte, debug bool, routes ...*serverroute.Route) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, io.ErrUnexpectedEOF
	}
	var route *serverroute.Route
	if len(routes) > 0 {
		route = routes[0]
	}
	value = allowListPublicResponse(value, route, debug)
	value = sanitizePublicValue(value, "", debug, routeHasSAMLRedirectResponse(route))
	output, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(output, '\n'), nil
}

func allowListPublicResponse(value any, route *serverroute.Route, debug bool) any {
	object, ok := value.(map[string]any)
	if !ok {
		if route != nil && route.Response != nil {
			return allowListByType(value, reflect.TypeOf(route.Response))
		}
		return nil
	}
	if isErrorEnvelope(object) {
		allowed := map[string]any{"ok": object["ok"], "error": object["error"], "message": object["message"]}
		if details, exists := object["details"]; exists {
			var detailsType reflect.Type
			if route != nil && route.ErrorResponse != nil {
				detailsType = jsonFieldType(reflect.TypeOf(route.ErrorResponse), "details")
			}
			if detailsType != nil {
				allowed["details"] = allowListByType(details, detailsType)
			} else {
				allowed["details"] = allowListCanonicalDetails(details)
			}
		}
		if debug {
			if debugValue, exists := object["_debug"]; exists {
				allowed["_debug"] = debugValue
			}
		}
		return allowed
	}
	if route == nil || route.Response == nil {
		if isErrorEnvelope(object) {
			return allowListPublicResponse(object, nil, debug)
		}
		return map[string]any{}
	}
	responseType := reflect.TypeOf(route.Response)
	if _, enveloped := object["data"]; enveloped {
		if jsonFieldType(responseType, "data") != nil {
			return allowListByType(object, responseType)
		}
		allowed := map[string]any{}
		for _, key := range []string{"ok", "message", "pagination"} {
			if item, exists := object[key]; exists {
				allowed[key] = item
			}
		}
		allowed["data"] = allowListByType(object["data"], responseType)
		return allowed
	}
	return allowListByType(object, responseType)
}

func isErrorEnvelope(object map[string]any) bool {
	_, hasError := object["error"]
	ok, hasOK := object["ok"]
	return hasError && hasOK && ok == false
}

func allowListCanonicalDetails(value any) any {
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	clean := make(map[string]any, 4)
	for _, key := range []string{"field", "rule", "input", "reason", "security_url"} {
		if item, exists := object[key]; exists {
			clean[key] = item
		}
	}
	return clean
}

func allowListByType(value any, schema reflect.Type) any {
	if schema == nil || value == nil {
		return value
	}
	for schema.Kind() == reflect.Pointer {
		schema = schema.Elem()
	}
	switch schema.Kind() {
	case reflect.Struct:
		object, ok := value.(map[string]any)
		if !ok {
			return value
		}
		clean := make(map[string]any)
		for key, item := range object {
			fieldType := jsonFieldType(schema, key)
			if fieldType != nil {
				clean[key] = allowListByType(item, fieldType)
			}
		}
		return clean
	case reflect.Slice, reflect.Array:
		items, ok := value.([]any)
		if !ok {
			return value
		}
		clean := make([]any, len(items))
		for index, item := range items {
			clean[index] = allowListByType(item, schema.Elem())
		}
		return clean
	case reflect.Map:
		object, ok := value.(map[string]any)
		if !ok {
			return value
		}
		clean := make(map[string]any, len(object))
		for key, item := range object {
			clean[key] = allowListByType(item, schema.Elem())
		}
		return clean
	default:
		return value
	}
}

func jsonFieldType(schema reflect.Type, jsonName string) reflect.Type {
	if schema == nil {
		return nil
	}
	for schema.Kind() == reflect.Pointer {
		schema = schema.Elem()
	}
	if schema.Kind() != reflect.Struct {
		return nil
	}
	for index := 0; index < schema.NumField(); index++ {
		field := schema.Field(index)
		if field.PkgPath != "" {
			continue
		}
		name := strings.Split(field.Tag.Get("json"), ",")[0]
		if name == "" {
			name = field.Name
		}
		if name == jsonName && name != "-" {
			return field.Type
		}
	}
	return nil
}

func routeHasSAMLRedirectResponse(route *serverroute.Route) bool {
	if route == nil {
		return false
	}
	switch route.Response.(type) {
	case serverroute.SAMLAPILoginResponse, *serverroute.SAMLAPILoginResponse,
		serverroute.SAMLAPILogoutResponse, *serverroute.SAMLAPILogoutResponse:
		return true
	default:
		return false
	}
}

func sanitizePublicValue(value any, field string, debug, preserveSAMLRedirect bool) any {
	switch typed := value.(type) {
	case map[string]any:
		clean := make(map[string]any, len(typed))
		for key, item := range typed {
			lower := strings.ToLower(key)
			if !debug && (strings.HasPrefix(lower, "_debug") || lower == "_internal_id" || lower == "internal_id") {
				continue
			}
			clean[key] = sanitizePublicValue(item, lower, debug, preserveSAMLRedirect)
		}
		return clean
	case []any:
		clean := make([]any, len(typed))
		for index, item := range typed {
			clean[index] = sanitizePublicValue(item, field, debug, preserveSAMLRedirect)
		}
		return clean
	case string:
		if preserveSAMLRedirect && field == "redirect_url" {
			return typed
		}
		return sanitizePublicString(typed, field)
	default:
		return value
	}
}

func sanitizePublicString(value, field string) string {
	value = outputURLPattern.ReplaceAllStringFunc(value, sanitizePublicURL)
	if strings.Contains(field, "url") || strings.Contains(field, "uri") || strings.Contains(field, "path") {
		value = sanitizePublicURL(value)
	}
	value = outputPrivateIPv4.ReplaceAllString(value, "[redacted]")
	value = outputPathPattern.ReplaceAllString(value, "[redacted]")
	limit := 200
	if strings.Contains(field, "url") || strings.Contains(field, "uri") {
		limit = 256
	} else if strings.Contains(field, "stack") {
		limit = 2 * 1024
	}
	characters := []rune(value)
	if len(characters) > limit {
		value = string(characters[:limit])
	}
	return value
}

func sanitizePublicURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	query := parsed.Query()
	for key := range query {
		switch strings.ToLower(key) {
		case "token", "session", "code", "key", "password", "secret", "auth", "pwd", "api_key", "apikey", "access_token", "refresh_token":
			query.Del(key)
		}
	}
	parsed.RawQuery = query.Encode()
	parsed.ForceQuery = false
	return parsed.String()
}

var _ http.Flusher = (*sanitizingResponseWriter)(nil)
var _ http.Hijacker = (*sanitizingResponseWriter)(nil)
var _ http.Pusher = (*sanitizingResponseWriter)(nil)
var _ interface{ Unwrap() http.ResponseWriter } = (*sanitizingResponseWriter)(nil)
