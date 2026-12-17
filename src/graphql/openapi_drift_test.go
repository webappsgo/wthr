package graphql

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
)

type openAPIDocument struct {
	Paths      map[string]map[string]openAPIOperation `json:"paths"`
	Components struct {
		Schemas map[string]openAPISchema `json:"schemas"`
	} `json:"components"`
}

type openAPIOperation struct {
	OperationID string                     `json:"operationId"`
	Parameters  []openAPIParameter         `json:"parameters"`
	Responses   map[string]openAPIResponse `json:"responses"`
	Security    []map[string][]string      `json:"security"`
	Internal    bool                       `json:"x-internal"`
}

type openAPIResponse struct {
	Content map[string]openAPIContent `json:"content"`
}

type openAPIContent struct {
	Schema openAPISchema `json:"schema"`
}

type openAPIParameter struct {
	Name     string        `json:"name"`
	In       string        `json:"in"`
	Required bool          `json:"required"`
	Schema   openAPISchema `json:"schema"`
}

type graphQLRouteInventory struct {
	Public bool
	Field  string
}

type openAPISchema struct {
	Type                 string                   `json:"type"`
	Format               string                   `json:"format"`
	GoType               string                   `json:"x-go-type"`
	Items                *openAPISchema           `json:"items"`
	Ref                  string                   `json:"$ref"`
	Properties           map[string]openAPISchema `json:"properties"`
	Required             []string                 `json:"required"`
	AdditionalProperties any                      `json:"additionalProperties"`
}

var pathParameterPattern = regexp.MustCompile(`\{([^{}]+)\}`)

