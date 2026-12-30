package generator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2"
	gqlast "github.com/vektah/gqlparser/v2/ast"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func TestExtractRegisteredAPIRoutesUsesCanonicalCatalog(t *testing.T) {
	routes, err := ExtractRegisteredAPIRoutes("ignored")
	if err != nil {
		t.Fatalf("ExtractRegisteredAPIRoutes: %v", err)
	}
	if len(routes) == 0 {
		t.Fatal("canonical API route catalog is empty")
	}
	for _, route := range routes {
		if route.Kind == serverroute.KindInternal {
			if !route.Internal {
				t.Errorf("internal catalog route is not marked internal: %+v", route)
			}
			continue
		}
		if route.Kind != serverroute.KindAPI || route.OperationID == "" || route.Summary == "" {
			t.Errorf("incomplete catalog route: %+v", route)
		}
	}
}

func TestUnreachableGraphQLTypesAreRejected(t *testing.T) {
	schema, err := gqlparser.LoadSchema(&gqlast.Source{
		Name:  "schema.graphqls",
		Input: "type Query { health: String }\ntype Orphan { value: String }\n",
	})
	if err != nil {
		t.Fatalf("parse GraphQL schema fixture: %v", err)
	}
	if got := unreachableGraphQLTypes(schema); !reflect.DeepEqual(got, []string{"Orphan"}) {
		t.Fatalf("unreachableGraphQLTypes() = %#v, want [Orphan]", got)
	}
}

func TestCatalogOpenAPIRoutesExcludesInternalAndUnlistedOperations(t *testing.T) {
	for _, route := range catalogOpenAPIRoutes() {
		if route.Internal || route.Kind == serverroute.KindInternal || !route.Listed {
			t.Errorf("public OpenAPI route includes internal or unlisted operation: %s %s", route.Method, route.Path)
		}
	}
	for _, route := range catalogAPIRouteInventory() {
		if route.Kind != serverroute.KindInternal && !route.Internal && route.Listed {
			continue
		}
		for _, listed := range catalogOpenAPIRoutes() {
			if route.Method == listed.Method && route.Path == listed.Path {
				t.Errorf("non-public catalog route %s %s appears in OpenAPI inventory", route.Method, route.Path)
			}
		}
	}
}

func TestOpenAPIDescribesMultipleRouteResponseMediaTypes(t *testing.T) {
	data, err := marshalOpenAPI([]Route{{
		Method: "GET", Kind: serverroute.KindAPI, Path: "/api/v1/server/admin/metrics/export",
		OperationID: "exportMetrics", Summary: "Export metrics", Auth: "operator",
		Response:           serverroute.AdminMetricsExportResponse{},
		ResponseMediaTypes: []string{"text/plain", "application/openmetrics-text"},
		QueryParameters:    []serverroute.QueryParameter{{Name: "format", Description: "Output representation", Schema: map[string]interface{}{"type": "string", "enum": []string{"prometheus", "openmetrics", "json"}}}},
	}})
	if err != nil {
		t.Fatalf("marshalOpenAPI: %v", err)
	}
	var document map[string]interface{}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode OpenAPI: %v", err)
	}
	paths := document["paths"].(map[string]interface{})
	operation := paths["/api/v1/server/admin/metrics/export"].(map[string]interface{})["get"].(map[string]interface{})
	responses := operation["responses"].(map[string]interface{})
	content := responses["200"].(map[string]interface{})["content"].(map[string]interface{})
	for _, mediaType := range []string{"application/json", "text/plain", "application/openmetrics-text"} {
		if _, exists := content[mediaType]; !exists {
			t.Errorf("response content omits %s", mediaType)
		}
	}
	for _, mediaType := range []string{"text/plain", "application/openmetrics-text"} {
		schema := content[mediaType].(map[string]interface{})["schema"].(map[string]interface{})
		if schema["type"] != "string" || schema["format"] == "binary" {
			t.Errorf("%s schema = %#v, want a text string", mediaType, schema)
		}
	}
	parameters := operation["parameters"].([]interface{})
	if len(parameters) != 1 || parameters[0].(map[string]interface{})["name"] != "format" {
		t.Errorf("query parameters = %#v, want format", parameters)
	}
}

