package route

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestRegistryAddsCanonicalRouteAndAppliesMountCondition(t *testing.T) {
	router := chi.NewRouter()
	apiRouter := chi.NewRouter()
	router.Mount("/api/v1", apiRouter)
	registry := NewRegistry(router, Conditions{"feature.enabled": false}, WithPrefix("/", "/", map[string]string{"api_version": "v1"}))
	apiRegistry := registry.Subrouter(apiRouter, "/api/{api_version}", "/api/v1")
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })

	if err := apiRegistry.Add(Route{Method: http.MethodGet, Kind: KindAPI, Path: "/api/{api_version}/items", OperationID: "listItems", Summary: "List items", Auth: "none", Listed: true, Handler: handler}); err != nil {
		t.Fatalf("Add enabled route: %v", err)
	}
	if err := apiRegistry.Add(Route{Method: http.MethodGet, Kind: KindAPI, Path: "/api/{api_version}/optional", OperationID: "getOptional", Summary: "Get optional resource", Auth: "none", Listed: true, MountedWhen: "feature.enabled", Handler: handler}); err != nil {
		t.Fatalf("Add disabled route: %v", err)
	}
	if len(registry.Routes()) != 2 || len(registry.MountedRoutes()) != 1 {
		t.Fatalf("route counts = %d total, %d mounted", len(registry.Routes()), len(registry.MountedRoutes()))
	}
	runtimePath, err := apiRegistry.RuntimePath("/api/{api_version}/items")
	if err != nil || runtimePath != "/api/v1/items" {
		t.Fatalf("RuntimePath = %q, %v", runtimePath, err)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/items", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("mounted canonical route status = %d", response.Code)
	}
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/optional", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("disabled route status = %d", response.Code)
	}
}

func TestIncompleteProjectContractRouteIsNotCataloguedOrMounted(t *testing.T) {
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	definition := MustBind("weather.current", handler)
	if !definition.ContractIncomplete {
		t.Fatal("weather route with an incomplete IDEA contract was not marked incomplete")
	}
	for _, candidate := range Catalog() {
		if candidate.Key == "weather.current" {
			t.Fatal("weather route with an incomplete IDEA contract remains in the canonical catalog")
		}
	}
	registry := NewRegistry(chi.NewRouter(), nil)
	if err := registry.Add(definition); err != nil {
		t.Fatalf("Add incomplete route: %v", err)
	}
	if len(registry.Routes()) != 0 {
		t.Fatalf("incomplete route was registered: %#v", registry.Routes())
	}
}

func TestRegistryHeadUsesGetHandlerHeadersWithoutBody(t *testing.T) {
	router := chi.NewRouter()
	registry := NewRegistry(router, nil)
	var calls int
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("X-Representation", "same-as-get")
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "must-not-be-issued-on-head", Path: "/"})
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("representation"))
	})
	if err := registry.Add(Route{Method: http.MethodGet, Kind: KindPage, Path: "/items", Auth: "none", Handler: handler}); err != nil {
		t.Fatalf("register GET route: %v", err)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodHead, "/items", nil))
	if response.Code != http.StatusAccepted || response.Header().Get("Content-Type") != "text/plain" || response.Header().Get("X-Representation") != "same-as-get" {
		t.Fatalf("HEAD response status/headers = %d/%v", response.Code, response.Header())
	}
	if response.Body.Len() != 0 || calls != 1 {
		t.Fatalf("HEAD body/calls = %q/%d, want empty body and one GET handler execution", response.Body.String(), calls)
	}
	if cookies := response.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("HEAD cookies = %v, want no cookie changes", cookies)
	}
}

func TestRegistryHeadPreservesAutomaticallyDetectedContentType(t *testing.T) {
	router := chi.NewRouter()
	registry := NewRegistry(router, nil)
	if err := registry.Add(Route{Method: http.MethodGet, Kind: KindPage, Path: "/plain", Auth: "none", Handler: func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("plain response"))
	}}); err != nil {
		t.Fatalf("register GET route: %v", err)
	}
	get := httptest.NewRecorder()
	router.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/plain", nil))
	head := httptest.NewRecorder()
	router.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/plain", nil))
	if head.Code != get.Code || head.Header().Get("Content-Type") != get.Header().Get("Content-Type") {
		t.Fatalf("HEAD metadata = %d/%q, GET metadata = %d/%q", head.Code, head.Header().Get("Content-Type"), get.Code, get.Header().Get("Content-Type"))
	}
	if head.Body.Len() != 0 {
		t.Fatalf("HEAD body = %q, want empty", head.Body.String())
	}
}

