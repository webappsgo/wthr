package generator

import (
	"encoding/json"
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestExtractRegisteredAPIRoutes(t *testing.T) {
	root := t.TempDir()
	writeGeneratorSource(t, root, `package main
func setup(r, api, v1, nested Router, dynamic string) {
	r.Mount("/api", api)
	r.Mount("/api", api)
	r.Mount(dynamic, api)
	r.sub.Mount("/api", api)
	unknown.Mount("/api", api)
	r.Mount("/api", getRouter())
	r.Handle("/api/mcp", handler)
	r.Get("/static", handler)
	r.Get()
	ordinary(handler)
	getRouter().Get("/api/not-registered", handler)
	api.Mount("/v1", v1)
	v1.Get("/items/{id:[0-9]+}/", handler)
	v1.Post("/items", handler)
	v1.Put("/items", handler)
	v1.Patch("/items", handler)
	v1.Delete("/items", handler)
	v1.Head("/items", handler)
	v1.Options("/items", handler)
	v1.Get("/items/{id}", handler)
	v1.Handle("/mcp", handler)
	v1.Mount("/nested", nested)
}
func setupNested(nested Router) { nested.Get("/item/{item_id}", handler) }
func registerHealthRoutes(r Router, apiPath string) {
	r.Get(apiPath + "/healthz", handler)
	r.Get(r.GetAPIPath() + "/health", handler)
	r.Use(middleware)
}
func registerMetricsRoutes(r Router, apiPath string) { r.Get(apiPath + "/metrics", handler) }
func registerGraphQLRoutes(r Router, apiPath string) { r.Post(apiPath + "/graphql", handler) }
func registerSwaggerRoutes(r Router, apiPath string) { r.Get(apiPath + "/swagger", handler) }
`)

	routes, err := ExtractRegisteredAPIRoutes(root)
	if err != nil {
		t.Fatalf("ExtractRegisteredAPIRoutes: %v", err)
	}
	want := []Route{
		{Method: "POST", Path: "/api/mcp"},
		{Method: "DELETE", Path: "/api/v1/items"},
		{Method: "HEAD", Path: "/api/v1/items"},
		{Method: "OPTIONS", Path: "/api/v1/items"},
		{Method: "PATCH", Path: "/api/v1/items"},
		{Method: "POST", Path: "/api/v1/items"},
		{Method: "PUT", Path: "/api/v1/items"},
		{Method: "GET", Path: "/api/v1/items/{id}"},
		{Method: "GET", Path: "/api/v1/nested/item/{item_id}"},
		{Method: "POST", Path: "/api/{api_version}/graphql"},
		{Method: "GET", Path: "/api/{api_version}/health"},
		{Method: "GET", Path: "/api/{api_version}/healthz"},
		{Method: "GET", Path: "/api/{api_version}/metrics"},
		{Method: "GET", Path: "/api/{api_version}/swagger"},
	}
	if !reflect.DeepEqual(routes, want) {
		t.Fatalf("routes = %#v, want %#v", routes, want)
	}
}

func TestExtractRegisteredAPIRoutesReportsUnmodeledAndParseErrors(t *testing.T) {
	root := t.TempDir()
	writeGeneratorSource(t, root, `package main
func setup(r, api Router, dynamic string) {
	r.Mount("/api", api)
	api.Get(dynamic, handler)
	api.Route(dynamic, func(child Router) { child.Get("/ok", handler) })
	api.Method("GET", "/items", handler)
	api.HandleFunc("/items", handler)
	api.Handle(dynamic, handler)
}
func registerHealthRoutes(r Router, apiPath string, dynamic string) { r.Get(dynamic, handler) }
`)
	if _, err := ExtractRegisteredAPIRoutes(root); err == nil || !strings.Contains(err.Error(), "unmodeled dynamic router declarations") {
		t.Fatalf("dynamic routes error = %v, want unmodeled router declaration error", err)
	}
	writeGeneratorSource(t, root, `package main
func setup(r Router) { r.Get("/public", handler) }
`)
	if routes, err := ExtractRegisteredAPIRoutes(root); err != nil || len(routes) != 0 {
		t.Fatalf("source without API routes = %#v, %v; want empty routes without error", routes, err)
	}
	writeGeneratorSource(t, root, `package main
func ( {`)
	if _, err := ExtractRegisteredAPIRoutes(root); err == nil || !strings.Contains(err.Error(), "parse router declarations") {
		t.Fatalf("parse error = %v, want wrapped parse error", err)
	}
}

func TestExtractRegisteredAPIRoutesResolvesMainFunctionVariables(t *testing.T) {
	root := t.TempDir()
	writeGeneratorSource(t, root, `package main
func main() {
	r := Router{}
	apiV1 := Router{}
	r.Mount(cfg.GetAPIPath(), apiV1)
	setupAPIPrefix := "/server/" + cfg.GetAdminPath() + "/setup"
	apiV1.Post(setupAPIPrefix + "/totp/setup", handler)
}
`)
	routes, err := ExtractRegisteredAPIRoutes(root)
	if err != nil {
		t.Fatalf("ExtractRegisteredAPIRoutes: %v", err)
	}
	want := []Route{{Method: "POST", Path: "/api/{api_version}/server/{admin_path}/setup/totp/setup"}}
	if !reflect.DeepEqual(routes, want) {
		t.Fatalf("routes = %#v, want %#v", routes, want)
	}
}

func TestGenerateOpenAPIWritesDeterministicArtifact(t *testing.T) {
	root := t.TempDir()
	writeGeneratorSource(t, root, `package main
func setup(r Router) { r.Post("/api/v1/items/{item_id}", handler) }
`)
	writeGraphQLGeneratorFixture(t, root, "| POST | `/api/v1/items/{item_id}` | Bearer token required | Create item | JSON | Item | - (write operation) |", "type Query { placeholder: String }")
	if err := GenerateOpenAPI(root); err != nil {
		t.Fatalf("GenerateOpenAPI: %v", err)
	}
	path := filepath.Join(root, "src", "swagger", "openapi.json")
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated OpenAPI: %v", err)
	}
	var document struct {
		OpenAPI string                                       `json:"openapi"`
		Paths   map[string]map[string]map[string]interface{} `json:"paths"`
	}
	if err := json.Unmarshal(first, &document); err != nil {
		t.Fatalf("decode generated OpenAPI: %v", err)
	}
	if document.OpenAPI != "3.0.3" || document.Paths["/api/v1/items/{item_id}"]["post"]["requestBody"] == nil {
		t.Fatalf("generated OpenAPI missing version or request body: %#v", document)
	}
	if err := GenerateOpenAPI(root); err != nil {
		t.Fatalf("second GenerateOpenAPI: %v", err)
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read second generated OpenAPI: %v", err)
	}
	if string(first) != string(second) {
		t.Fatal("OpenAPI generation was not deterministic")
	}
	if err := GenerateOpenAPI(t.TempDir()); err == nil {
		t.Fatal("GenerateOpenAPI accepted a root without src/main.go")
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove generated artifact: %v", err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatalf("make artifact path a directory: %v", err)
	}
	if err := GenerateOpenAPI(root); err == nil {
		t.Fatal("GenerateOpenAPI ignored an artifact write failure")
	}
}