func TestOpenAPI204ResponseHasNoContentSchema(t *testing.T) {
	data, err := marshalOpenAPI([]Route{{
		Method: "DELETE", Kind: serverroute.KindAPI, Path: "/api/v1/server/tokens/{id}",
		OperationID: "revokeToken", Summary: "Revoke a token", Auth: "operator",
		ResponseStatus: 204,
	}})
	if err != nil {
		t.Fatalf("marshalOpenAPI: %v", err)
	}
	var document map[string]interface{}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode OpenAPI: %v", err)
	}
	paths := document["paths"].(map[string]interface{})
	operation := paths["/api/v1/server/tokens/{id}"].(map[string]interface{})["delete"].(map[string]interface{})
	responses := operation["responses"].(map[string]interface{})
	response, exists := responses["204"].(map[string]interface{})
	if !exists {
		t.Fatalf("responses omit 204: %#v", responses)
	}
	if _, hasContent := response["content"]; hasContent {
		t.Fatalf("204 response has content: %#v", response)
	}
	if _, hasDefault200 := responses["200"]; hasDefault200 {
		t.Fatalf("204 operation also declares default 200: %#v", responses)
	}
}

func TestOpenAPISuccessResponseEnvelopeExceptions(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		binary     string
		status     int
		wantBare   bool
		wantBinary bool
	}{
		{name: "standard JSON payload", path: "/api/{api_version}/items", status: 200},
		{name: "health payload", path: "/api/{api_version}/server/healthz", status: 200, wantBare: true},
		{name: "GraphQL transport", path: "/api/{api_version}/server/graphql", status: 200, wantBare: true},
		{name: "MCP transport", path: "/api/{api_version}/server/mcp", status: 200, wantBare: true},
		{name: "binary payload", path: "/api/{api_version}/cli", status: 200, binary: "application/octet-stream", wantBare: true, wantBinary: true},
		{name: "text payload", path: "/api/{api_version}/server/healthz.txt", status: 200, wantBare: true},
		{name: "no content", path: "/api/{api_version}/items/{id}", status: 204, wantBare: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data, err := marshalOpenAPI([]Route{{
				Method: "GET", Kind: serverroute.KindAPI, Path: test.path, OperationID: "readPayload",
				Summary: "Read payload", Auth: "none", Response: generatorTestItem{},
				ResponseStatus: test.status, Binary: test.binary,
			}})
			if err != nil {
				t.Fatalf("marshalOpenAPI: %v", err)
			}
			var document map[string]interface{}
			if err := json.Unmarshal(data, &document); err != nil {
				t.Fatalf("decode OpenAPI: %v", err)
			}
			operation := document["paths"].(map[string]interface{})[test.path].(map[string]interface{})["get"].(map[string]interface{})
			response := operation["responses"].(map[string]interface{})[strconv.Itoa(test.status)].(map[string]interface{})
			if test.status == 204 {
				if _, exists := response["content"]; exists {
					t.Fatalf("204 response has content: %#v", response)
				}
				return
			}
			content := response["content"].(map[string]interface{})
			mediaType := "application/json"
			if test.binary != "" {
				mediaType = test.binary
			} else if strings.HasSuffix(test.path, ".txt") {
				mediaType = "text/plain"
			}
			payload := content[mediaType].(map[string]interface{})["schema"].(map[string]interface{})
			if test.wantBinary {
				if payload["format"] != "binary" {
					t.Fatalf("binary response schema = %#v", payload)
				}
				return
			}
			if mediaType == "text/plain" {
				if payload["type"] != "string" {
					t.Fatalf("text response schema = %#v", payload)
				}
				return
			}
			properties, _ := payload["properties"].(map[string]interface{})
			_, hasEnvelope := properties["data"]
			if hasEnvelope == test.wantBare {
				t.Fatalf("response envelope presence = %v, want bare=%v; schema=%#v", hasEnvelope, test.wantBare, payload)
			}
		})
	}
}

