package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/mode"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func TestPublicOutputSanitizerRedactsURLsAddressesPathsAndDebugFields(t *testing.T) {
	previous := mode.IsDebugEnabled()
	mode.SetDebugEnabled(false)
	t.Cleanup(func() { mode.SetDebugEnabled(previous) })

	handler := PublicOutputSanitizer()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"ok":false,"error":"UNAUTHORIZED","message":"failed https://example.test/login?token=secret&next=%2Fhome","public_url":"https://status.example.test/server/healthz","mode":"production","details":{"address":"192.168.1.10","path":"/var/lib/wthr/secrets.yml"},"_debug":{"path":"/root/private.go"}}`))
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/example", nil))

	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode sanitized response: %v", err)
	}
	if response.Code != http.StatusUnauthorized || body["ok"] != false || body["error"] != "UNAUTHORIZED" {
		t.Fatalf("sanitizer changed error envelope or status: status=%d body=%v", response.Code, body)
	}
	if _, exists := body["public_url"]; exists {
		t.Fatalf("noncanonical error field survived: %#v", body)
	}
	encoded := response.Body.String()
	for _, forbidden := range []string{"token=secret", "192.168.1.10", "/var/lib/wthr", "/root/private.go", "_debug"} {
		if strings.Contains(encoded, forbidden) {
			t.Errorf("sanitized response retained %q: %s", forbidden, encoded)
		}
	}
	if !strings.Contains(encoded, "next=%2Fhome") {
		t.Fatalf("safe query parameter was not preserved: %s", encoded)
	}
}

func TestSanitizeLoggedURLRedactsSensitiveQueryValues(t *testing.T) {
	got := sanitizePublicString("/api/v1/auth?token=secret&sort=recent", "url")
	if strings.Contains(got, "token=secret") || !strings.Contains(got, "sort=recent") {
		t.Fatalf("sanitized logged URL = %q, want token removed and safe query retained", got)
	}
}

func TestPublicOutputSanitizerPreservesServerBuiltSAMLRedirectURL(t *testing.T) {
	route := &serverroute.Route{Response: serverroute.SAMLAPILogoutResponse{}}
	redirect := "https://idp.example.test/slo?SAMLRequest=" + strings.Repeat("A", 280) + "&RelayState=state-value"
	input, err := json.Marshal(map[string]any{"ok": true, "data": map[string]string{"redirect_url": redirect}})
	if err != nil {
		t.Fatalf("encode response: %v", err)
	}
	output, err := sanitizePublicJSON(input, false, route)
	if err != nil {
		t.Fatalf("sanitize response: %v", err)
	}
	var envelope struct {
		Data serverroute.SAMLAPILogoutResponse `json:"data"`
	}
	if err := json.Unmarshal(output, &envelope); err != nil {
		t.Fatalf("decode sanitized response: %v", err)
	}
	if envelope.Data.RedirectURL != redirect {
		t.Fatalf("SAML redirect URL was changed: got %q, want original URL", envelope.Data.RedirectURL)
	}
}

func TestPublicOutputSanitizerAllowListsDeclaredResponseShape(t *testing.T) {
	type nestedResponse struct {
		Name string `json:"name"`
	}
	type response struct {
		ID     string         `json:"id"`
		Nested nestedResponse `json:"nested"`
	}
	route := &serverroute.Route{Response: response{}}
	input := []byte(`{"ok":true,"data":{"id":"item-1","unexpected":"drop","nested":{"name":"known","secret":"drop"}},"unexpected_top":"drop"}`)
	output, err := sanitizePublicJSON(input, false, route)
	if err != nil {
		t.Fatalf("sanitize response: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(output, &body); err != nil {
		t.Fatalf("decode sanitized response: %v", err)
	}
	data, ok := body["data"].(map[string]any)
	if !ok || data["id"] != "item-1" {
		t.Fatalf("known response fields were lost: %#v", body)
	}
	nested, ok := data["nested"].(map[string]any)
	if !ok || nested["name"] != "known" {
		t.Fatalf("known nested response fields were lost: %#v", data)
	}
	if _, exists := body["unexpected_top"]; exists {
		t.Fatalf("unknown top-level field survived: %#v", body)
	}
	if _, exists := data["unexpected"]; exists {
		t.Fatalf("unknown data field survived: %#v", data)
	}
	if _, exists := nested["secret"]; exists {
		t.Fatalf("unknown nested field survived: %#v", nested)
	}
}

func TestPublicOutputSanitizerReceivesRegisteredRouteShape(t *testing.T) {
	type response struct {
		ID string `json:"id"`
	}
	router := chi.NewRouter()
	registry := serverroute.NewRegistry(router, nil)
	err := registry.Add(serverroute.Route{
		Method:      http.MethodGet,
		Kind:        serverroute.KindAPI,
		Path:        "/api/v1/shape",
		OperationID: "getShape",
		Summary:     "Get shape",
		Auth:        "none",
		Response:    response{},
		Handler: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"data":{"id":"kept","extra":"removed"}}`))
		},
	})
	if err != nil {
		t.Fatalf("register route: %v", err)
	}
	handler := PublicOutputSanitizer()(router)
	responseRecorder := httptest.NewRecorder()
	handler.ServeHTTP(responseRecorder, httptest.NewRequest(http.MethodGet, "/api/v1/shape", nil))
	var body map[string]any
	if err := json.Unmarshal(responseRecorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	data, ok := body["data"].(map[string]any)
	if !ok || data["id"] != "kept" {
		t.Fatalf("declared route response field missing: %#v", body)
	}
	if _, exists := data["extra"]; exists {
		t.Fatalf("unknown route response field survived: %#v", data)
	}
}