func TestGenerateOpenAPIUsesGraphQLReadMappingAndResponseSchema(t *testing.T) {
	root := t.TempDir()
	writeGeneratorSource(t, root, `package main
func setup(r Router) { r.Get("/api/v1/items/{id}", handler) }
`)
	writeGraphQLGeneratorFixture(t, root, "| GET | `/api/v1/items/{id}` | Public; optional Bearer identity | Read one item | Path ID and optional limit query | Item | itemsId |", "type Query { itemsId(id: ID!, limit: Int): Item! }\ntype Item { id: ID! name: String! }")
	if err := GenerateOpenAPI(root); err != nil {
		t.Fatalf("GenerateOpenAPI: %v", err)
	}
	contents, err := os.ReadFile(filepath.Join(root, "src", "swagger", "openapi.json"))
	if err != nil {
		t.Fatalf("read generated OpenAPI: %v", err)
	}
	var document map[string]interface{}
	if err := json.Unmarshal(contents, &document); err != nil {
		t.Fatalf("decode generated OpenAPI: %v", err)
	}
	paths := document["paths"].(map[string]interface{})
	path := paths["/api/v1/items/{id}"].(map[string]interface{})
	operation := path["get"].(map[string]interface{})
	if operation["operationId"] != "getItemsId" {
		t.Errorf("operationId = %v, want getItemsId", operation["operationId"])
	}
	parameters := operation["parameters"].([]interface{})
	if len(parameters) != 2 {
		t.Fatalf("parameter count = %d, want id and limit", len(parameters))
	}
	parameterLocations := make(map[string]string, len(parameters))
	for _, item := range parameters {
		parameter := item.(map[string]interface{})
		parameterLocations[parameter["name"].(string)] = parameter["in"].(string)
	}
	if parameterLocations["id"] != "path" || parameterLocations["limit"] != "query" {
		t.Fatalf("parameter locations = %#v, want id:path and limit:query", parameterLocations)
	}
	responses := operation["responses"].(map[string]interface{})
	response := responses["200"].(map[string]interface{})
	content := response["content"].(map[string]interface{})["application/json"].(map[string]interface{})
	schema := content["schema"].(map[string]interface{})
	properties := schema["properties"].(map[string]interface{})
	data := properties["data"].(map[string]interface{})
	if data["$ref"] != "#/components/schemas/Item" {
		t.Errorf("response data schema = %#v, want Item reference", data)
	}
	components := document["components"].(map[string]interface{})["schemas"].(map[string]interface{})
	if _, exists := components["Item"]; !exists {
		t.Error("GraphQL Item object schema was not generated")
	}
}