func TestOpenAPIReadOperationsMatchGraphQLQuery(t *testing.T) {
	documentBytes, err := os.ReadFile("../swagger/openapi.json")
	if err != nil {
		t.Fatalf("read OpenAPI snapshot: %v", err)
	}
	var document openAPIDocument
	if err := json.Unmarshal(documentBytes, &document); err != nil {
		t.Fatalf("parse OpenAPI snapshot: %v", err)
	}
	schemaBytes, err := os.ReadFile("schema.graphql")
	if err != nil {
		t.Fatalf("read generated GraphQL schema snapshot: %v", err)
	}
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: "schema.graphql", Input: string(schemaBytes)})
	if err != nil {
		t.Fatalf("parse generated GraphQL schema snapshot: %v", err)
	}
	query := schema.Types["Query"]
	if query == nil {
		t.Fatal("GraphQL schema has no Query type")
	}

	inventory, hasFieldColumn, err := readGraphQLRouteInventory()
	if err != nil {
		t.Fatalf("read IDEA API route inventory: %v", err)
	}
	if !hasFieldColumn {
		t.Fatal("IDEA.md ### API routes inventory must declare a GraphQL field column")
	}
	operations := make(map[string][]string)
	var failures []string
	fieldCollisionCounts := make(map[string]int)
	for path, methods := range document.Paths {
		operation, exists := methods["get"]
		if !exists || !strings.HasPrefix(path, "/api/") || operation.Internal || isBinaryGraphQLRead(operation) || isInternalGraphQLRead(path) {
			continue
		}
		entry, inventoried := inventory["GET "+normalizeInventoryPath(path)]
		if !inventoried || !entry.Public || strings.HasPrefix(entry.Field, "-") || operation.OperationID == "" {
			continue
		}
		if isGraphQLHealthRead(path) {
			continue
		}
		fieldCollisionCounts[graphqlFieldName(operation.OperationID)]++
	}
	for path, methods := range document.Paths {
		for method, operation := range methods {
			if strings.ToUpper(method) != "GET" || !strings.HasPrefix(path, "/api/") || operation.Internal || isBinaryGraphQLRead(operation) || isInternalGraphQLRead(path) {
				continue
			}
			entry, inventoried := inventory["GET "+normalizeInventoryPath(path)]
			if !inventoried {
				failures = append(failures, fmt.Sprintf("GET %s is missing from IDEA.md ### API routes", path))
				continue
			}
			if !entry.Public {
				if !strings.HasPrefix(entry.Field, "-") {
					failures = append(failures, fmt.Sprintf("GET %s is not public but declares GraphQL field %q", path, entry.Field))
				}
				continue
			}
			if strings.HasPrefix(entry.Field, "-") {
				if !validGraphQLExclusionReason(entry.Field) {
					failures = append(failures, fmt.Sprintf("public GET %s omits its GraphQL field without a valid exclusion reason", path))
				}
				continue
			}
			if operation.OperationID == "" {
				t.Errorf("public read %s %s has no operationId", method, path)
				continue
			}
			if isGraphQLHealthRead(path) {
				if entry.Field != "health" {
					failures = append(failures, fmt.Sprintf("public health read GET %s must map to Query.health, got %q", path, entry.Field))
					continue
				}
				// Aliases share the canonical health field. Validate them against
				// the inventory, but compare the schema and response only once.
				if path == "/api/healthz" {
					continue
				}
				operations["health"] = append(operations["health"], method+" "+path)
				continue
			}
			baseFieldName := graphqlFieldName(operation.OperationID)
			fieldName := baseFieldName
			if fieldCollisionCounts[baseFieldName] > 1 {
				fieldName = strings.ToLower(operation.OperationID[:1]) + operation.OperationID[1:]
			}
			if entry.Field != fieldName {
				failures = append(failures, fmt.Sprintf("IDEA.md declares GraphQL field %q for GET %s; operationId %q derives %q", entry.Field, path, operation.OperationID, fieldName))
			}
			operations[fieldName] = append(operations[fieldName], method+" "+path)
		}
	}

	fieldNames := make([]string, 0, len(operations))
	for name := range operations {
		fieldNames = append(fieldNames, name)
	}
	sort.Strings(fieldNames)
	for _, name := range fieldNames {
		routes := operations[name]
		if len(routes) > 1 {
			failures = append(failures, fmt.Sprintf("operationId mapping collision for Query.%s: %s", name, strings.Join(routes, ", ")))
			continue
		}
		field := query.Fields.ForName(name)
		if field == nil {
			failures = append(failures, fmt.Sprintf("%s requires Query.%s", routes[0], name))
			continue
		}
		path := strings.SplitN(routes[0], " ", 2)[1]
		if err := compareGraphQLArguments(field, path, document.Paths[path]["get"].Parameters); err != nil {
			failures = append(failures, fmt.Sprintf("Query.%s for %s: %v", name, routes[0], err))
		}
		if err := compareGraphQLResult(field, document.Paths[path]["get"], document.Components.Schemas); err != nil {
			failures = append(failures, fmt.Sprintf("Query.%s for %s: %v", name, routes[0], err))
		}
	}
	for _, field := range query.Fields {
		if strings.HasPrefix(field.Name, "__") {
			continue
		}
		if _, exists := operations[field.Name]; !exists {
			failures = append(failures, fmt.Sprintf("Query.%s has no public read operation", field.Name))
		}
	}
	openAPIReadRoutes := make(map[string]bool)
	for path, methods := range document.Paths {
		if _, exists := methods["get"]; exists {
			openAPIReadRoutes["GET "+normalizeInventoryPath(path)] = true
		}
	}
	for route, entry := range inventory {
		path := strings.TrimPrefix(route, "GET ")
		if !entry.Public || strings.HasPrefix(entry.Field, "-") || isInternalGraphQLRead(path) || !strings.HasPrefix(path, "/api/") {
			continue
		}
		if !openAPIReadRoutes["GET "+normalizeInventoryPath(path)] {
			failures = append(failures, fmt.Sprintf("public read %s is declared in IDEA.md but missing from OpenAPI", path))
		}
	}

	if len(failures) > 0 {
		sort.Strings(failures)
		t.Fatalf("OpenAPI to GraphQL read drift:\n - %s", strings.Join(failures, "\n - "))
	}
}

func isGraphQLHealthRead(path string) bool {
	return path == "/api/healthz" || path == "/api/{api_version}/server/healthz"
}