func TestPublicOutputSanitizerPreservesHealthPageJSONNegotiation(t *testing.T) {
	router := chi.NewRouter()
	registry := serverroute.NewRegistry(router, nil)
	healthRoute := serverroute.MustBind("health.page", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"status":"ok","version":"test"}`))
	})
	if err := registry.Add(healthRoute); err != nil {
		t.Fatalf("register health page route: %v", err)
	}

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
	request.Header.Set("Accept", "application/json")
	PublicOutputSanitizer()(router).ServeHTTP(response, request)

	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode negotiated health JSON: %v", err)
	}
	if response.Code != http.StatusOK || body["status"] != "ok" || body["version"] != "test" {
		t.Fatalf("sanitized health response = status %d, body %#v", response.Code, body)
	}
}

func TestPublicOutputSanitizerAllowsDeclaredOperatorRouteInventory(t *testing.T) {
	router := chi.NewRouter()
	registry := serverroute.NewRegistry(router, nil)
	err := registry.Add(serverroute.Route{
		Method:   http.MethodGet,
		Kind:     serverroute.KindInternal,
		Path:     "/debug/routes",
		Auth:     "operator",
		Internal: true,
		Response: serverroute.DebugRoutesResponse{},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"data":{"routes":[{"method":"GET","path":"/server/healthz","kind":"page","handler":"http.HandlerFunc"}],"count":1}}`))
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	PublicOutputSanitizer()(router).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/debug/routes", nil))
	var body struct {
		Data serverroute.DebugRoutesResponse `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode sanitized debug routes: %v", err)
	}
	if response.Code != http.StatusOK || body.Data.Count != 1 || len(body.Data.Routes) != 1 || body.Data.Routes[0].Path != "/server/healthz" {
		t.Fatalf("sanitized route inventory = %d %#v; registered route fields were dropped", response.Code, body.Data)
	}
}

func TestPublicJSONCatalogRoutesDeclareResponseShapes(t *testing.T) {
	for _, definition := range serverroute.Catalog() {
		route := definition.Route
		if route.Kind != serverroute.KindAPI || route.Internal || route.ResponseStatus == http.StatusNoContent || route.Binary != "" || route.Stream != "" || route.RequestMediaType != "" && route.RequestMediaType != "application/json" {
			continue
		}
		if route.Response == nil {
			t.Errorf("JSON API route %s %s has no declared response shape", route.Method, route.Path)
			continue
		}
		responseType := reflect.TypeOf(route.Response)
		for responseType.Kind() == reflect.Pointer {
			responseType = responseType.Elem()
		}
		if responseType.Kind() == reflect.Interface {
			t.Errorf("JSON API route %s %s has an untyped response shape", route.Method, route.Path)
		}
	}
}

func TestPublicOutputSanitizerAllowListsCanonicalErrors(t *testing.T) {
	input := []byte(`{"ok":false,"error":"BAD_REQUEST","message":"Invalid request","details":{"field":"email","rule":"format","input":"bad","security_url":"/users/security","internal":"drop"},"status":400,"reason":"drop"}`)
	output, err := sanitizePublicJSON(input, false)
	if err != nil {
		t.Fatalf("sanitize canonical error: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(output, &body); err != nil {
		t.Fatalf("decode sanitized error: %v", err)
	}
	if body["error"] != "BAD_REQUEST" || body["message"] != "Invalid request" {
		t.Fatalf("canonical error fields were lost: %#v", body)
	}
	details, ok := body["details"].(map[string]any)
	if !ok || details["field"] != "email" || details["rule"] != "format" || details["input"] != "bad" || details["security_url"] != "/users/security" {
		t.Fatalf("canonical details fields were lost: %#v", body)
	}
	for _, key := range []string{"status", "reason"} {
		if _, exists := body[key]; exists {
			t.Fatalf("noncanonical error field %q survived: %#v", key, body)
		}
	}
	if _, exists := details["internal"]; exists {
		t.Fatalf("unknown error detail survived: %#v", details)
	}
}

func TestPublicOutputSanitizerFailsClosedOnInvalidJSON(t *testing.T) {
	handler := PublicOutputSanitizer()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"message":"internal /root/private.go"`))
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/example", nil))
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", response.Code)
	}
	if strings.Contains(response.Body.String(), "/root/private.go") || !strings.Contains(response.Body.String(), `"error":"SERVER_ERROR"`) {
		t.Fatalf("invalid JSON was not replaced with a safe error: %s", response.Body.String())
	}
}