func TestGraphQLExclusionReasonsFollowAIContract(t *testing.T) {
	tests := []struct {
		value string
		want  bool
	}{
		{value: "- (Binary)", want: true},
		{value: "- (service auth)", want: true},
		{value: "- (Internal)", want: true},
		{value: "- (Authenticated)", want: true},
		{value: "- (Transport)", want: true},
		{value: "- (Cookie write)", want: true},
		{value: "- (Personalized)", want: true},
		{value: "- (Redirect)", want: true},
		{value: "- (legacy)", want: false},
		{value: "-", want: false},
	}
	for _, test := range tests {
		t.Run(test.value, func(t *testing.T) {
			if got := isGraphQLExclusionReason(test.value); got != test.want {
				t.Fatalf("isGraphQLExclusionReason(%q) = %t, want %t", test.value, got, test.want)
			}
		})
	}
}

func TestGenerateAPICandidatesWritesBothSnapshotsWithoutCheckoutMutation(t *testing.T) {
	root := t.TempDir()
	writeGeneratorSource(t, root, `package main
func setup(r Router) { r.Post("/api/v1/items", handler) }
`)
	writeGraphQLGeneratorFixture(t, root, "| POST | `/api/v1/items` | Bearer token required | Create item | JSON | Item | — |", "type Query { placeholder: String }")
	candidateDir := filepath.Join(t.TempDir(), "generated-api")
	if err := GenerateAPICandidates(root, candidateDir); err != nil {
		t.Fatalf("GenerateAPICandidates: %v", err)
	}
	openAPI, err := os.ReadFile(filepath.Join(candidateDir, "openapi.json"))
	if err != nil {
		t.Fatalf("read OpenAPI candidate: %v", err)
	}
	graphQL, err := os.ReadFile(filepath.Join(candidateDir, "schema.graphql"))
	if err != nil {
		t.Fatalf("read GraphQL candidate: %v", err)
	}
	source, err := os.ReadFile(filepath.Join(root, "src", "graphql", "schema.graphqls"))
	if err != nil {
		t.Fatalf("read GraphQL source: %v", err)
	}
	if string(graphQL) != string(source) {
		t.Fatal("GraphQL candidate differs from schema-first source")
	}
	if _, err := os.Stat(filepath.Join(root, "src", "swagger", "openapi.json")); !os.IsNotExist(err) {
		t.Fatalf("candidate generation modified the source snapshot, stat error = %v", err)
	}
	if err := GenerateAPICandidates(root, candidateDir); err != nil {
		t.Fatalf("second GenerateAPICandidates: %v", err)
	}
	secondOpenAPI, err := os.ReadFile(filepath.Join(candidateDir, "openapi.json"))
	if err != nil {
		t.Fatalf("read second OpenAPI candidate: %v", err)
	}
	secondGraphQL, err := os.ReadFile(filepath.Join(candidateDir, "schema.graphql"))
	if err != nil {
		t.Fatalf("read second GraphQL candidate: %v", err)
	}
	if string(openAPI) != string(secondOpenAPI) || string(graphQL) != string(secondGraphQL) {
		t.Fatal("API candidate generation was not deterministic")
	}
}