func TestOpenAPIDescribesStreamRoutes(t *testing.T) {
	for _, test := range []struct {
		name      string
		path      string
		stream    string
		status    string
		mediaType string
	}{
		{name: "server sent events", path: "/api/v1/server/logs/stream", stream: "text/event-stream", status: "200", mediaType: "text/event-stream"},
		{name: "websocket", path: "/api/v1/users/notifications/ws", stream: "websocket", status: "101"},
	} {
		t.Run(test.name, func(t *testing.T) {
			data, err := marshalOpenAPI([]Route{{
				Method: "GET", Kind: serverroute.KindAPI, Path: test.path,
				OperationID: "streamOperation", Summary: "Open stream", Auth: "operator", Stream: test.stream,
			}})
			if err != nil {
				t.Fatalf("marshalOpenAPI: %v", err)
			}
			var document map[string]interface{}
			if err := json.Unmarshal(data, &document); err != nil {
				t.Fatalf("decode OpenAPI: %v", err)
			}
			paths := document["paths"].(map[string]interface{})
			operation := paths[test.path].(map[string]interface{})["get"].(map[string]interface{})
			responses := operation["responses"].(map[string]interface{})
			response, exists := responses[test.status].(map[string]interface{})
			if !exists {
				t.Fatalf("responses omit stream status %s: %#v", test.status, responses)
			}
			if test.mediaType != "" {
				content := response["content"].(map[string]interface{})
				if _, exists := content[test.mediaType]; !exists {
					t.Errorf("response content omits %s", test.mediaType)
				}
			} else if _, hasContent := response["content"]; hasContent {
				t.Errorf("protocol upgrade response has content: %#v", response)
			}
		})
	}
}