func isBinaryGraphQLRead(operation openAPIOperation) bool {
	for _, response := range operation.Responses {
		for _, content := range response.Content {
			if content.Schema.Format == "binary" || content.Schema.Type == "file" {
				return true
			}
		}
	}
	return false
}

func isInternalGraphQLRead(path string) bool {
	return strings.Contains(path, "/metrics") || strings.Contains(path, "/debug") || strings.Contains(path, "/tor/control")
}

func validGraphQLExclusionReason(value string) bool {
	lower := strings.ToLower(value)
	for _, reason := range []string{"binary", "service auth", "internal", "authenticated", "token-gated", "transport", "cookie write", "personalized", "redirect", "stateful", "document"} {
		if strings.Contains(lower, reason) {
			return true
		}
	}
	return false
}

func readGraphQLRouteInventory() (map[string]graphQLRouteInventory, bool, error) {
	contents, err := os.ReadFile("../../IDEA.md")
	if err != nil {
		return nil, false, err
	}
	section := strings.SplitN(string(contents), "### API routes", 2)
	if len(section) != 2 {
		return nil, false, fmt.Errorf("IDEA.md has no ### API routes section")
	}
	section[1] = strings.SplitN(section[1], "\n### ", 2)[0]
	var headers []string
	rows := make(map[string]graphQLRouteInventory)
	hasFieldColumn := false
	for _, line := range strings.Split(section[1], "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			continue
		}
		cells := splitMarkdownTableRow(line)
		if len(cells) == 0 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(cells[0]), "Method") {
			headers = cells
			for _, header := range headers {
				if strings.EqualFold(strings.TrimSpace(header), "GraphQL field") {
					hasFieldColumn = true
				}
			}
			continue
		}
		if len(headers) == 0 || len(cells) != len(headers) || !strings.HasPrefix(strings.TrimSpace(cells[0]), "GET") {
			continue
		}
		values := make(map[string]string, len(headers))
		for i, header := range headers {
			values[strings.ToLower(strings.TrimSpace(header))] = strings.TrimSpace(cells[i])
		}
		route := strings.Trim(strings.TrimSpace(values["route"]), "`")
		if !strings.HasPrefix(route, "/api/") {
			continue
		}
		auth := strings.ToLower(values["authentication"])
		field := strings.Trim(strings.TrimSpace(values["graphql field"]), "`")
		rows["GET "+normalizeInventoryPath(route)] = graphQLRouteInventory{
			Public: (strings.HasPrefix(auth, "public") || strings.HasPrefix(auth, "guest preference")) && !strings.Contains(auth, "service"),
			Field:  field,
		}
	}
	return rows, hasFieldColumn, nil
}