func TestGeneratorHelpers(t *testing.T) {
	if got, ok := routeReceiverName(astIdent("router")); !ok || got != "router" {
		t.Fatalf("identifier receiver = %q, %t", got, ok)
	}
	if got, ok := routeReceiverName(&ast.SelectorExpr{X: astIdent("request"), Sel: astIdent("Header")}); ok || got != "" {
		t.Fatalf("field receiver = %q, %t; want no router receiver", got, ok)
	}
	if got, ok := routeReceiverName(&ast.CallExpr{Fun: &ast.SelectorExpr{X: astIdent("router"), Sel: astIdent("Subrouter")}}); !ok || got != "router" {
		t.Fatalf("call receiver = %q, %t", got, ok)
	}
	if got, ok := routeReceiverName(&ast.CallExpr{Fun: astIdent("unknown")}); ok || got != "" {
		t.Fatalf("unsupported receiver = %q, %t", got, ok)
	}
	if got, ok := routeExpression(astString("/api"), nil); !ok || got != "/api" {
		t.Fatalf("string route expression = %q, %t", got, ok)
	}
	if got, ok := routeExpression(astIdent("apiPath"), map[string]string{"apiPath": "/api/v1"}); !ok || got != "/api/v1" {
		t.Fatalf("environment route expression = %q, %t", got, ok)
	}
	if got, ok := routeExpression(astCall("GetAdminAPIPath"), nil); !ok || got != "/api/{api_version}/server/{admin_path}" {
		t.Fatalf("admin API route expression = %q, %t", got, ok)
	}
	if got, ok := routeExpression(astCall("GetAdminPath"), nil); !ok || got != "{admin_path}" {
		t.Fatalf("admin route expression = %q, %t", got, ok)
	}
	if _, ok := routeExpression(astCall("UnknownPath"), nil); ok {
		t.Fatal("unknown path helper unexpectedly resolved")
	}
	if _, ok := routeExpression(&ast.BasicLit{Kind: token.INT, Value: "12"}, nil); ok {
		t.Fatal("numeric route expression unexpectedly resolved")
	}
	if got, ok := routeExpression(&ast.BinaryExpr{X: astString("/api"), Op: token.ADD, Y: astString("/v1")}, nil); !ok || got != "/api/v1" {
		t.Fatalf("binary route expression = %q, %t", got, ok)
	}
	if _, ok := routeExpression(astIdent("unknown"), nil); ok {
		t.Fatal("unknown route expression unexpectedly resolved")
	}
	if got := joinRoute("/api/", "//v1/"); got != "/api/v1" {
		t.Fatalf("joinRoute = %q", got)
	}
	if got := routePathParams("/api/{id}/items/{item_id}"); !reflect.DeepEqual(got, []string{"id", "item_id"}) {
		t.Fatalf("routePathParams = %#v", got)
	}
	if got := routePathParams("/api/{unfinished"); len(got) != 0 {
		t.Fatalf("routePathParams accepted an unfinished parameter: %#v", got)
	}
	if got := operationID("GET", "/api/{api_version}/weather-alerts/{alert_id}"); got != "getWeatherAlertsAlertId" {
		t.Fatalf("operation ID = %q, want getWeatherAlertsAlertId", got)
	}
}

