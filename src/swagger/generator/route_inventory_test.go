package generator

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func TestParseMethodedRouteTablesUsesHeadersAndConditionalRows(t *testing.T) {
	input := "# Routes\n\n| Notes | Endpoint | Methods |\n|---|---|---|\n| optional | `/api/{api_version}/items[/{id}]` | GET, POST |\n\n## Optional feature\n\n| Path | Method | Purpose |\n|---|---|---|\n| `/api/{api_version}/extra` | GET | OPTIONAL when extra.enabled |\n"
	routes, err := parseMethodedRouteTables("AI.md", input)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"GET /api/{api_version}/items":       "",
		"POST /api/{api_version}/items":      "",
		"GET /api/{api_version}/items/{id}":  "",
		"POST /api/{api_version}/items/{id}": "",
		"GET /api/{api_version}/extra":       "## Optional feature",
	}
	if len(routes) != len(want) {
		t.Fatalf("got %d rows, want %d: %#v", len(routes), len(want), routes)
	}
	for _, route := range routes {
		key := route.Method + " " + route.Path
		condition, ok := want[key]
		if !ok {
			t.Errorf("unexpected route %s", key)
			continue
		}
		if route.Condition != condition {
			t.Errorf("%s condition = %q, want %q", key, route.Condition, condition)
		}
	}
}

func TestParseMethodedRouteTablesPairsMultiplePathsAndMethods(t *testing.T) {
	input := "| Path | Methods | Purpose |\n|---|---|---|\n" +
		"| `{base}/tasks/claim`, `{base}/tasks/{id}[/logs]` | POST, PATCH | Claim, update and log tasks |\n"
	routes, err := parseMethodedRouteTables("AI.md", input)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"POST {base}/tasks/claim",
		"PATCH {base}/tasks/{id}",
		"PATCH {base}/tasks/{id}/logs",
	}
	if len(routes) != len(want) {
		t.Fatalf("routes = %#v, want %v", routes, want)
	}
	for index, route := range routes {
		if got := route.Method + " " + route.Path; got != want[index] {
			t.Errorf("route %d = %q, want %q", index, got, want[index])
		}
	}
}

func TestParseMethodedRouteTablesKeepsPipesInsideCodeSpans(t *testing.T) {
	input := "| Method | Path | Purpose |\n|---|---|---|\n| GET | `/api/example` | `value | null` response |\n"
	routes, err := parseMethodedRouteTables("AI.md", input)
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 1 || routes[0].Path != "/api/example" {
		t.Fatalf("routes = %#v, want one route despite inline-code pipe", routes)
	}
}

func TestParseWebRouteInventorySeparatesPagesFromHandlersAndFiles(t *testing.T) {
	input := "## Web Routes\n\n| Path | Description |\n|---|---|\n" +
		"| `/server/about` | About page |\n" +
		"| `/server` | Permanent 301 redirect to `/server/about`; no rendered page |\n" +
		"| `/server/{admin_path}/security/blocked-ips/export` | CSV or JSON attachment |\n" +
		"| `/ws/notifications` | WebSocket upgrade endpoint |\n" +
		"| `/server/docs/swagger/*` | Static documentation assets |\n" +
		"\n### Auth pages\n\n| Path | Description |\n|---|---|\n" +
		"| `/server/auth/login` | Login page |\n"
	routes, err := parseMethodedRouteTables("AI.md", input)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"/server/about": "page",
		"/server":       "action",
		"/server/{admin_path}/security/blocked-ips/export": "static",
		"/ws/notifications":      "action",
		"/server/docs/swagger/*": "static",
		"/server/auth/login":     "page",
	}
	if len(routes) != len(want) {
		t.Fatalf("got %d routes, want %d: %#v", len(routes), len(want), routes)
	}
	for _, route := range routes {
		class, ok := want[route.Path]
		if !ok {
			t.Errorf("unexpected route %s", route.Path)
			continue
		}
		if route.Class != class {
			t.Errorf("route %s class = %q, want %q", route.Path, route.Class, class)
		}
	}
}

