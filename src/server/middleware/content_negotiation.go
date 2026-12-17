package middleware

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	serverroute "github.com/webappsgo/wthr/src/server/route"
)

// contentNegotiationWriter buffers JSON so API responses can be serialized in
// the route's declared text format after the handler returns.
type contentNegotiationWriter struct {
	http.ResponseWriter
	status      int
	buf         bytes.Buffer
	intercepted bool
	wroteHeader bool
	committed   bool
	route       *serverroute.Route
	bypass      bool
}

func (c *contentNegotiationWriter) SetRouteMetadata(route serverroute.Route) {
	c.route = &route
	c.bypass = route.Internal || route.Kind == serverroute.KindInternal
}

func (c *contentNegotiationWriter) WriteHeader(status int) {
	if c.bypass {
		if c.wroteHeader {
			return
		}
		c.wroteHeader = true
		c.status = status
		c.committed = true
		c.ResponseWriter.WriteHeader(status)
		return
	}
	if c.committed {
		c.ResponseWriter.WriteHeader(status)
		return
	}
	if c.wroteHeader {
		return
	}
	c.wroteHeader = true
	c.status = status
}

func (c *contentNegotiationWriter) Write(b []byte) (int, error) {
	if c.bypass {
		if !c.wroteHeader {
			c.WriteHeader(http.StatusOK)
		}
		return c.ResponseWriter.Write(b)
	}
	if c.committed {
		return c.ResponseWriter.Write(b)
	}
	if !c.wroteHeader {
		c.WriteHeader(http.StatusOK)
	}
	if contentType := strings.ToLower(c.ResponseWriter.Header().Get("Content-Type")); contentType != "" && !strings.Contains(contentType, "application/json") && !strings.Contains(contentType, "+json") {
		c.committed = true
		c.ResponseWriter.WriteHeader(c.status)
		return c.ResponseWriter.Write(b)
	}
	// Every JSON status is negotiated, including canonical API errors.
	c.intercepted = true
	return c.buf.Write(b)
}