func TestOperationIDExcludesAPIPathVersionAndKeepsMethodVerb(t *testing.T) {
	if got := operationID("POST", "/mcp"); got != "postMcpRootAlias" {
		t.Errorf("root MCP alias operation ID = %q, want postMcpRootAlias", got)
	}
	if got := operationID("GET", "/api/healthz"); got != "getHealth" {
		t.Fatalf("health operation ID = %q, want getHealth", got)
	}
	if got := operationID("GET", "/api/{api_version}/weather"); got != "getWeather" {
		t.Fatalf("GET operation ID = %q, want getWeather", got)
	}
	if got := operationID("POST", "/api/{api_version}/weather"); got != "postWeather" {
		t.Fatalf("POST operation ID = %q, want postWeather", got)
	}
	if got := operationID("GET", "/api/{api_version}"); got != "getApi" {
		t.Fatalf("API root operation ID = %q, want getApi", got)
	}
}

func TestMarshalOpenAPIRejectsDuplicateOperationIDs(t *testing.T) {
	if _, err := marshalOpenAPI([]Route{{Method: "GET", Path: "/api/v1/items"}, {Method: "GET", Path: "/api/v1/items"}}); err == nil || !strings.Contains(err.Error(), "duplicate OpenAPI operationId") {
		t.Fatalf("duplicate operation ID error = %v", err)
	}
}

func TestMarshalOpenAPIDescribesQueuedVacuumOperation(t *testing.T) {
	data, err := marshalOpenAPI([]Route{{Method: "POST", Path: "/api/{api_version}/server/{admin_path}/database/vacuum"}})
	if err != nil {
		t.Fatalf("marshalOpenAPI: %v", err)
	}
	var document struct {
		Paths map[string]map[string]map[string]interface{} `json:"paths"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode OpenAPI document: %v", err)
	}
	operation := document.Paths["/api/{api_version}/server/{admin_path}/database/vacuum"]["post"]
	if _, exists := operation["requestBody"]; exists {
		t.Fatal("vacuum operation unexpectedly advertises a request body")
	}
	responses, ok := operation["responses"].(map[string]interface{})
	if !ok {
		t.Fatalf("responses = %#v", operation["responses"])
	}
	for _, status := range []string{"202", "401", "500", "501", "503"} {
		if _, exists := responses[status]; !exists {
			t.Errorf("vacuum operation is missing response %s", status)
		}
	}
	for _, status := range []string{"200", "400"} {
		if _, exists := responses[status]; exists {
			t.Errorf("vacuum operation unexpectedly advertises response %s", status)
		}
	}
}

func TestMarshalOpenAPIDescribesEarthquakeFeedUnavailable(t *testing.T) {
	data, err := marshalOpenAPI([]Route{{Method: "GET", Path: "/api/{api_version}/earthquakes"}})
	if err != nil {
		t.Fatalf("marshalOpenAPI: %v", err)
	}
	var document struct {
		Paths map[string]map[string]map[string]interface{} `json:"paths"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode OpenAPI document: %v", err)
	}
	operation := document.Paths["/api/{api_version}/earthquakes"]["get"]
	responses, ok := operation["responses"].(map[string]interface{})
	if !ok {
		t.Fatalf("responses = %#v", operation["responses"])
	}
	response, ok := responses["503"].(map[string]interface{})
	if !ok {
		t.Fatalf("503 response = %#v, want documented upstream failure", responses["503"])
	}
	if response["description"] != "Earthquake feed is temporarily unavailable" {
		t.Fatalf("503 description = %#v", response["description"])
	}
}

