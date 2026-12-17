package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"

	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func (r *Resolver) dispatchPublicAPI(ctx context.Context, field string, args map[string]interface{}, destination interface{}) error {
	if r.PublicAPIRouter == nil {
		return fmt.Errorf("public API router is unavailable")
	}
	route, ok := publicRouteForGraphQLField(field)
	if !ok {
		return fmt.Errorf("public API route %q is not registered for GraphQL", field)
	}
	path, escapedPath, err := graphQLRoutePath(route.Path, args)
	if err != nil {
		return err
	}
	query := url.Values{}
	for _, parameter := range route.QueryParameters {
		argName := lowerCamelPublicKey(parameter.Name)
		paramName := parameter.Name
		if value, ok := args[argName]; ok && value != nil {
			value = dereferencePublicArgument(value)
			if value != nil {
				query.Set(paramName, fmt.Sprint(value))
			}
		}
	}
	requestURL := &url.URL{Path: path, RawQuery: query.Encode()}
	if escapedPath != path {
		requestURL.RawPath = escapedPath
	}
	request := &http.Request{Method: http.MethodGet, URL: requestURL, Header: make(http.Header)}
	if original, ok := ctx.Value(requestContextKey{}).(*http.Request); ok && original != nil {
		request = original.Clone(ctx)
		request.Method = http.MethodGet
		request.URL = requestURL
		request.RequestURI = request.URL.RequestURI()
		request.Body = http.NoBody
		request.Header.Del("Content-Length")
		request.Header.Del("Transfer-Encoding")
		request.Header.Del("Content-Type")
	} else {
		request = request.WithContext(ctx)
	}
	request.Header.Set("Accept", "application/json")
	response := newPublicResponseWriter()
	r.PublicAPIRouter.ServeHTTP(response, request)
	if response.status < http.StatusOK || response.status >= http.StatusMultipleChoices {
		return publicAPIError(response.status, response.body.Bytes())
	}
	var envelope map[string]json.RawMessage
	_ = json.Unmarshal(response.body.Bytes(), &envelope)
	data, ok := envelope["data"]
	if !ok {
		data = response.body.Bytes()
	} else {
		for depth := 0; depth < 3; depth++ {
			var nested map[string]json.RawMessage
			if json.Unmarshal(data, &nested) != nil || len(nested["ok"]) == 0 || len(nested["data"]) == 0 {
				break
			}
			data = nested["data"]
		}
	}
	if field == "health" || field == "serverHealthz" {
		data = normalizePublicHealth(data)
	}
	if field != "swagger" && field != "serverSwagger" {
		data = normalizePublicFieldNames(data)
	}
	if err := json.Unmarshal(data, destination); err != nil {
		return fmt.Errorf("decode public API %s data: %w", field, err)
	}
	return nil
}

func publicRouteForGraphQLField(field string) (serverroute.Route, bool) {
	catalog := serverroute.Catalog()
	baseNames := make(map[string]string)
	counts := make(map[string]int)
	for _, definition := range catalog {
		route := definition.Route
		if !isGraphQLPublicRoute(route) {
			continue
		}
		name := operationIDGraphQLField(route.OperationID)
		if route.Path == "/api/{api_version}/server/healthz" {
			name = "health"
		}
		baseNames[route.OperationID] = name
		counts[name]++
	}
	for _, definition := range catalog {
		route := definition.Route
		if !isGraphQLPublicRoute(route) {
			continue
		}
		name := baseNames[route.OperationID]
		if name != "health" && counts[name] > 1 {
			name = strings.ToLower(route.OperationID[:1]) + route.OperationID[1:]
		}
		if name == field {
			return route, true
		}
	}
	return serverroute.Route{}, false
}

func isGraphQLPublicRoute(route serverroute.Route) bool {
	if route.Kind != serverroute.KindAPI || route.Method != http.MethodGet || route.Auth != "none" || !route.Listed {
		return false
	}
	if route.Path == "/api/healthz" || route.Path == "/api/{api_version}/server/healthz.txt" {
		return false
	}
	return !strings.HasSuffix(route.Path, "/server/graphql") && !strings.HasSuffix(route.Path, "/server/mcp")
}

func operationIDGraphQLField(operationID string) string {
	for _, prefix := range []string{"get", "list", "read", "fetch"} {
		if strings.HasPrefix(operationID, prefix) && len(operationID) > len(prefix) {
			return strings.ToLower(operationID[len(prefix):len(prefix)+1]) + operationID[len(prefix)+1:]
		}
	}
	return operationID
}

func graphQLRoutePath(routePath string, args map[string]interface{}) (string, string, error) {
	path := routePath
	escapedPath := routePath
	for {
		start := strings.IndexByte(path, '{')
		if start < 0 {
			break
		}
		end := strings.IndexByte(path[start:], '}')
		if end < 0 {
			return "", "", fmt.Errorf("invalid route template %q", routePath)
		}
		end += start
		placeholder := path[start+1 : end]
		argumentName := lowerCamelPublicKey(placeholder)
		value, exists := args[argumentName]
		if !exists || value == nil {
			return "", "", fmt.Errorf("GraphQL route argument %q is missing", argumentName)
		}
		parameter := fmt.Sprint(dereferencePublicArgument(value))
		path = strings.Replace(path, "{"+placeholder+"}", parameter, 1)
		escapedPath = strings.Replace(escapedPath, "{"+placeholder+"}", url.PathEscape(parameter), 1)
	}
	return path, escapedPath, nil
}