func TestPublicOutputSanitizerKeepsDebugFieldButSanitizesAndTruncates(t *testing.T) {
	previous := mode.IsDebugEnabled()
	mode.SetDebugEnabled(true)
	t.Cleanup(func() { mode.SetDebugEnabled(previous) })

	longMessage := strings.Repeat("x", 240)
	input, err := json.Marshal(map[string]any{
		"ok":      false,
		"error":   "SERVER_ERROR",
		"message": longMessage,
		"_debug": map[string]any{
			"path":       "/home/operator/private.go",
			"url":        "https://example.test/?password=hidden",
			"target_url": "https://example.test/" + strings.Repeat("u", 300),
			"stack":      strings.Repeat("s", 2200),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	route := &serverroute.Route{Response: struct {
		OK      bool              `json:"ok"`
		Error   string            `json:"error"`
		Message string            `json:"message"`
		Debug   map[string]string `json:"_debug"`
	}{}}
	output, err := sanitizePublicJSON(input, true, route)
	if err != nil {
		t.Fatalf("sanitize debug response: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(output, &body); err != nil {
		t.Fatalf("decode sanitized debug response: %v", err)
	}
	message, ok := body["message"].(string)
	if !ok || len([]rune(message)) > 200 {
		t.Fatalf("message length = %d, want at most 200 characters", len([]rune(message)))
	}
	debug, ok := body["_debug"].(map[string]any)
	if !ok {
		t.Fatalf("debug field missing in debug mode: %v", body["_debug"])
	}
	if strings.Contains(debug["path"].(string), "/home/operator") || strings.Contains(debug["url"].(string), "password=hidden") {
		t.Fatalf("debug values were not sanitized: %v", debug)
	}
	if len([]rune(debug["target_url"].(string))) > 256 || len([]rune(debug["stack"].(string))) > 2*1024 {
		t.Fatalf("debug URL or stack exceeded its size limit: url=%d stack=%d", len([]rune(debug["target_url"].(string))), len([]rune(debug["stack"].(string))))
	}
}

func TestPublicOutputSanitizerLeavesHTMLUnchanged(t *testing.T) {
	const html = `<p>https://example.test/?token=visible</p>`
	handler := PublicOutputSanitizer()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(html))
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Body.String() != html {
		t.Fatalf("HTML response changed: %q", response.Body.String())
	}
}