func TestRegistryRejectsRouteClassContradictionsAndDuplicateOperations(t *testing.T) {
	registry := NewRegistry(chi.NewRouter(), nil)
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	if err := registry.Add(Route{Method: http.MethodGet, Kind: KindPage, Path: "/api/v1/items", Auth: "none", Handler: handler}); err == nil {
		t.Fatal("API path with PAGE kind was accepted")
	}
	first := Route{Method: http.MethodGet, Kind: KindAPI, Path: "/api/v1/items", OperationID: "listItems", Summary: "List items", Auth: "none", Handler: handler}
	if err := registry.Add(first); err != nil {
		t.Fatalf("Add first route: %v", err)
	}
	second := Route{Method: http.MethodGet, Kind: KindAPI, Path: "/api/v1/other", OperationID: "listItems", Summary: "List other items", Auth: "none", Handler: handler}
	if err := registry.Add(second); err == nil {
		t.Fatal("duplicate operation ID was accepted")
	}
}

func TestCatalog204RoutesHaveNoResponseModel(t *testing.T) {
	want := map[string]string{
		"auto.admin.delete.api.api.version.server.admin.path.network.blocklists.sources.id":               "DELETE /api/{api_version}/server/{admin_path}/network/blocklists/sources/{id}",
		"auto.admin.delete.api.api.version.server.admin.path.security.tokens.id":                          "DELETE /api/{api_version}/server/{admin_path}/security/tokens/{token_id}",
		"auto.admin.delete.api.api.version.server.admin.path.admin.username.profile.security.sessions.id": "DELETE /api/{api_version}/server/{admin_path}/{admin_username}/profile/security/sessions/{id}",
		"report.public":         "POST /api/{api_version}/server/reports/{name}",
		"report.public.default": "POST /api/{api_version}/server/reports/default",
		"report.public.nel":     "POST /api/{api_version}/server/reports/nel",
		"auto.delete.api.api.version.users.security.passkeys.passkey.id": "DELETE /api/{api_version}/users/security/passkeys/{passkey_id}",
	}
	found := make(map[string]bool, len(want))
	for _, definition := range Catalog() {
		expected, ok := want[definition.Key]
		if !ok {
			continue
		}
		route := definition.Route
		if key := route.Method + " " + route.Path; key != expected {
			t.Errorf("%s route = %q, want %q", definition.Key, key, expected)
		}
		if route.ResponseStatus != http.StatusNoContent || route.Response != nil || route.Binary != "" {
			t.Errorf("%s response metadata = status %d, response %#v, binary %q; want body-free 204", definition.Key, route.ResponseStatus, route.Response, route.Binary)
		}
		found[definition.Key] = true
	}
	for key := range want {
		if !found[key] {
			t.Errorf("missing explicit 204 route %s", key)
		}
	}
}

func TestPageRegistryComposesOnlyRenderedGetRoutes(t *testing.T) {
	root := NewPageRegistry()
	help := NewPageRegistry()
	route := Route{Method: http.MethodGet, Kind: KindPage, Path: "/server/help", Auth: "none", Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})}
	if err := help.Add(route, PageMetadata{Sitemap: true, Priority: "0.8", ChangeFreq: "weekly"}); err != nil {
		t.Fatalf("Add page: %v", err)
	}
	if err := root.Compose(help); err != nil {
		t.Fatalf("Compose help registry: %v", err)
	}
	pages, err := root.Pages()
	if err != nil {
		t.Fatalf("Pages: %v", err)
	}
	if len(pages) != 1 || pages[0].Path != route.Path || !pages[0].Metadata.Sitemap {
		t.Fatalf("composed pages = %#v", pages)
	}
	route.Method = http.MethodPost
	if err := root.Add(route, PageMetadata{}); err == nil {
		t.Fatal("state-changing route was accepted as a rendered page")
	}
}