func TestParseMethodedRouteTablesIgnoresIncidentalOptionalText(t *testing.T) {
	input := "The page has an optional contact name.\n\n| Method | Path | Purpose |\n|---|---|---|\n| GET | `/api/example` | Read the example |\n"
	routes, err := parseMethodedRouteTables("AI.md", input)
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 1 || routes[0].Condition != "" {
		t.Fatalf("routes = %#v, want an unconditional route", routes)
	}
}

func TestExpandEnumeratedPathInventoryValues(t *testing.T) {
	tests := []struct {
		path   string
		method string
		want   []string
	}{
		{"/server/{admin_path}/security/auth/{kind}", "", []string{
			"/server/{admin_path}/security/auth/oidc",
			"/server/{admin_path}/security/auth/ldap",
			"/server/{admin_path}/security/auth/saml",
		}},
		{"/server/{admin_path}/pages/{page}", "", []string{
			"/server/{admin_path}/pages/about",
			"/server/{admin_path}/pages/privacy",
			"/server/{admin_path}/pages/contact",
			"/server/{admin_path}/pages/help",
			"/server/{admin_path}/pages/terms",
		}},
		{"/server/{admin_path}/pages/{page}/preview", "", []string{
			"/server/{admin_path}/pages/about/preview",
			"/server/{admin_path}/pages/privacy/preview",
			"/server/{admin_path}/pages/help/preview",
			"/server/{admin_path}/pages/terms/preview",
		}},
		{"/api/{api_version}/server/{admin_path}/pages/{page}", "DELETE", []string{
			"/api/{api_version}/server/{admin_path}/pages/about",
			"/api/{api_version}/server/{admin_path}/pages/privacy",
			"/api/{api_version}/server/{admin_path}/pages/help",
			"/api/{api_version}/server/{admin_path}/pages/terms",
		}},
		{"/server/{admin_path}/security/locked-accounts/{kind}/{id}", "", []string{
			"/server/{admin_path}/security/locked-accounts/{kind}/{id}",
		}},
		{"/users/{username}", "", []string{"/users/{username}"}},
	}
	for _, test := range tests {
		got := expandEnumeratedPath(test.path, test.method)
		if len(got) != len(test.want) {
			t.Errorf("expandEnumeratedPath(%q) returned %d paths, want %d", test.path, len(got), len(test.want))
			continue
		}
		for index := range test.want {
			if got[index] != test.want[index] {
				t.Errorf("expandEnumeratedPath(%q)[%d] = %q, want %q", test.path, index, got[index], test.want[index])
			}
		}
	}
}

func TestCurrentProjectRouteInventoryMatchesCanonicalCatalog(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	if err := validateCatalogRouteDrift(root); err != nil {
		t.Fatalf("route inventory drift: %v", err)
	}
}

func TestTemplateInventoryIncludesClusterAndOIDCProtocolRoutes(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	routes, err := readTemplateRouteInventory(root)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"GET /api/{api_version}/server/cluster/identity":       true,
		"POST /server/auth/oidc/{provider}/backchannel-logout": true,
	}
	for _, route := range routes {
		delete(want, route.Method+" "+normalizeInventoryRoute(route.Path))
	}
	if len(want) != 0 {
		t.Fatalf("AI.md template inventory is missing routes: %#v", want)
	}
}