func splitMarkdownTableRow(line string) []string {
	trimmed := strings.TrimSpace(line)
	trimmed = strings.TrimPrefix(trimmed, "|")
	trimmed = strings.TrimSuffix(trimmed, "|")
	parts := strings.Split(trimmed, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	if len(parts) > 0 && strings.Trim(parts[0], "-:") == "" {
		return nil
	}
	return parts
}

func normalizeInventoryPath(path string) string {
	path = strings.ReplaceAll(path, "/api/v1/", "/api/{api_version}/")
	path = strings.ReplaceAll(path, "/api/v2/", "/api/{api_version}/")
	path = strings.TrimSuffix(path, "/")
	if path == "/api/v1" || path == "/api/v2" {
		return "/api/{api_version}"
	}
	return path
}

func graphqlFieldName(operationID string) string {
	parts := strings.Split(operationID, "_")
	base := parts[0]
	for _, prefix := range []string{"get", "list", "read", "fetch"} {
		if strings.HasPrefix(base, prefix) && len(base) > len(prefix) {
			base = strings.ToLower(base[len(prefix):len(prefix)+1]) + base[len(prefix)+1:]
			break
		}
	}
	for _, part := range parts[1:] {
		if part != "" {
			base += strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return base
}

func compareGraphQLArguments(field *ast.FieldDefinition, path string, parameters []openAPIParameter) error {
	expected := make(map[string]string)
	for _, match := range pathParameterPattern.FindAllStringSubmatch(path, -1) {
		expected[lowerCamelGraphQLArgument(match[1])] = "String!"
	}
	for _, parameter := range parameters {
		if parameter.In != "path" && parameter.In != "query" {
			continue
		}
		typeName := graphQLTypeName(parameter.Schema)
		if parameter.Required || parameter.In == "path" {
			typeName += "!"
		}
		expected[lowerCamelGraphQLArgument(parameter.Name)] = typeName
	}
	actual := make(map[string]string, len(field.Arguments))
	for _, argument := range field.Arguments {
		actual[argument.Name] = argument.Type.String()
	}
	for name, want := range expected {
		if got, exists := actual[name]; !exists || got != want {
			return fmt.Errorf("argument %q = %q, want %q", name, got, want)
		}
	}
	for name := range actual {
		if _, exists := expected[name]; !exists {
			return fmt.Errorf("unexpected argument %q", name)
		}
	}
	return nil
}

func lowerCamelGraphQLArgument(value string) string {
	parts := strings.FieldsFunc(value, func(r rune) bool { return r == '_' || r == '-' })
	if len(parts) == 0 {
		return value
	}
	result := strings.ToLower(parts[0][:1]) + parts[0][1:]
	for _, part := range parts[1:] {
		if part != "" {
			result += strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return result
}

func compareGraphQLResult(field *ast.FieldDefinition, operation openAPIOperation, components map[string]openAPISchema) error {
	response, exists := operation.Responses["200"]
	if !exists {
		return fmt.Errorf("missing 200 response schema")
	}
	content, exists := response.Content["application/json"]
	if !exists {
		return fmt.Errorf("missing application/json response schema")
	}
	data, exists := content.Schema.Properties["data"]
	if !exists {
		return fmt.Errorf("200 response schema has no data property")
	}
	want := graphqlResultTypeSchema(field.Type)
	if data.Ref != "" {
		name := data.Ref[strings.LastIndex(data.Ref, "/")+1:]
		if _, exists := components[name]; !exists {
			return fmt.Errorf("data references missing component %q", name)
		}
		if want.Ref != data.Ref {
			return fmt.Errorf("response data schema references %q, want %q", data.Ref, want.Ref)
		}
		return nil
	}
	if field.Type.NamedType == "Any" {
		return fmt.Errorf("GraphQL result uses untyped Any scalar")
	}
	if !compatibleOpenAPISchema(want, data) {
		return fmt.Errorf("response data schema = %#v, want GraphQL-derived %#v", data, want)
	}
	return nil
}

func graphqlResultTypeSchema(typ *ast.Type) openAPISchema {
	if typ.Elem != nil {
		item := graphqlResultTypeSchema(typ.Elem)
		return openAPISchema{Type: "array", Items: &item}
	}
	switch typ.NamedType {
	case "String", "ID", "Time":
		return openAPISchema{Type: "string"}
	case "Int":
		return openAPISchema{Type: "integer"}
	case "Float":
		return openAPISchema{Type: "number"}
	case "Boolean":
		return openAPISchema{Type: "boolean"}
	case "Any", "Upload":
		return openAPISchema{}
	default:
		return openAPISchema{Ref: "#/components/schemas/" + typ.NamedType}
	}
}

func compatibleOpenAPISchema(want, got openAPISchema) bool {
	if want.Ref != "" {
		return want.Ref == got.Ref
	}
	if want.Type != got.Type {
		return false
	}
	if want.Items == nil {
		return got.Items == nil
	}
	return got.Items != nil && compatibleOpenAPISchema(*want.Items, *got.Items)
}

func graphQLTypeName(schema openAPISchema) string {
	if schema.GoType == "number" {
		return "Float"
	}
	if schema.Ref != "" {
		name := schema.Ref[strings.LastIndex(schema.Ref, "/")+1:]
		return name
	}
	switch schema.Type {
	case "integer":
		return "Int"
	case "number":
		return "Float"
	case "boolean":
		return "Boolean"
	case "array":
		if schema.Items == nil {
			return "[Any]"
		}
		return "[" + graphQLTypeName(*schema.Items) + "]"
	default:
		return "String"
	}
}