func dereferencePublicArgument(value interface{}) interface{} {
	if value == nil {
		return nil
	}
	ref := reflect.ValueOf(value)
	if ref.Kind() == reflect.Pointer {
		if ref.IsNil() {
			return nil
		}
		return ref.Elem().Interface()
	}
	return value
}

func normalizePublicFieldNames(data []byte) []byte {
	var value interface{}
	if json.Unmarshal(data, &value) != nil {
		return data
	}
	value = lowerCamelPublicJSON(value)
	encoded, err := json.Marshal(value)
	if err != nil {
		return data
	}
	return encoded
}

func lowerCamelPublicJSON(value interface{}) interface{} {
	switch value := value.(type) {
	case map[string]interface{}:
		result := make(map[string]interface{}, len(value))
		for key, item := range value {
			result[lowerCamelPublicKey(key)] = lowerCamelPublicJSON(item)
		}
		return result
	case []interface{}:
		for index, item := range value {
			value[index] = lowerCamelPublicJSON(item)
		}
		return value
	default:
		return value
	}
}

func lowerCamelPublicKey(key string) string {
	if strings.ContainsAny(key, "/ ") || (!strings.Contains(key, "_") && !strings.Contains(key, "-")) {
		return key
	}
	key = strings.ReplaceAll(key, "-", "_")
	parts := strings.Split(key, "_")
	for index := 1; index < len(parts); index++ {
		if parts[index] != "" {
			parts[index] = strings.ToUpper(parts[index][:1]) + parts[index][1:]
		}
	}
	return strings.Join(parts, "")
}

func normalizePublicHealth(data []byte) []byte {
	var health map[string]interface{}
	if json.Unmarshal(data, &health) != nil {
		return data
	}
	if checks, ok := health["checks"].(map[string]interface{}); ok {
		entries := make([]map[string]interface{}, 0, len(checks))
		checkNames := make([]string, 0, len(checks))
		for name := range checks {
			checkNames = append(checkNames, name)
		}
		sort.Strings(checkNames)
		for _, name := range checkNames {
			value := checks[name]
			entry := map[string]interface{}{"name": name}
			if details, ok := value.(map[string]interface{}); ok {
				for key, detail := range details {
					entry[key] = detail
				}
			} else {
				entry["status"] = value
			}
			entries = append(entries, entry)
		}
		health["checks"] = entries
	}
	if stats, ok := health["stats"].(map[string]interface{}); ok {
		entries := make([]map[string]interface{}, 0, len(stats))
		statNames := make([]string, 0, len(stats))
		for name := range stats {
			statNames = append(statNames, name)
		}
		sort.Strings(statNames)
		for _, name := range statNames {
			value := stats[name]
			if number, ok := value.(float64); ok {
				entries = append(entries, map[string]interface{}{"name": name, "value": number})
			}
		}
		health["stats"] = entries
	}
	encoded, err := json.Marshal(health)
	if err != nil {
		return data
	}
	return encoded
}

type publicResponseWriter struct {
	header      http.Header
	status      int
	wroteHeader bool
	body        bytes.Buffer
}

func newPublicResponseWriter() *publicResponseWriter {
	return &publicResponseWriter{header: make(http.Header), status: http.StatusOK}
}

func (w *publicResponseWriter) Header() http.Header { return w.header }
func (w *publicResponseWriter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.status = status
		w.wroteHeader = true
	}
}
func (w *publicResponseWriter) Write(data []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.body.Write(data)
}

func publicAPIError(status int, body []byte) error {
	var response struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return fmt.Errorf("public API request failed with HTTP %d", status)
	}
	if response.Message == "" {
		response.Message = http.StatusText(status)
	}
	if response.Error == "" {
		switch status {
		case http.StatusBadRequest:
			response.Error = "INVALID_INPUT"
		case http.StatusUnauthorized:
			response.Error = "UNAUTHORIZED"
		case http.StatusForbidden:
			response.Error = "FORBIDDEN"
		case http.StatusNotFound:
			response.Error = "NOT_FOUND"
		case http.StatusTooManyRequests:
			response.Error = "RATE_LIMITED"
		default:
			if status >= http.StatusInternalServerError {
				response.Error = "INTERNAL_ERROR"
			} else {
				response.Error = "REQUEST_FAILED"
			}
		}
	}
	return &RESTFailure{Code: response.Error, Status: status, Err: fmt.Errorf("%s", response.Message)}
}

type requestContextKey struct{}

func withOriginalHTTPRequest(ctx context.Context, request *http.Request) context.Context {
	return context.WithValue(ctx, requestContextKey{}, request)
}