func TestIdeaDeclaresDomainTargetableResource(t *testing.T) {
	root := t.TempDir()
	ideaPath := filepath.Join(root, "IDEA.md")
	if err := os.WriteFile(ideaPath, []byte("## Non-goals\n\n- Custom domain features\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	declared, err := ideaDeclaresDomainTargetableResource(root)
	if err != nil || declared {
		t.Fatalf("non-goal declaration = (%t, %v), want (false, nil)", declared, err)
	}
	if err := os.WriteFile(ideaPath, []byte("Domain-targetable resource type: user locations\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	declared, err = ideaDeclaresDomainTargetableResource(root)
	if err != nil || !declared {
		t.Fatalf("explicit resource declaration = (%t, %v), want (true, nil)", declared, err)
	}
}

func TestProjectAPIInventoryHasNoIncompleteContracts(t *testing.T) {
	rows, err := readProjectAPIRouteInventory(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("project API inventory contains routes without complete contracts: %#v", rows)
	}
}

func TestParseMethodedRouteTablesRejectsMalformedAndDuplicateRows(t *testing.T) {
	tests := []struct{ name, rows, want string }{
		{"bad path", "| GET | `/a` and `/b` | x |", "path cell"},
		{"bad method", "| HEAD | `/a` | x |", "method cell"},
		{"missing method", "| | `/a` | x |", "method cell"},
		{"duplicate", "| GET | `/a` | users.enabled |\n| GET | `/a` | billing.enabled |", "duplicate route"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			header := "| Method | Path | Purpose |\n|---|---|---|\n"
			if test.name == "duplicate" {
				header = "| Method | Path | x-mounted-when |\n|---|---|---|\n"
			}
			input := header + test.rows + "\n"
			_, err := parseMethodedRouteTables("IDEA.md", input)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want containing %q", err, test.want)
			}
		})
	}
}

func TestRouteInventoryMountedWhenCoversConditionalAuthPagesAndAPIs(t *testing.T) {
	for _, path := range []string{
		"/server/auth/register",
		"/server/auth/verify/{token}",
		"/server/auth/activate/{token}",
		"/server/auth/invite/user/{token}",
		"/api/{api_version}/server/auth/register",
		"/api/{api_version}/server/auth/verify",
		"/api/{api_version}/server/auth/activate/{token}",
		"/api/{api_version}/server/auth/invite/user/{token}",
	} {
		if got := routeInventoryMountedWhen(path); got != "users.enabled" {
			t.Errorf("routeInventoryMountedWhen(%q) = %q, want users.enabled", path, got)
		}
	}
}

func TestParseMethodedRouteTablesIgnoresFencedAndMethodlessTables(t *testing.T) {
	input := "| Path | Purpose |\n|---|---|\n| `/not-a-route` | descriptive |\n\n```md\n| Method | Path |\n|---|---|\n| GET | `/example` |\n```\n"
	routes, err := parseMethodedRouteTables("AI.md", input)
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 0 {
		t.Fatalf("got routes from descriptive/example tables: %#v", routes)
	}
}

func TestCompareAPIRouteLegsReportsMissingLegs(t *testing.T) {
	all := map[string]bool{"GET /api/{api_version}/items": true}
	if err := compareAPIRouteLegs(all, all, all); err != nil {
		t.Fatalf("matching legs: %v", err)
	}
	tests := []struct {
		name                       string
		openapi, router, inventory map[string]bool
		want                       string
	}{
		{"openapi missing", map[string]bool{}, all, all, "missing from OpenAPI"},
		{"router missing", all, map[string]bool{}, all, "missing from router"},
		{"inventory missing", all, all, map[string]bool{}, "missing from inventory"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := compareAPIRouteLegs(test.openapi, test.router, test.inventory)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestProjectInventoryRowsAreIncludedUnlessDuplicatedByTemplate(t *testing.T) {
	rows := []inventoryRoute{
		{Method: "GET", Path: "/api/v1/complete", File: "IDEA.md"},
		{Method: "POST", Path: "/api/v1/incomplete", File: "IDEA.md"},
		{Method: "GET", Path: "/api/v1/template", File: "AI.md"},
	}
	got := projectInventorySet(rows, map[string]bool{"GET /api/{api_version}/template": true})
	want := map[string]bool{
		"GET /api/{api_version}/complete":    true,
		"POST /api/{api_version}/incomplete": true,
		"GET /api/{api_version}/template":    true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("complete inventory = %#v, want %#v", got, want)
	}
}

func TestIDEAInventoryIncludesSyntacticallyValidIncompleteRows(t *testing.T) {
	input := "### API routes\n| Method | Route | Authentication | Purpose | Request summary | Response summary | GraphQL field |\n|---|---|---|---|---|---|---|\n| GET | `/api/v1/weather` | Public | Read weather | JSON body (application/json) | Successful response; application/json | weather |\n"
	routes, err := parseMethodedRouteTables("IDEA.md", input)
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 1 || routes[0].Method != "GET" || routes[0].Path != "/api/v1/weather" {
		t.Fatalf("parsed IDEA routes = %#v, want the syntactically valid weather row", routes)
	}
}

func TestRouteInventoryConditionalMountAndPublicListingLayers(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "SPEC.md"), []byte("- PART 34: REQUIRED\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	enabled, err := routeInventoryConditionEnabled(root, "users.enabled")
	if err != nil || !enabled {
		t.Fatal("users.enabled should be mounted when PART 34 is required")
	}
	enabled, err = routeInventoryConditionEnabled(root, "feature.disabled")
	if err != nil || enabled {
		t.Fatal("unknown conditional route should not be treated as mounted")
	}
	if !isPublicOpenAPIRoute(Route{Kind: serverroute.KindAPI, Listed: true}) {
		t.Fatal("listed public API route should be included in OpenAPI")
	}
	for _, route := range []Route{
		{Kind: serverroute.KindInternal, Listed: false},
		{Kind: serverroute.KindAPI, Internal: true, Listed: false},
		{Kind: serverroute.KindAPI, Listed: false},
	} {
		if isPublicOpenAPIRoute(route) {
			t.Errorf("internal or unlisted route is public: %+v", route)
		}
	}
}

func TestComparePageRouteLegsKeepsActionsOutOfPageRegistry(t *testing.T) {
	page := "GET /settings"
	action := "POST /settings"
	router := map[string]bool{page: true, action: true}
	inventory := map[string]bool{page: true, action: true}
	if err := comparePageRouteLegs(router, map[string]bool{page: true}, inventory, map[string]bool{page: true}); err != nil {
		t.Fatalf("matching router, page registry, and inventory: %v", err)
	}
	if err := comparePageRouteLegs(router, map[string]bool{page: true, action: true}, inventory, map[string]bool{page: true}); err == nil || !strings.Contains(err.Error(), action) {
		t.Fatalf("action in PageRegistry error = %v", err)
	}
}

func TestReadTemplateRouteInventoryExpandsEnabledScopedAgentBases(t *testing.T) {
	root := t.TempDir()
	ai := "### Scoped Agents API\n\n**OPTIONAL — Included when PART 33 Agent is declared.**\n\n| Scope | Base Route | Token |\n|---|---|---|\n| Admin | `/api/{api_version}/server/{admin_path}/agents` | adm_ |\n| User | `/api/{api_version}/users/agents` | usr_ |\n| Org | `/api/{api_version}/orgs/{slug}/agents` | org_ |\n\n| Endpoint | Method | Description |\n|---|---|---|\n| `{base}/register` | POST | Register agent |\n"
	idea := "# Project\n\nComponent: agent\nPART 34 Multi-User required\nPART 35 not adopted\n"
	if err := os.WriteFile(filepath.Join(root, "AI.md"), []byte(ai), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "IDEA.md"), []byte(idea), 0o600); err != nil {
		t.Fatal(err)
	}
	routes, err := readTemplateRouteInventory(root)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"POST /api/{api_version}/server/{admin_path}/agents/register": true,
		"POST /api/{api_version}/users/agents/register":               true,
	}
	if len(routes) != len(want) {
		t.Fatalf("got %d expanded routes, want %d: %#v", len(routes), len(want), routes)
	}
	for _, route := range routes {
		key := route.Method + " " + route.Path
		if !want[key] {
			t.Errorf("unexpected expanded route %s", key)
		}
		if route.Condition == "" {
			t.Errorf("expanded optional route %s has no condition", key)
		}
	}
}