func TestPageCatalogIsCanonicalRenderedRouteSubset(t *testing.T) {
	pages := PageCatalog()
	if len(pages) == 0 {
		t.Fatal("canonical PageCatalog is empty")
	}
	seen := make(map[string]bool, len(pages))
	for _, page := range pages {
		if page.Route.Kind != KindPage || page.Route.Method != http.MethodGet {
			t.Errorf("PageCatalog contains non-rendered route: %+v", page.Route)
		}
		if seen[page.Route.Path] {
			t.Errorf("PageCatalog contains duplicate path %s", page.Route.Path)
		}
		seen[page.Route.Path] = true
		metadata, ok := PageMetadataFor(page.Route.Method, page.Route.Path)
		if !ok || metadata != page.Metadata {
			t.Errorf("PageMetadataFor(%s) = (%+v, %t), want %+v", page.Route.Path, metadata, ok, page.Metadata)
		}
	}
}

func TestIncompleteLoggingAPIContractsAreNotMounted(t *testing.T) {
	for _, definition := range Catalog() {
		path := definition.Route.Path
		if strings.Contains(path, "/logs/logging/formats") || strings.Contains(path, "/logs/logging/syslog") {
			t.Errorf("incompletely specified logging API route is present in the catalog: %s %s", definition.Route.Method, path)
		}
	}
}

func TestAdminLoggingContractRoutesHaveTypedMetadata(t *testing.T) {
	want := map[string]struct {
		method      string
		path        string
		hasRequest  bool
		hasResponse bool
	}{
		"GET /api/{api_version}/server/{admin_path}/logs/settings":          {http.MethodGet, "/api/{api_version}/server/{admin_path}/logs/settings", false, true},
		"PATCH /api/{api_version}/server/{admin_path}/logs/settings":        {http.MethodPatch, "/api/{api_version}/server/{admin_path}/logs/settings", true, true},
		"GET /api/{api_version}/server/{admin_path}/logs/{type}/export":     {http.MethodGet, "/api/{api_version}/server/{admin_path}/logs/{type}/export", false, false},
		"GET /api/{api_version}/server/{admin_path}/logs/security/fail2ban": {http.MethodGet, "/api/{api_version}/server/{admin_path}/logs/security/fail2ban", false, true},
		"POST /api/{api_version}/server/{admin_path}/logs/test-format":      {http.MethodPost, "/api/{api_version}/server/{admin_path}/logs/test-format", true, true},
		"GET /server/{admin_path}/logs/settings":                            {http.MethodGet, "/server/{admin_path}/logs/settings", false, false},
		"GET /server/{admin_path}/logs/security/fail2ban":                   {http.MethodGet, "/server/{admin_path}/logs/security/fail2ban", false, false},
		"GET /server/{admin_path}/logs/security/fail2ban/download":          {http.MethodGet, "/server/{admin_path}/logs/security/fail2ban/download", false, false},
		"GET /server/{admin_path}/logs/{type}/export":                       {http.MethodGet, "/server/{admin_path}/logs/{type}/export", false, false},
		"POST /server/{admin_path}/logs/settings":                           {http.MethodPost, "/server/{admin_path}/logs/settings", false, false},
		"POST /server/{admin_path}/logs/test-format":                        {http.MethodPost, "/server/{admin_path}/logs/test-format", false, false},
	}
	got := make(map[string]Route)
	for _, definition := range Catalog() {
		if _, ok := want[definition.Route.Method+" "+definition.Route.Path]; ok {
			got[definition.Route.Method+" "+definition.Route.Path] = definition.Route
		}
	}
	for key, expected := range want {
		actual, ok := got[key]
		if !ok {
			t.Errorf("logging route %s is missing from the typed catalog", key)
			continue
		}
		if actual.Method != expected.method || actual.Path != expected.path {
			t.Errorf("logging route %s metadata = %s %s", key, actual.Method, actual.Path)
		}
		if (actual.Request != nil) != expected.hasRequest || (actual.Response != nil) != expected.hasResponse {
			t.Errorf("logging route %s request/response metadata = (%T,%T)", key, actual.Request, actual.Response)
		}
	}
}
