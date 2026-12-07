package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func TestRegisterAPIRootUsesVersionedCanonicalPath(t *testing.T) {
	t.Setenv("DOMAIN", "example.com")
	r := chi.NewRouter()
	api := chi.NewRouter()
	registerAPIRoot(api, "v1", "/api/v1", "/api/v1/server/administration")
	r.Mount("/api/v1", api)

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/", nil)
	request.Host = "example.com"
	request.Header.Set("Accept", "application/json")
	r.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/ status = %d, want %d", response.Code, http.StatusOK)
	}
	var body map[string]interface{}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET /api/v1/ body is not JSON: %v", err)
	}
	if body["version"] != "v1" {
		t.Fatalf("API root version = %v, want v1", body["version"])
	}
	if body["documentation"] != "http://example.com/docs" {
		t.Fatalf("API root documentation URL = %v", body["documentation"])
	}
	endpoints, ok := body["endpoints"].([]interface{})
	if !ok || len(endpoints) == 0 || endpoints[0] != "http://example.com/api/v1/users" {
		t.Fatalf("API root endpoints = %v", body["endpoints"])
	}

	response = httptest.NewRecorder()
	r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("GET /api status = %d, want %d for an undocumented unversioned route", response.Code, http.StatusNotFound)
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
		registerHealthRoutes(r, "/api/v1", false, frontend, api)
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
		registerHealthRoutes(r, "/api/v1", true, frontend, api)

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
		registerHealthRoutes(r, "/api/v1", false, frontend, api)

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/healthz", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET /api/healthz status = %d, want %d", w.Code, http.StatusOK)
		}
		if w.Body.String() != "api" {
			t.Fatalf("GET /api/healthz body = %q, want the API handler output %q", w.Body.String(), "api")
		}
	})
}

// TestRegisterHealthRoutesHasNoUndocumentedRoutes pins the health route set to
// the paths AI.md's route table lists (PART 13): /server/healthz, the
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
		registerHealthRoutes(r, "/api/v1", rootAlias, frontend, api)

		for route := range routeMethodPaths(r) {
			if documented[route] {
				continue
			}
			// Any route this function registers that is not in AI.md's table
			// is a spec violation, whether or not the name looks health-ish.
			t.Errorf("registerHealthRoutes registered undocumented route %q "+
				"(rootAlias=%t); AI.md PART 13 defines only the documented health routes",
				route, rootAlias)
		}
	}
}

// TestRegisterGraphQLRoutes covers AI.md PART 14: GraphiQL lives under /server/docs, and the
// unversioned /api/graphql alias mounts the same query handler as the versioned route.
func TestRegisterGraphQLRoutes(t *testing.T) {
	query := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("query")) }
	playground := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("playground")) }
	assets := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("assets")) }

	r := chi.NewRouter()
	registerGraphQLRoutes(r, "/api/v1", query, playground, assets)
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, template string, _ map[string]interface{}) {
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
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/server/docs/graphql/ui", nil))
	if w.Code != http.StatusOK || w.Body.String() != "playground" {
		t.Fatalf("GET /server/docs/graphql/ui = %d %q, want the embedded GraphiQL tool", w.Code, w.Body.String())
	}
}

// TestRegisterSwaggerRoutes covers AI.md PART 14: the spec alias serves the same handler.
func TestRegisterSwaggerRoutes(t *testing.T) {
	spec := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("spec")) }
	ui := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ui")) }

	r := chi.NewRouter()
	registerSwaggerRoutes(r, "/api/v1", spec, ui)
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, template string, _ map[string]interface{}) {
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
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/server/docs/swagger/index.html", nil))
	if w.Code != http.StatusOK || w.Body.String() != "ui" {
		t.Fatalf("GET /server/docs/swagger/index.html = %d %q, want the Swagger tool", w.Code, w.Body.String())
	}
}