func TestMarshalOpenAPIDescribesClusterJoinVersionConflict(t *testing.T) {
	data, err := marshalOpenAPI([]Route{{Method: "POST", Path: "/api/{api_version}/server/{admin_path}/nodes/join"}})
	if err != nil {
		t.Fatalf("marshalOpenAPI: %v", err)
	}
	var document struct {
		Paths map[string]map[string]map[string]interface{} `json:"paths"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode OpenAPI document: %v", err)
	}
	operation := document.Paths["/api/{api_version}/server/{admin_path}/nodes/join"]["post"]
	responses, ok := operation["responses"].(map[string]interface{})
	if !ok {
		t.Fatalf("responses = %#v", operation["responses"])
	}
	response, ok := responses["409"].(map[string]interface{})
	if !ok {
		t.Fatalf("409 response = %#v, want documented version conflict", responses["409"])
	}
	if response["description"] != "Joining node version does not match this cluster node" {
		t.Fatalf("409 description = %#v", response["description"])
	}
	requestBody := operation["requestBody"].(map[string]interface{})
	content := requestBody["content"].(map[string]interface{})
	jsonContent := content["application/json"].(map[string]interface{})
	schema := jsonContent["schema"].(map[string]interface{})
	required, ok := schema["required"].([]interface{})
	if !ok || !reflect.DeepEqual(required, []interface{}{"version", "hostname"}) {
		t.Fatalf("cluster join required fields = %#v", required)
	}
}

func TestMarshalOpenAPIRequiresSetupBearerToken(t *testing.T) {
	data, err := marshalOpenAPI([]Route{{Method: "POST", Path: "/api/{api_version}/server/{admin_path}/setup/totp/setup"}})
	if err != nil {
		t.Fatalf("marshalOpenAPI: %v", err)
	}
	var document struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode OpenAPI document: %v", err)
	}
	var operation struct {
		Security []map[string][]string `json:"security"`
	}
	if err := json.Unmarshal(document.Paths["/api/{api_version}/server/{admin_path}/setup/totp/setup"]["post"], &operation); err != nil {
		t.Fatalf("decode setup operation: %v", err)
	}
	want := []map[string][]string{{"BearerAuth": {}}}
	if !reflect.DeepEqual(operation.Security, want) {
		t.Fatalf("setup security = %#v, want %#v", operation.Security, want)
	}
}

func writeGeneratorSource(t *testing.T, root, source string) {
	t.Helper()
	mainDir := filepath.Join(root, "src")
	if err := os.MkdirAll(mainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainDir, "main.go"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(mainDir, "swagger"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func writeGraphQLGeneratorFixture(t *testing.T, root, routeRow, schema string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "src", "graphql"), 0o755); err != nil {
		t.Fatalf("create GraphQL fixture directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "graphql", "schema.graphqls"), []byte(schema+"\n"), 0o644); err != nil {
		t.Fatalf("write GraphQL fixture schema: %v", err)
	}
	contents := "# Fixture\n\n### API routes\n\n| Method | Route | Authentication | Purpose | Request summary | Response summary | GraphQL field |\n|--------|-------|----------------|---------|-----------------|------------------|---------------|\n" + routeRow + "\n"
	if err := os.WriteFile(filepath.Join(root, "IDEA.md"), []byte(contents), 0o644); err != nil {
		t.Fatalf("write API route inventory fixture: %v", err)
	}
}

func astIdent(name string) *ast.Ident { return ast.NewIdent(name) }

func astString(value string) *ast.BasicLit {
	return &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(value)}
}

func astCall(method string) *ast.CallExpr {
	return &ast.CallExpr{Fun: &ast.SelectorExpr{X: astIdent("config"), Sel: astIdent(method)}}
}