// Flush lets streaming handlers opt out of buffering. Once flushed the body has
// begun reaching the client, so the Content-Type can no longer be rewritten.
func (c *contentNegotiationWriter) Flush() {
	if !c.wroteHeader {
		c.WriteHeader(http.StatusOK)
	}
	if c.committed || c.bypass {
		return
	}
	c.committed = true
	c.ResponseWriter.WriteHeader(c.status)
	_, _ = c.ResponseWriter.Write(c.buf.Bytes())
	c.buf.Reset()
	if flusher, ok := c.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap exposes the underlying writer so http.ResponseController (and the
// optional interfaces it looks for) still works through this wrapper.
func (c *contentNegotiationWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// commit writes the buffered response out, converting a JSON body to
// text/plain when the client asked for it.
func (c *contentNegotiationWriter) commit() {
	if c.committed || c.bypass {
		return
	}
	c.committed = true
	if !c.intercepted {
		if !c.wroteHeader {
			c.status = http.StatusOK
		}
		c.ResponseWriter.WriteHeader(c.status)
		_, _ = c.ResponseWriter.Write(c.buf.Bytes())
		return
	}

	ct := c.ResponseWriter.Header().Get("Content-Type")
	// Only JSON is convertible; anything else (HTML, already-plain text, empty)
	// passes through untouched.
	if !strings.Contains(ct, "application/json") {
		c.ResponseWriter.WriteHeader(c.status)
		_, _ = c.ResponseWriter.Write(c.buf.Bytes())
		return
	}

	text, err := negotiatedJSONText(c.buf.Bytes(), c.status, c.route)
	if err != nil {
		// Not decodable after all - emit the original bytes verbatim.
		c.ResponseWriter.WriteHeader(c.status)
		_, _ = c.ResponseWriter.Write(c.buf.Bytes())
		return
	}
	c.ResponseWriter.Header().Set("Content-Type", "text/plain; charset=utf-8")
	c.ResponseWriter.WriteHeader(c.status)
	_, _ = c.ResponseWriter.Write([]byte(text))
}

type negotiatedTextNode struct {
	kind   byte
	keys   []string
	fields map[string]*negotiatedTextNode
	items  []*negotiatedTextNode
	scalar string
}

func decodeNegotiatedText(decoder *json.Decoder) (*negotiatedTextNode, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := token.(json.Delim)
	if !isDelim {
		return &negotiatedTextNode{kind: 's', scalar: negotiatedScalar(token)}, nil
	}
	if delim == '{' {
		node := &negotiatedTextNode{kind: 'o', fields: make(map[string]*negotiatedTextNode)}
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			key := keyToken.(string)
			child, err := decodeNegotiatedText(decoder)
			if err != nil {
				return nil, err
			}
			node.keys = append(node.keys, key)
			node.fields[key] = child
		}
		_, err := decoder.Token()
		return node, err
	}
	node := &negotiatedTextNode{kind: 'l'}
	for decoder.More() {
		child, err := decodeNegotiatedText(decoder)
		if err != nil {
			return nil, err
		}
		node.items = append(node.items, child)
	}
	_, err = decoder.Token()
	return node, err
}

func negotiatedScalar(token json.Token) string {
	if token == nil {
		return ""
	}
	return fmt.Sprint(token)
}

func negotiatedJSONText(body []byte, status int, route *serverroute.Route) (string, error) {
	sanitized, err := sanitizePublicJSON(body, false, route)
	if err != nil {
		return "", err
	}
	decoder := json.NewDecoder(bytes.NewReader(sanitized))
	decoder.UseNumber()
	node, err := decodeNegotiatedText(decoder)
	if err != nil {
		return "", err
	}
	if status >= http.StatusBadRequest && node.kind == 'o' {
		code, message := "INTERNAL_ERROR", "Request failed"
		if value := node.fields["error"]; value != nil && value.kind == 's' {
			code = value.scalar
		}
		if value := node.fields["message"]; value != nil && value.kind == 's' {
			message = value.scalar
		}
		return "ERROR: " + code + ": " + message + "\n", nil
	}
	if node.kind == 'o' && node.fields["ok"] != nil && node.fields["ok"].scalar == "true" && node.fields["data"] != nil {
		node = node.fields["data"]
	}
	if route != nil {
		reorderNegotiatedText(node, reflect.TypeOf(route.Response))
		if route.Primary != "" && node.kind == 'o' {
			if value := node.fields[route.Primary]; value != nil && value.kind == 's' {
				return value.scalar + "\n", nil
			}
		}
	}
	message := "Retrieved successfully"
	if route != nil && route.Message != "" {
		message = route.Message
	}
	if node.kind == 's' {
		if node.scalar == "" {
			return "OK: " + message + "\n", nil
		}
		return node.scalar + "\n", nil
	}
	if node.kind == 'l' {
		lines := []string{fmt.Sprintf("OK: %d items found", len(node.items))}
		allScalar := true
		for _, item := range node.items {
			if item.kind != 's' {
				allScalar = false
				break
			}
		}
		for index, item := range node.items {
			if allScalar {
				lines = append(lines, item.scalar)
			} else {
				if index > 0 {
					lines = append(lines, "")
				}
				flattenNegotiatedText(&lines, "", item)
			}
		}
		return strings.Join(lines, "\n") + "\n", nil
	}
	if node.kind == 'o' {
		if value := node.fields["message"]; value != nil && value.kind == 's' && value.scalar != "" {
			message = value.scalar
		}
		lines := []string{"OK: " + message}
		for _, key := range node.keys {
			if key != "message" {
				flattenNegotiatedText(&lines, key, node.fields[key])
			}
		}
		return strings.Join(lines, "\n") + "\n", nil
	}
	return "OK: " + message + "\n", nil
}

func flattenNegotiatedText(lines *[]string, prefix string, node *negotiatedTextNode) {
	switch node.kind {
	case 'o':
		for _, key := range node.keys {
			name := key
			if prefix != "" {
				name = prefix + "." + key
			}
			flattenNegotiatedText(lines, name, node.fields[key])
		}
	case 'l':
		parts := make([]string, len(node.items))
		for i, item := range node.items {
			if item.kind != 's' {
				for index, child := range node.items {
					flattenNegotiatedText(lines, prefix+"."+strconv.Itoa(index), child)
				}
				return
			}
			parts[i] = item.scalar
		}
		*lines = append(*lines, prefix+": "+strings.Join(parts, ", "))
	default:
		*lines = append(*lines, prefix+": "+node.scalar)
	}
}

func reorderNegotiatedText(node *negotiatedTextNode, modelType reflect.Type) {
	for modelType != nil && (modelType.Kind() == reflect.Pointer || modelType.Kind() == reflect.Interface) {
		modelType = modelType.Elem()
	}
	if node == nil || modelType == nil {
		return
	}
	switch modelType.Kind() {
	case reflect.Struct:
		ordered := make([]string, 0, len(node.keys))
		seen := make(map[string]bool, len(node.keys))
		for i := 0; i < modelType.NumField(); i++ {
			field := modelType.Field(i)
			if !field.IsExported() {
				continue
			}
			name := strings.Split(field.Tag.Get("json"), ",")[0]
			if name == "-" {
				continue
			}
			if name == "" {
				name = field.Name
			}
			if _, exists := node.fields[name]; exists && !seen[name] {
				ordered = append(ordered, name)
				seen[name] = true
				reorderNegotiatedText(node.fields[name], field.Type)
			}
		}
		for _, key := range node.keys {
			if !seen[key] {
				ordered = append(ordered, key)
			}
		}
		node.keys = ordered
	case reflect.Slice, reflect.Array:
		for _, item := range node.items {
			reorderNegotiatedText(item, modelType.Elem())
		}
	case reflect.Map:
		for _, item := range node.fields {
			reorderNegotiatedText(item, modelType.Elem())
		}
	}
}

// wantsPlainText reports whether the client requested plain text, via either
// the Accept header or a .txt extension on the path.
func wantsPlainText(r *http.Request) bool {
	if strings.HasSuffix(r.URL.Path, ".txt") {
		return true
	}
	accept := r.Header.Get("Accept")
	if acceptsMediaType(accept, "application/json") {
		return false
	}
	return acceptsMediaType(accept, "text/plain")
}

func acceptsMediaType(accept, mediaType string) bool {
	for _, part := range strings.Split(accept, ",") {
		matchedType, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil || !strings.EqualFold(matchedType, mediaType) {
			continue
		}
		if quality, ok := params["q"]; ok {
			value, err := strconv.ParseFloat(quality, 64)
			if err != nil || value <= 0 || value > 1 {
				continue
			}
		}
		return true
	}
	return false
}

// ContentNegotiation serializes API JSON responses as text when requested.
//
// AI.md requirements requires /api/** to honor "Accept: text/plain" and a .txt
// extension, but the handlers behind it (and their shared writeJSON helper)
// have no access to the request, so they always emit application/json. Rather
// than thread the request through all ~330 call sites, this middleware
// buffers JSON responses and applies the route's text serializer to successes
// and errors.
//
// It only acts on /api/ paths: frontend routes keep their own negotiation
// (AI.md's response table pins /server/{admin_path}/* to HTML).
func ContentNegotiation(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || !wantsPlainText(r) {
			next.ServeHTTP(w, r)
			return
		}

		cw := &contentNegotiationWriter{ResponseWriter: w}
		defer cw.commit()
		next.ServeHTTP(cw, r)
	})
}
