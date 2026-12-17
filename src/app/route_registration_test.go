package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/handler"
	"github.com/webappsgo/wthr/src/server/middleware"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func TestAdminWebSettingsRouteIncludesLiveHealthAndWellKnownMetadata(t *testing.T) {
	cfg := config.DefaultAppConfig()
	cfg.Server.Healthz.Root.Enabled = true
	webHandler := handler.NewAdminWebHandler(nil)
	r := chi.NewRouter()
	r.Get("/api/v1/server/administration/web", adminWebSettingsAPIHandler(cfg, webHandler))

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/web", nil)
	request.Header.Set("Accept", "application/json")
	r.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/server/administration/web status = %d", response.Code)
	}
	var body struct {
		Data struct {
			Healthz struct {
				Root struct {
					Enabled bool `json:"enabled"`
				} `json:"root"`
			} `json:"healthz"`
			WellKnownEntries []struct {
				Name   string `json:"name"`
				Source string `json:"source"`
				Status string `json:"status"`
			} `json:"well_known_entries"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET /api/v1/server/administration/web returned invalid JSON: %v", err)
	}
	if !body.Data.Healthz.Root.Enabled {
		t.Fatalf("GET /api/v1/server/administration/web healthz.root = %#v", body.Data.Healthz.Root)
	}
	wantEntries := webHandler.WellKnownEntries()
	if len(body.Data.WellKnownEntries) != len(wantEntries) {
		t.Fatalf("well-known entry count = %d, want %d", len(body.Data.WellKnownEntries), len(wantEntries))
	}
	for index, want := range wantEntries {
		got := body.Data.WellKnownEntries[index]
		if !reflect.DeepEqual(got, struct {
			Name   string `json:"name"`
			Source string `json:"source"`
			Status string `json:"status"`
		}{Name: want.Name, Source: want.Source, Status: want.Status}) {
			t.Fatalf("well-known entry[%d] = %#v, want %#v", index, got, want)
		}
	}
}

func TestRegisterAPIRootUsesVersionedCanonicalPath(t *testing.T) {
	t.Setenv("DOMAIN", "example.com")
	r := chi.NewRouter()
	r.Use(middleware.URLNormalizeMiddleware())
	cfg := config.DefaultAppConfig()
	cfg.Server.Port = 80
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	registry := serverroute.NewRegistry(r, serverroute.Conditions{}, serverroute.WithPrefix("/", "/", map[string]string{"api_version": "v1"}))
	registerAPIRoot(registry, cfg, "1.2.3", "")

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1", nil)
	request.Host = "example.com"
	request.Header.Set("Accept", "application/json")
	r.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/v1 status = %d, want %d", response.Code, http.StatusOK)
	}
	var body map[string]interface{}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET /api/v1 body is not JSON: %v", err)
	}
	if body["ok"] != true {
		t.Fatalf("API root envelope ok = %v, want true", body["ok"])
	}
	data, ok := body["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("API root data = %T, want object", body["data"])
	}
	if data["name"] != "wthr" || data["version"] != "1.2.3" {
		t.Fatalf("API root identity = %v, want wthr 1.2.3", data)
	}
	apiVersion, ok := data["api"].(map[string]interface{})
	if !ok || apiVersion["current_version"] != "v1" {
		t.Fatalf("API root current version = %v", data["api"])
	}
	if origins, ok := data["urls"].([]interface{}); !ok || len(origins) != 1 || origins[0] != "http://example.com" {
		t.Fatalf("API root urls = %v", data["urls"])
	}
	for _, forbidden := range []string{"primary", "cluster", "config", "timeout", "retry", "onion", "i2p"} {
		if _, exists := data[forbidden]; exists {
			t.Errorf("API root exposed forbidden or unavailable field %q", forbidden)
		}
	}
	response = httptest.NewRecorder()
	r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/?format=json", nil))
	if response.Code != http.StatusMovedPermanently || response.Header().Get("Location") != "/api/v1?format=json" {
		t.Fatalf("GET /api/v1/ status/location = %d/%q, want 301 /api/v1?format=json", response.Code, response.Header().Get("Location"))
	}

	response = httptest.NewRecorder()
	r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("GET /api status = %d, want %d for an undocumented unversioned route", response.Code, http.StatusNotFound)
	}
}

func TestSharedPasskeyPageSupportsRegularUserAndAdminFlows(t *testing.T) {
	cfg := config.DefaultAppConfig()
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })

	previousRenderer := middleware.RenderHTML
	var templateName string
	var templateData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		templateName = name
		templateData = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	page := sharedPasskeyPageHandler(cfg)
	userResponse := httptest.NewRecorder()
	userRequest := httptest.NewRequest(http.MethodGet, "/server/auth/passkey", nil)
	userRequest.Header.Set("Accept", "text/html")
	page.ServeHTTP(userResponse, userRequest)
	if templateName != "page/passkey.tmpl" || templateData["title"] != "Passkey Authentication" {
		t.Fatalf("regular-user passkey page = %q with title %v", templateName, templateData["title"])
	}

	adminResponse := httptest.NewRecorder()
	adminRequest := httptest.NewRequest(http.MethodGet, "/server/auth/passkey", nil)
	adminRequest.AddCookie(&http.Cookie{Name: "partial_session", Value: "pending-token"})
	page.ServeHTTP(adminResponse, adminRequest)
	if templateName != "page/passkey.tmpl" || templateData["title"] != "Passkey Authentication" {
		t.Fatalf("admin passkey page = %q with title %v", templateName, templateData["title"])
	}
}

// routeMethodPaths collects the "METHOD PATH" pairs currently registered on
// the router so route assertions do not depend on registration order.
func routeMethodPaths(r chi.Router) map[string]bool {
	registered := make(map[string]bool)
	_ = chi.Walk(r, func(method, route string, handler http.Handler, middlewares ...func(http.Handler) http.Handler) error {
		registered[method+" "+route] = true
		return nil
	})
	return registered
}

// TestRegisterHealthRoutes covers the canonical health route set from AI.md
// PART 13: /server/healthz is canonical, the API JSON and .txt routes live
// under the versioned API path, /api/healthz is an unversioned alias mounting
// the same handler, and the root /healthz alias is config-gated (default off).
func TestRegisterHealthRoutes(t *testing.T) {
	frontend := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("frontend")) }
	api := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("api")) }

	t.Run("canonical routes without the root alias", func(t *testing.T) {
		r := chi.NewRouter()
		registry := serverroute.NewRegistry(r, serverroute.Conditions{"healthz.root.enabled": false}, serverroute.WithPrefix("/", "/", map[string]string{"api_version": "v1"}))
		registerHealthRoutes(registry, serverroute.NewPageRegistry(), frontend, api)
		registered := routeMethodPaths(r)

		for _, want := range []string{
			"GET /server/healthz",
			"GET /api/v1/server/healthz",
			"GET /api/v1/server/healthz.txt",
			"GET /api/healthz",
		} {
			if !registered[want] {
				t.Fatalf("route %q not registered, got %v", want, registered)
			}
		}
		if registered["GET /healthz"] {
			t.Fatal("root /healthz alias registered while server.healthz.root.enabled is false")
		}
	})

	t.Run("root alias mounted when enabled", func(t *testing.T) {
		r := chi.NewRouter()
		registry := serverroute.NewRegistry(r, serverroute.Conditions{"healthz.root.enabled": true}, serverroute.WithPrefix("/", "/", map[string]string{"api_version": "v1"}))
		registerHealthRoutes(registry, serverroute.NewPageRegistry(), frontend, api)

		if !routeMethodPaths(r)["GET /healthz"] {
			t.Fatal("root /healthz alias not registered while server.healthz.root.enabled is true")
		}

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET /healthz status = %d, want %d", w.Code, http.StatusOK)
		}
		if w.Body.String() != "frontend" {
			t.Fatalf("GET /healthz body = %q, want the /server/healthz handler output %q", w.Body.String(), "frontend")
		}
	})

	t.Run("unversioned api alias serves the same handler, never a redirect", func(t *testing.T) {
		r := chi.NewRouter()
		registry := serverroute.NewRegistry(r, serverroute.Conditions{"healthz.root.enabled": false}, serverroute.WithPrefix("/", "/", map[string]string{"api_version": "v1"}))
		registerHealthRoutes(registry, serverroute.NewPageRegistry(), frontend, api)

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/healthz", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET /api/healthz status = %d, want %d", w.Code, http.StatusOK)
		}
		if w.Body.String() != "api" {
			t.Fatalf("GET /api/healthz body = %q, want the API handler output %q", w.Body.String(), "api")
		}
		canonical := httptest.NewRecorder()
		r.ServeHTTP(canonical, httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil))
		for _, path := range []string{"/api/healthz", "/api/v1/server/healthz"} {
			head := httptest.NewRecorder()
			r.ServeHTTP(head, httptest.NewRequest(http.MethodHead, path, nil))
			if head.Code != canonical.Code || head.Header().Get("Content-Type") != canonical.Header().Get("Content-Type") || head.Body.Len() != 0 {
				t.Errorf("HEAD %s = status %d, Content-Type %q, body %q; GET canonical = status %d, Content-Type %q", path, head.Code, head.Header().Get("Content-Type"), head.Body.String(), canonical.Code, canonical.Header().Get("Content-Type"))
			}
		}
	})
}

// TestRegisterHealthRoutesHasNoUndocumentedRoutes pins the health route set to
// the paths AI.md's route table lists (): /server/healthz, the
// versioned API JSON and text endpoints, /api/healthz, and the config-gated
// /healthz root alias. AI.md names no other health route, so registerHealthRoutes must not
// grow one - an earlier revision mounted /health, /health/ready and
// /health/full here, none of which the spec defines. This test fails if any
// health-looking route outside the documented set is added.
func TestRegisterHealthRoutesHasNoUndocumentedRoutes(t *testing.T) {
	frontend := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("frontend")) }
	api := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("api")) }

	documented := map[string]bool{
		"GET /server/healthz":            true,
		"GET /api/v1/server/healthz":     true,
		"GET /api/v1/server/healthz.txt": true,
		"GET /api/healthz":               true,
		"GET /healthz":                   true,
	}

	for _, rootAlias := range []bool{false, true} {
		r := chi.NewRouter()
		registry := serverroute.NewRegistry(r, serverroute.Conditions{"healthz.root.enabled": rootAlias}, serverroute.WithPrefix("/", "/", map[string]string{"api_version": "v1"}))
		registerHealthRoutes(registry, serverroute.NewPageRegistry(), frontend, api)

		for route := range routeMethodPaths(r) {
			if strings.HasPrefix(route, "HEAD ") {
				continue
			}
			if documented[route] {
				continue
			}
			// Any route this function registers that is not in AI.md's table
			// is a spec violation, whether or not the name looks health-ish.
			t.Errorf("registerHealthRoutes registered undocumented route %q "+
				"(rootAlias=%t); AI.md requirements defines only the documented health routes",
				route, rootAlias)
		}
	}
}

// TestRegisterGraphQLRoutes covers AI.md requirements: GraphiQL lives under /server/docs, and the
// unversioned /api/graphql alias mounts the same query handler as the versioned route.
func TestRegisterGraphQLRoutes(t *testing.T) {
	query := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("query")) }
	playground := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("playground")) }
	assets := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("assets")) }

	r := chi.NewRouter()
	registry := serverroute.NewRegistry(r, serverroute.Conditions{}, serverroute.WithPrefix("/", "/", map[string]string{"api_version": "v1"}))
	registerGraphQLRoutes(registry, serverroute.NewPageRegistry(), "/api/v1", query, playground, assets)
	previousRenderer := middleware.RenderHTML
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, template string, data map[string]interface{}) {
		renderedData = data
		w.WriteHeader(status)
		_, _ = w.Write([]byte(template))
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	registered := routeMethodPaths(r)

	for _, want := range []string{
		"GET /server/docs/graphql",
		"GET /server/docs/graphql/ui",
		"GET /server/docs/graphql/assets/*",
		"POST /api/v1/server/graphql",
		"POST /api/graphql",
	} {
		if !registered[want] {
			t.Fatalf("route %q not registered, got %v", want, registered)
		}
	}
	for _, old := range []string{"POST /graphql", "GET /graphql", "GET /api/v1/graphql", "POST /api/v1/graphql"} {
		if registered[old] {
			t.Fatalf("removed route %q is still registered", old)
		}
	}

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/graphql", nil))
	if w.Code != http.StatusOK || w.Body.String() != "query" {
		t.Fatalf("POST /api/graphql = %d %q, want the query handler (alias must not redirect)", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/server/docs/graphql", nil))
	if w.Code != http.StatusOK || w.Body.String() != "page/docs_graphql.tmpl" {
		t.Fatalf("GET /server/docs/graphql = %d %q, want the shared-shell GraphQL page", w.Code, w.Body.String())
	}
	if renderedData["text_browser"] != false || renderedData["tool_path"] != "/server/docs/graphql/ui" {
		t.Fatalf("regular browser GraphQL page data = %#v, want interactive tool path", renderedData)
	}
	w = httptest.NewRecorder()
	textBrowserRequest := httptest.NewRequest(http.MethodGet, "/server/docs/graphql", nil)
	textBrowserRequest.Header.Set("User-Agent", "Lynx/2.9.0")
	r.ServeHTTP(w, textBrowserRequest)
	if w.Code != http.StatusOK || renderedData["text_browser"] != true || renderedData["plain_path"] != "/api/v1/server/graphql" {
		t.Fatalf("text-browser GraphQL page = %d, data %#v; want server-rendered query form", w.Code, renderedData)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/server/docs/graphql/ui", nil))
	if w.Code != http.StatusOK || w.Body.String() != "playground" {
		t.Fatalf("GET /server/docs/graphql/ui = %d %q, want the embedded GraphiQL tool", w.Code, w.Body.String())
	}
}

// TestRegisterSwaggerRoutes covers AI.md requirements: the spec alias serves the same handler.
func TestRegisterSwaggerRoutes(t *testing.T) {
	spec := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("spec")) }
	ui := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ui")) }

	r := chi.NewRouter()
	registry := serverroute.NewRegistry(r, serverroute.Conditions{}, serverroute.WithPrefix("/", "/", map[string]string{"api_version": "v1"}))
	registerSwaggerRoutes(registry, serverroute.NewPageRegistry(), "/api/v1", spec, ui)
	previousRenderer := middleware.RenderHTML
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, template string, data map[string]interface{}) {
		renderedData = data
		w.WriteHeader(status)
		_, _ = w.Write([]byte(template))
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	registered := routeMethodPaths(r)

	for _, want := range []string{"GET /server/docs/swagger", "GET /api/v1/server/swagger", "GET /api/swagger"} {
		if !registered[want] {
			t.Fatalf("route %q not registered, got %v", want, registered)
		}
	}
	if !registered["GET /server/docs/swagger/*"] {
		t.Fatalf("Swagger UI asset route is not registered, got %v", registered)
	}
	for _, path := range []string{"/api/swagger", "/api/v1/server/swagger"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK || w.Body.String() != "spec" {
			t.Fatalf("GET %s = %d %q, want the spec handler", path, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/server/docs/swagger", nil))
	if w.Code != http.StatusOK || w.Body.String() != "page/docs_swagger.tmpl" {
		t.Fatalf("GET /server/docs/swagger = %d %q, want the shared-shell Swagger page", w.Code, w.Body.String())
	}
	if renderedData["text_browser"] != false || renderedData["tool_path"] != "/server/docs/swagger/index.html" {
		t.Fatalf("regular browser Swagger page data = %#v, want interactive tool path", renderedData)
	}
	w = httptest.NewRecorder()
	textBrowserRequest := httptest.NewRequest(http.MethodGet, "/server/docs/swagger", nil)
	textBrowserRequest.Header.Set("User-Agent", "w3m/0.5.3")
	r.ServeHTTP(w, textBrowserRequest)
	operations, ok := renderedData["operations"].([]textBrowserOperation)
	if w.Code != http.StatusOK || renderedData["text_browser"] != true || !ok || len(operations) == 0 {
		t.Fatalf("text-browser Swagger page = %d, data %#v; want generated operation list", w.Code, renderedData)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/server/docs/swagger/index.html", nil))
	if w.Code != http.StatusOK || w.Body.String() != "ui" {
		t.Fatalf("GET /server/docs/swagger/index.html = %d %q, want the Swagger tool", w.Code, w.Body.String())
	}
}