func TestGenerateOpenAPIWritesDeterministicArtifact(t *testing.T) {
	root := t.TempDir()
	writeGeneratorSource(t, root, `package main
func setup(r Router) { r.Post("/api/v1/items/{item_id}", handler) }
`)
	writeGraphQLGeneratorFixture(t, root, "| POST | `/api/v1/items/{item_id}` | Bearer token required | Create item | JSON | Item | - (write operation) |")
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
	if document.OpenAPI != "3.0.3" || document.Paths["/api/{api_version}"]["get"] == nil {
		t.Fatalf("generated OpenAPI missing versioned API root: %#v", document)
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

func TestOpenAPIUsesIDEAAndHandlerAnnotations(t *testing.T) {
	root := t.TempDir()
	handlerDir := filepath.Join(root, "src", "server", "handler")
	if err := os.MkdirAll(handlerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	annotations := `package handler
// @Summary Create item
// @Description Creates an item after validating its fields.
// @Tags Items
// @Param item_id path string true "Item ID"
// @Param body body object true "Item fields"
// @Success 201 {object} map[string]interface{} "Created item"
// @Failure 422 {object} map[string]interface{} "Invalid item"
// @Router /api/v1/items/{item_id} [post]
func CreateItem() {}
`
	if err := os.WriteFile(filepath.Join(handlerDir, "items.go"), []byte(annotations), 0o600); err != nil {
		t.Fatal(err)
	}
	writeGraphQLGeneratorFixture(t, root, "| POST | `/api/v1/items/{item_id}` | Bearer token required | Create an item | JSON object with item fields | Created item or validation error | - (write operation) |")
	inventory, err := readRouteInventory(root)
	if err != nil {
		t.Fatal(err)
	}
	operations, err := readSwaggerAnnotations(root)
	if err != nil {
		t.Fatal(err)
	}
	data, err := marshalOpenAPIWithMetadata([]Route{{Method: "POST", Path: "/api/{api_version}/items/{item_id}", Summary: "Create an item", Auth: "bearer"}}, nil, inventory, operations)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Paths      map[string]map[string]map[string]interface{} `json:"paths"`
		Components struct {
			Schemas map[string]map[string]interface{} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	operation := document.Paths["/api/{api_version}/items/{item_id}"]["post"]
	if operation["summary"] != "Create item" || operation["description"] != "Creates an item after validating its fields." {
		t.Fatalf("operation metadata = %#v", operation)
	}
	if _, ok := operation["requestBody"]; !ok {
		t.Fatal("annotated request body is missing")
	}
	parameters, ok := operation["parameters"].([]interface{})
	if !ok || len(parameters) != 2 {
		t.Fatalf("annotated parameters = %#v", operation["parameters"])
	}
	responses := operation["responses"].(map[string]interface{})
	if responses["201"] == nil || responses["422"] == nil {
		t.Fatalf("annotated response contracts missing: %#v", responses)
	}
	tags, ok := operation["tags"].([]interface{})
	if !ok || len(tags) != 1 || tags[0] != "Items" {
		t.Fatalf("annotated tags = %#v", operation["tags"])
	}
}

func TestSwaggerAnnotationParametersUseProjectBooleanValues(t *testing.T) {
	root := t.TempDir()
	handlerDir := filepath.Join(root, "src", "server", "handler")
	if err := os.MkdirAll(handlerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	annotations := `package handler
// @Param enabled query boolean yes "Enable feature"
// @Router /api/v1/items [get]
func ListItems() {}
`
	if err := os.WriteFile(filepath.Join(handlerDir, "items.go"), []byte(annotations), 0o600); err != nil {
		t.Fatal(err)
	}

	operations, err := readSwaggerAnnotations(root)
	if err != nil {
		t.Fatalf("readSwaggerAnnotations: %v", err)
	}
	parameters := operations["GET /api/{api_version}/items"].Parameters
	if len(parameters) != 1 || parameters[0]["required"] != true {
		t.Fatalf("annotation parameters = %#v, want required=true using project boolean values", parameters)
	}
}

func TestGenerateOpenAPIOmitsRequestBodyWhenInventoryDeclaresNone(t *testing.T) {
	path := "/api/v1/users/reauthenticate/passkey/challenge"
	contents, err := marshalOpenAPI([]Route{{Method: "POST", Kind: serverroute.KindAPI, Path: path, Summary: "Issue passkey reauthentication challenge", Auth: "user"}})
	if err != nil {
		t.Fatalf("marshalOpenAPI: %v", err)
	}
	var document struct {
		Paths      map[string]map[string]map[string]interface{} `json:"paths"`
		Components struct {
			Schemas map[string]map[string]interface{} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(contents, &document); err != nil {
		t.Fatalf("decode generated OpenAPI: %v", err)
	}
	if _, exists := document.Paths[path]["post"]["requestBody"]; exists {
		t.Fatal("generated OpenAPI advertises a body for the no-body route")
	}
}

func TestGenerateOpenAPIDoesNotNestSuccessEnvelopeResponse(t *testing.T) {
	path := "/api/v1/users/security/sessions"
	contents, err := marshalOpenAPI([]Route{{
		Method: "GET", Kind: serverroute.KindAPI, Path: path,
		OperationID: "getUserSessions", Summary: "List user sessions", Auth: "owner",
		Response: serverroute.UserSessionsResponse{},
	}})
	if err != nil {
		t.Fatalf("marshalOpenAPI: %v", err)
	}
	var document map[string]interface{}
	if err := json.Unmarshal(contents, &document); err != nil {
		t.Fatalf("decode generated OpenAPI: %v", err)
	}
	paths := document["paths"].(map[string]interface{})
	operation := paths[path].(map[string]interface{})["get"].(map[string]interface{})
	responses := operation["responses"].(map[string]interface{})
	schema := responses["200"].(map[string]interface{})["content"].(map[string]interface{})["application/json"].(map[string]interface{})["schema"].(map[string]interface{})
	if schema["$ref"] != "#/components/schemas/UserSessionsResponse" {
		t.Fatalf("success envelope response schema = %#v, want a direct component reference", schema)
	}
	components := document["components"].(map[string]interface{})["schemas"].(map[string]interface{})
	properties := components["UserSessionsResponse"].(map[string]interface{})["properties"].(map[string]interface{})
	if data := properties["data"].(map[string]interface{}); data["type"] != "array" {
		t.Fatalf("success envelope data schema = %#v, want an array", data)
	}
	if _, exists := properties["pagination"]; !exists {
		t.Fatal("success envelope schema is missing pagination")
	}
}

func TestGenerateOpenAPIUsesGraphQLReadMappingAndResponseSchema(t *testing.T) {
	schema, err := gqlparser.LoadSchema(&gqlast.Source{Name: "test.graphql", Input: "type Query { itemsId(apiVersion: String!, id: String!, limit: Int): Item! }\ntype Item { id: String! name: String! }"})
	if err != nil {
		t.Fatal(err)
	}
	contents, err := marshalOpenAPIWithGraphQL([]Route{{Method: "GET", Kind: serverroute.KindAPI, Path: "/api/{api_version}/items/{id}", OperationID: "getItemsId", Summary: "Read one item", Auth: "none", Listed: true, Response: generatorTestItem{}, QueryParameters: []serverroute.QueryParameter{{Name: "limit", Schema: map[string]interface{}{"type": "integer"}}}}}, schema, map[string]routeInventoryEntry{
		"GET /api/{api_version}/items/{id}": {Authentication: "Public; optional Bearer identity", GraphQLField: "itemsId", Request: "Arguments: limit: Int"},
	})
	if err != nil {
		t.Fatalf("marshalOpenAPIWithGraphQL: %v", err)
	}
	var document map[string]interface{}
	if err := json.Unmarshal(contents, &document); err != nil {
		t.Fatalf("decode generated OpenAPI: %v", err)
	}
	paths := document["paths"].(map[string]interface{})
	path := paths["/api/{api_version}/items/{id}"].(map[string]interface{})
	operation := path["get"].(map[string]interface{})
	if operation["operationId"] != "getItemsId" {
		t.Errorf("operationId = %v, want getItemsId", operation["operationId"])
	}
	parameters := operation["parameters"].([]interface{})
	if len(parameters) != 3 {
		t.Fatalf("parameter count = %d, want api_version, id and limit", len(parameters))
	}
	parameterLocations := make(map[string]string, len(parameters))
	for _, item := range parameters {
		parameter := item.(map[string]interface{})
		parameterLocations[parameter["name"].(string)] = parameter["in"].(string)
	}
	if parameterLocations["api_version"] != "path" || parameterLocations["id"] != "path" || parameterLocations["limit"] != "query" {
		t.Fatalf("parameter locations = %#v, want api_version:path, id:path and limit:query", parameterLocations)
	}
	responses := operation["responses"].(map[string]interface{})
	response := responses["200"].(map[string]interface{})
	content := response["content"].(map[string]interface{})["application/json"].(map[string]interface{})
	responseSchema := content["schema"].(map[string]interface{})
	properties := responseSchema["properties"].(map[string]interface{})
	data := properties["data"].(map[string]interface{})
	if data["$ref"] != "#/components/schemas/Item" {
		t.Errorf("response data schema = %#v, want Item reference", data)
	}
	components := document["components"].(map[string]interface{})["schemas"].(map[string]interface{})
	if _, exists := components["Item"]; !exists {
		t.Error("GraphQL Item object schema was not generated")
	}
}

func TestGraphQLQueryParametersMapWireNamesToSDLArguments(t *testing.T) {
	schema, err := gqlparser.LoadSchema(&gqlast.Source{
		Name:  "test.graphql",
		Input: "type Query { weather(apiVersion: String!, cityId: Int): Item! }\ntype Item { id: String! }",
	})
	if err != nil {
		t.Fatal(err)
	}
	field := schema.Query.Fields.ForName("weather")
	parameters, err := graphqlFieldParameters(Route{
		Path: "/api/{api_version}/weather",
		QueryParameters: []serverroute.QueryParameter{{
			Name: "city_id", Schema: map[string]interface{}{"type": "integer"},
		}},
	}, field)
	if err != nil {
		t.Fatalf("graphqlFieldParameters: %v", err)
	}
	if len(parameters) != 2 {
		t.Fatalf("parameters = %#v, want api_version path and city_id query", parameters)
	}
	query := parameters[1]
	if query["in"] != "query" || query["name"] != "city_id" {
		t.Fatalf("query parameter = %#v, want wire name city_id", query)
	}
}

type generatorTestItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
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
		{value: "- (Stateful)", want: true},
		{value: "- (Document)", want: true},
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
	writeGraphQLGeneratorFixture(t, root, "| POST | `/api/v1/items` | Bearer token required | Create item | JSON | Item | — |")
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
	source, err := os.ReadFile(filepath.Join("..", "..", "..", "src", "graphql", "schema.graphqls"))
	if err != nil {
		t.Fatalf("read authoritative GraphQL schema source: %v", err)
	}
	if string(graphQL) != string(source) {
		t.Fatal("GraphQL candidate differs from the authoritative schema source")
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
	if got := normalizeAPIRoute("/api//v1/items/{id:[0-9]+}/"); got != "/api/v1/items/{id}" {
		t.Fatalf("normalizeAPIRoute = %q", got)
	}
	if got := routePathParams("/api/{id}/items/{item_id}"); !reflect.DeepEqual(got, []string{"id", "item_id"}) {
		t.Fatalf("routePathParams = %#v", got)
	}
	if got := routePathParams("/api/{unfinished"); len(got) != 0 {
		t.Fatalf("routePathParams accepted an unfinished parameter: %#v", got)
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

func TestTemplateGraphQLFieldUsesCanonicalHealthAlias(t *testing.T) {
	if got := templateGraphQLField(Route{Path: "/api/healthz", OperationID: "getHealthAlias"}); got != "health" {
		t.Fatalf("health alias GraphQL field = %q, want health", got)
	}
}

func TestTemplateGraphQLFieldIncludesPublicAuthProviderLists(t *testing.T) {
	tests := []struct {
		path        string
		operationID string
		want        string
	}{
		{path: "/api/{api_version}/server/auth/ldap", operationID: "listLDAPProviders", want: "lDAPProviders"},
		{path: "/api/{api_version}/server/auth/saml", operationID: "getServerAuthSaml", want: "serverAuthSaml"},
		{path: "/api/{api_version}/server/auth/oidc/{provider}", operationID: "startOIDCLogin", want: "- (Stateful)"},
	}
	for _, test := range tests {
		if got := templateGraphQLField(Route{Path: test.path, OperationID: test.operationID}); got != test.want {
			t.Errorf("templateGraphQLField(%s) = %q, want %q", test.path, got, test.want)
		}
	}
}

func TestMarshalOpenAPIRejectsDuplicateOperationIDs(t *testing.T) {
	if _, err := marshalOpenAPI([]Route{{Method: "GET", Path: "/api/v1/items", Summary: "List items"}, {Method: "GET", Path: "/api/v1/items", Summary: "List items"}}); err == nil || !strings.Contains(err.Error(), "duplicate OpenAPI operationId") {
		t.Fatalf("duplicate operation ID error = %v", err)
	}
}

func TestMarshalOpenAPIDescribesQueuedVacuumOperation(t *testing.T) {
	data, err := marshalOpenAPI([]Route{{Method: "POST", Path: "/api/{api_version}/server/{admin_path}/database/vacuum", Summary: "Queue database vacuum", Auth: "operator"}})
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
	for _, status := range []string{"202", "401", "409", "500", "503"} {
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
	data, err := marshalOpenAPI([]Route{{Method: "GET", Path: "/api/{api_version}/earthquakes", Summary: "Read earthquakes", Auth: "none"}})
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
	data, err := marshalOpenAPI([]Route{{Method: "POST", Path: "/api/{api_version}/server/{admin_path}/nodes/join", Summary: "Join cluster", Auth: "none", Request: serverroute.ClusterJoinRequest{}}})
	if err != nil {
		t.Fatalf("marshalOpenAPI: %v", err)
	}
	var document struct {
		Paths      map[string]map[string]map[string]interface{} `json:"paths"`
		Components struct {
			Schemas map[string]map[string]interface{} `json:"schemas"`
		} `json:"components"`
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
	requestSchema := jsonContent["schema"].(map[string]interface{})
	if requestSchema["$ref"] != "#/components/schemas/ClusterJoinRequest" {
		t.Fatalf("cluster join request schema = %#v", requestSchema)
	}
	schema := document.Components.Schemas["ClusterJoinRequest"]
	required, ok := schema["required"].([]interface{})
	if !ok || !reflect.DeepEqual(required, []interface{}{"token", "version", "hostname"}) {
		t.Fatalf("cluster join required fields = %#v", required)
	}
}

func TestOpenAPIOmitsBearerSecurityForOneShotLinkRoutes(t *testing.T) {
	path := "/api/{api_version}/server/auth/invite/user/{token}"
	data, err := marshalOpenAPIWithGraphQL([]Route{{
		Method: "POST", Kind: serverroute.KindAPI, Path: path,
		OperationID: "acceptUserInvite", Summary: "Accept user invitation", Auth: "none",
	}}, nil, map[string]routeInventoryEntry{
		"POST " + path: {Authentication: "One-time invitation token"},
	})
	if err != nil {
		t.Fatalf("marshalOpenAPIWithGraphQL: %v", err)
	}
	var document struct {
		Paths map[string]map[string]map[string]interface{} `json:"paths"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode OpenAPI document: %v", err)
	}
	operation := document.Paths[path]["post"]
	if _, exists := operation["security"]; exists {
		t.Fatalf("one-time token operation has bearer security: %#v", operation["security"])
	}
}

func TestOpenAPIOmitsBearerSecurityForSignedProtocolRoutes(t *testing.T) {
	path := "/server/auth/oidc/{provider}/backchannel-logout"
	data, err := marshalOpenAPI([]Route{{
		Method: "POST", Kind: serverroute.KindAPI, Path: path,
		OperationID: "postOIDCBackchannelLogout", Summary: "Process OIDC logout", Auth: "signed", Listed: true,
	}})
	if err != nil {
		t.Fatalf("marshalOpenAPI: %v", err)
	}
	var document struct {
		Paths map[string]map[string]map[string]interface{} `json:"paths"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode OpenAPI document: %v", err)
	}
	operation := document.Paths[path]["post"]
	if _, exists := operation["security"]; exists {
		t.Fatalf("signed protocol operation has bearer security: %#v", operation["security"])
	}
}

func TestMarshalOpenAPIRequiresSetupBearerToken(t *testing.T) {
	data, err := marshalOpenAPI([]Route{{Method: "POST", Path: "/api/{api_version}/server/{admin_path}/setup/totp/setup", Summary: "Set up TOTP", Auth: "none"}})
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

func writeGraphQLGeneratorFixture(t *testing.T, root, routeRow string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "src", "graphql"), 0o755); err != nil {
		t.Fatalf("create GraphQL fixture directory: %v", err)
	}
	schema, err := os.ReadFile(filepath.Join("..", "..", "..", "src", "graphql", "schema.graphqls"))
	if err != nil {
		t.Fatalf("read authoritative GraphQL schema source: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "graphql", "schema.graphqls"), schema, 0o644); err != nil {
		t.Fatalf("write GraphQL schema source fixture: %v", err)
	}
	contents, err := os.ReadFile(filepath.Join("..", "..", "..", "IDEA.md"))
	if err != nil {
		t.Fatalf("read canonical IDEA route inventory: %v", err)
	}
	text := string(contents)
	section := strings.Index(text, "### API routes")
	if section < 0 {
		t.Fatal("canonical IDEA.md has no API routes inventory")
	}
	end := strings.Index(text[section+len("### API routes"):], "\n### ")
	if end < 0 {
		t.Fatal("canonical IDEA.md API routes inventory has no closing heading")
	}
	insert := section + len("### API routes") + end
	text = text[:insert] + "\n\n| Method | Route | Authentication | Purpose | Request summary | Response summary | GraphQL field |\n|--------|-------|----------------|---------|-----------------|------------------|---------------|\n" + routeRow + "\n" + text[insert:]
	if err := os.WriteFile(filepath.Join(root, "IDEA.md"), []byte(text), 0o644); err != nil {
		t.Fatalf("write API route inventory fixture: %v", err)
	}
}
