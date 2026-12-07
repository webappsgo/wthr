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
)

type publicRoute struct {
	path       string
	queryNames map[string]string
}

var publicRoutes = map[string]publicRoute{
	"autodiscover":           {path: "/api/autodiscover"},
	"health":                 {path: "/api/healthz"},
	"swagger":                {path: "/api/swagger"},
	"api":                    {path: "/api/{apiVersion}/"},
	"blocklist":              {path: "/api/{apiVersion}/blocklist"},
	"docs":                   {path: "/api/{apiVersion}/docs"},
	"earthquakes":            {path: "/api/{apiVersion}/earthquakes", queryNames: map[string]string{"feed": "feed"}},
	"earthquakesId":          {path: "/api/{apiVersion}/earthquakes/{id}"},
	"forecasts":              {path: "/api/{apiVersion}/forecasts", queryNames: map[string]string{"location": "location", "lat": "lat", "lon": "lon", "days": "days", "units": "units"}},
	"forecastsLocation":      {path: "/api/{apiVersion}/forecasts/{location}", queryNames: map[string]string{"days": "days", "units": "units"}},
	"history":                {path: "/api/{apiVersion}/history", queryNames: map[string]string{"location": "location", "lat": "lat", "lon": "lon", "date": "date", "years": "years"}},
	"ip":                     {path: "/api/{apiVersion}/ip"},
	"locationsLookupCoords":  {path: "/api/{apiVersion}/locations/lookup/coords", queryNames: map[string]string{"lat": "lat", "lon": "lon"}},
	"locationsLookupZipCode": {path: "/api/{apiVersion}/locations/lookup/zip/{code}"},
	"locationsSearch":        {path: "/api/{apiVersion}/locations/search", queryNames: map[string]string{"q": "q"}},
	"moon":                   {path: "/api/{apiVersion}/moon", queryNames: map[string]string{"location": "location", "lat": "lat", "lon": "lon"}},
	"moonCalendar":           {path: "/api/{apiVersion}/moon/calendar", queryNames: map[string]string{"location": "location", "lat": "lat", "lon": "lon", "year": "year", "month": "month"}},
	"publicUsersUsername":    {path: "/api/{apiVersion}/public/users/{username}"},
	"serverAbout":            {path: "/api/{apiVersion}/server/about"},
	"serverContact":          {path: "/api/{apiVersion}/server/contact"},
	"serverDpo":              {path: "/api/{apiVersion}/server/dpo"},
	"serverHealthz":          {path: "/api/{apiVersion}/server/healthz"},
	"serverHelp":             {path: "/api/{apiVersion}/server/help"},
	"serverHelpMcp":          {path: "/api/{apiVersion}/server/help/mcp"},
	"serverPrivacy":          {path: "/api/{apiVersion}/server/privacy"},
	"serverSecurity":         {path: "/api/{apiVersion}/server/security"},
	"serverSecurityPolicy":   {path: "/api/{apiVersion}/server/security/policy"},
	"serverSecurityThanks":   {path: "/api/{apiVersion}/server/security/thanks"},
	"serverSwagger":          {path: "/api/{apiVersion}/server/swagger"},
	"serverTerms":            {path: "/api/{apiVersion}/server/terms"},
	"severeWeather":          {path: "/api/{apiVersion}/severe-weather", queryNames: map[string]string{"location": "location"}},
	"severeWeatherId":        {path: "/api/{apiVersion}/severe-weather/{id}"},
	"sun":                    {path: "/api/{apiVersion}/sun", queryNames: map[string]string{"location": "location", "lat": "lat", "lon": "lon", "date": "date"}},
	"weather":                {path: "/api/{apiVersion}/weather", queryNames: map[string]string{"location": "location", "lat": "lat", "lon": "lon", "cityId": "city_id", "nearest": "nearest", "units": "units"}},
	"weatherAlerts":          {path: "/api/{apiVersion}/weather/alerts", queryNames: map[string]string{"location": "location"}},
	"weatherForecast":        {path: "/api/{apiVersion}/weather/forecast", queryNames: map[string]string{"location": "location", "lat": "lat", "lon": "lon", "days": "days", "units": "units"}},
	"weatherHistory":         {path: "/api/{apiVersion}/weather/history", queryNames: map[string]string{"location": "location", "lat": "lat", "lon": "lon", "date": "date", "years": "years"}},
	"weatherLocations":       {path: "/api/{apiVersion}/weather/locations"},
	"weatherMoon":            {path: "/api/{apiVersion}/weather/moon", queryNames: map[string]string{"location": "location", "lat": "lat", "lon": "lon"}},
	"weatherLocation":        {path: "/api/{apiVersion}/weather/{location}", queryNames: map[string]string{"units": "units"}},
}

func (r *Resolver) dispatchPublicAPI(ctx context.Context, field string, args map[string]interface{}, destination interface{}) error {
	if r.PublicAPIRouter == nil {
		return fmt.Errorf("public API router is unavailable")
	}
	route, ok := publicRoutes[field]
	if !ok {
		return fmt.Errorf("public API route %q is not registered for GraphQL", field)
	}
	apiVersion, _ := args["apiVersion"].(string)
	path := route.path
	escapedPath := route.path
	if apiVersion != "" {
		path = strings.ReplaceAll(path, "{apiVersion}", apiVersion)
		escapedPath = strings.ReplaceAll(escapedPath, "{apiVersion}", url.PathEscape(apiVersion))
	}
	for _, key := range []string{"id", "code", "username", "location"} {
		if value, ok := args[key]; ok && value != nil {
			if strings.Contains(path, "{"+key+"}") {
				parameter := fmt.Sprint(dereferencePublicArgument(value))
				path = strings.ReplaceAll(path, "{"+key+"}", parameter)
				escapedPath = strings.ReplaceAll(escapedPath, "{"+key+"}", url.PathEscape(parameter))
			}
		}
	}
	query := url.Values{}
	for argName, paramName := range route.queryNames {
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
