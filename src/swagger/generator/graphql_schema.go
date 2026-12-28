package generator

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/vektah/gqlparser/v2"
	gqlast "github.com/vektah/gqlparser/v2/ast"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

type routeInventoryEntry struct {
	Authentication string
	GraphQLField   string
	Purpose        string
	Request        string
	Response       string
}

// GraphQLRouteContract exposes the route metadata needed by GraphQL drift tests.
type GraphQLRouteContract struct {
	Authentication string
	GraphQLField   string
}

// ReadGraphQLRouteInventory returns the merged template and complete IDEA API
// route contracts keyed by normalized method and path.
func ReadGraphQLRouteInventory(root string) (map[string]GraphQLRouteContract, error) {
	entries, err := readRouteInventory(root)
	if err != nil {
		return nil, err
	}
	result := make(map[string]GraphQLRouteContract, len(entries))
	for key, entry := range entries {
		result[key] = GraphQLRouteContract{Authentication: entry.Authentication, GraphQLField: entry.GraphQLField}
	}
	return result, nil
}

func loadGraphQLSchema(root string, routes []Route, inventory map[string]routeInventoryEntry) ([]byte, *gqlast.Schema, error) {
	path := filepath.Join(root, "src", "graphql", "schema.graphqls")
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read GraphQL schema source %s: %w", path, err)
	}
	schema, err := gqlparser.LoadSchema(&gqlast.Source{Name: "schema.graphqls", Input: string(contents)})
	if err != nil {
		return nil, nil, fmt.Errorf("parse GraphQL schema source: %w", err)
	}
	if schema.Query == nil {
		return nil, nil, fmt.Errorf("GraphQL schema source has no Query type")
	}
	if unreachable := unreachableGraphQLTypes(schema); len(unreachable) > 0 {
		return nil, nil, fmt.Errorf("schema.graphqls contains types not reachable from its root operations: %s", strings.Join(unreachable, ", "))
	}
	query := schema.Types[schema.Query.Name]
	fieldNames := graphqlFieldNamesForRoutes(routes, inventory)
	expectedFields := make(map[string]bool)
	for _, route := range routes {
		if route.Method != "GET" {
			continue
		}
		entry, exists := inventory["GET "+normalizeInventoryRoute(route.Path)]
		if !exists || !inventoryRouteIsPublic(entry.Authentication) || strings.HasPrefix(strings.TrimSpace(entry.GraphQLField), "-") {
			continue
		}
		if route.Path == "/api/healthz" {
			if strings.Trim(strings.TrimSpace(entry.GraphQLField), "`") != "health" {
				return nil, nil, fmt.Errorf("IDEA.md GraphQL field for GET %s must be health, got %q", route.Path, entry.GraphQLField)
			}
			continue
		}
		name := fieldNames[routeOperationID(route)]
		if name == "" {
			return nil, nil, fmt.Errorf("public GET %s has no operation-derived GraphQL field", route.Path)
		}
		if strings.Trim(strings.TrimSpace(entry.GraphQLField), "`") != name {
			return nil, nil, fmt.Errorf("IDEA.md GraphQL field for GET %s is %q, want %q from operationId %q", route.Path, entry.GraphQLField, name, routeOperationID(route))
		}
		field := query.Fields.ForName(name)
		if field == nil {
			return nil, nil, fmt.Errorf("schema.graphqls is missing Query.%s for GET %s", name, route.Path)
		}
		if err := validateGraphQLRouteArguments(route, entry, field); err != nil {
			return nil, nil, fmt.Errorf("query.%s for GET %s: %w", name, route.Path, err)
		}
		expectedFields[name] = true
	}
	for _, field := range query.Fields {
		if strings.HasPrefix(field.Name, "__") {
			continue
		}
		if !expectedFields[field.Name] {
			return nil, nil, fmt.Errorf("schema.graphqls Query.%s has no public read route in the canonical route catalog and IDEA.md", field.Name)
		}
	}
	return contents, schema, nil
}

func unreachableGraphQLTypes(schema *gqlast.Schema) []string {
	if schema == nil {
		return nil
	}
	reachable := make(map[string]bool)
	queue := make([]string, 0)
	if schema.Query != nil {
		queue = append(queue, schema.Query.Name)
	}
	if schema.Mutation != nil {
		queue = append(queue, schema.Mutation.Name)
	}
	if schema.Subscription != nil {
		queue = append(queue, schema.Subscription.Name)
	}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if reachable[name] {
			continue
		}
		definition := schema.Types[name]
		if definition == nil {
			continue
		}
		reachable[name] = true
		queue = append(queue, definition.Interfaces...)
		queue = append(queue, definition.Types...)
		for _, field := range definition.Fields {
			queue = append(queue, field.Type.Name())
			for _, argument := range field.Arguments {
				queue = append(queue, argument.Type.Name())
			}
		}
		if definition.Kind == gqlast.Interface {
			for _, candidate := range schema.Types {
				if candidate.Kind != gqlast.Object {
					continue
				}
				for _, implemented := range candidate.Interfaces {
					if implemented == name {
						queue = append(queue, candidate.Name)
						break
					}
				}
			}
		}
	}
	var unreachable []string
	for name, definition := range schema.Types {
		if !definition.BuiltIn && !reachable[name] {
			unreachable = append(unreachable, name)
		}
	}
	sort.Strings(unreachable)
	return unreachable
}

func validateGraphQLRouteArguments(route Route, _ routeInventoryEntry, field *gqlast.FieldDefinition) error {
	expected := make(map[string]string)
	for _, parameter := range routePathParams(route.Path) {
		expected[graphqlName(parameter)] = "String!"
	}
	for _, parameter := range route.QueryParameters {
		typ, err := graphqlTypeForQueryParameter(parameter.Schema)
		if err != nil {
			return fmt.Errorf("route query parameter %q: %w", parameter.Name, err)
		}
		if parameter.Required {
			typ += "!"
		}
		expected[lowerCamelArgumentName(parameter.Name)] = typ
	}
	actual := make(map[string]string, len(field.Arguments))
	for _, argument := range field.Arguments {
		actual[argument.Name] = argument.Type.String()
	}
	for name, typ := range expected {
		if actual[name] != typ {
			return fmt.Errorf("argument %q has type %q, want %q", name, actual[name], typ)
		}
	}
	for name, typ := range actual {
		if _, exists := expected[name]; !exists {
			return fmt.Errorf("unexpected argument %q of type %q", name, typ)
		}
	}
	return nil
}

func isGraphQLExclusionReason(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if !strings.HasPrefix(value, "- (") || !strings.HasSuffix(value, ")") {
		return false
	}
	reason := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(value, "- ("), ")"))
	switch reason {
	case "binary", "service auth", "internal", "authenticated", "token-gated", "transport", "cookie write", "personalized", "redirect", "stateful", "document":
		return true
	default:
		return false
	}
}

func inventoryRouteIsPublic(authentication string) bool {
	authentication = strings.ToLower(strings.TrimSpace(authentication))
	return strings.HasPrefix(authentication, "public") || strings.HasPrefix(authentication, "guest preference")
}

func readRouteInventory(root string) (map[string]routeInventoryEntry, error) {
	path := filepath.Join(root, "IDEA.md")
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read IDEA API routes inventory: %w", err)
	}
	section := strings.SplitN(string(contents), "### API routes", 2)
	if len(section) != 2 {
		return nil, fmt.Errorf("IDEA.md has no ### API routes section")
	}
	section[1] = strings.SplitN(section[1], "\n### ", 2)[0]
	parsedRows, err := parseMethodedRouteTables("IDEA.md", "### API routes\n"+section[1])
	if err != nil {
		return nil, err
	}
	rows := make(map[string]routeInventoryEntry)
	for _, definition := range serverroute.Catalog() {
		route := definition.Route
		switch route.Kind {
		case serverroute.KindAPI:
		case serverroute.KindInternal:
			if route.OperationID == "" {
				continue
			}
		default:
			continue
		}
		entry := routeInventoryEntry{
			Authentication: routeInventoryAuthentication(route.Auth),
			Purpose:        route.Summary,
			Request:        "Typed request documented by the route contract",
			Response:       "Typed response documented by the route contract",
		}
		if route.Binary != "" {
			entry.GraphQLField = "- (Binary)"
		} else if route.Auth != "none" {
			entry.GraphQLField = "- (Authenticated)"
		} else if route.Method == "GET" && route.Listed {
			entry.GraphQLField = templateGraphQLField(route)
		}
		rows[strings.ToUpper(route.Method)+" "+normalizeInventoryRoute(route.Path)] = entry
	}
	var headers []string
	for _, line := range strings.Split(section[1], "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			continue
		}
		cells := splitInventoryRow(line)
		if len(cells) == 0 {
			continue
		}
		normalized := normalizeInventoryHeaders(append([]string(nil), cells...))
		if inventoryHeaderIndex(normalized, "endpoint", "path", "route", "api route") >= 0 && inventoryHeaderIndex(normalized, "method", "methods") >= 0 {
			headers = normalized
			continue
		}
		if len(headers) == 0 || len(cells) != len(headers) {
			continue
		}
		values := make(map[string]string, len(headers))
		for index, header := range headers {
			values[header] = cells[index]
		}
		pathHeader := inventoryHeaderIndex(headers, "endpoint", "path", "route", "api route")
		methodHeader := inventoryHeaderIndex(headers, "method", "methods")
		route := strings.Trim(values[headers[pathHeader]], "`")
		if !strings.HasPrefix(route, "/api/") && route != "/mcp" && route != "/server/auth/oidc/{provider}/backchannel-logout" {
			continue
		}
		methodCell := strings.NewReplacer(",", "/", " ", "").Replace(values[headers[methodHeader]])
		for _, method := range strings.Split(methodCell, "/") {
			if method == "" {
				continue
			}
			request := values["request"]
			if request == "" {
				request = values["request summary"]
			}
			entry := routeInventoryEntry{
				Authentication: values["authentication"],
				GraphQLField:   strings.Trim(values["graphql field"], "`"),
				Purpose:        values["purpose"],
				Request:        request,
				Response:       values["response summary"],
			}
			for _, expanded := range expandEnumeratedPath(route, strings.ToUpper(method)) {
				rows[strings.ToUpper(method)+" "+normalizeInventoryRoute(expanded)] = entry
			}
			rows[strings.ToUpper(method)+" "+normalizeInventoryRoute(route)] = entry
		}
	}
	if len(headers) == 0 && !strings.Contains(strings.ToLower(section[1]), "no project-defined routes") {
		return nil, fmt.Errorf("IDEA.md ### API routes has no table")
	}
	fieldColumn := false
	for _, header := range headers {
		if strings.EqualFold(header, "GraphQL field") {
			fieldColumn = true
		}
	}
	if len(headers) > 0 && !fieldColumn {
		return nil, fmt.Errorf("IDEA.md ### API routes is missing the GraphQL field column")
	}
	for _, row := range parsedRows {
		if !strings.HasPrefix(row.Path, "/api/") && row.Path != "/mcp" && row.Path != "/server/auth/oidc/{provider}/backchannel-logout" {
			continue
		}
		key := row.Method + " " + normalizeInventoryRoute(row.Path)
		if _, ok := rows[key]; !ok {
			return nil, fmt.Errorf("IDEA.md:%d: parsed API route %s is absent from API metadata", row.Line, key)
		}
	}
	return rows, nil
}

func routeInventoryAuthentication(auth string) string {
	switch strings.ToLower(strings.TrimSpace(auth)) {
	case "none":
		return "Public"
	case "service":
		return "Service authentication required"
	case "token":
		return "Bearer token required"
	case "owner":
		return "Signed-in account required"
	default:
		return "Administrator authentication required"
	}
}

func templateGraphQLField(route serverroute.Route) string {
	switch route.Path {
	case "/api/healthz":
		return "health"
	case "/api/autodiscover":
		return "- (Document)"
	case "/api/{api_version}/server/graphql", "/api/graphql":
		return "- (Transport)"
	case "/api/{api_version}/server/swagger", "/api/swagger":
		return "- (Document)"
	case "/api/{api_version}/server/healthz.txt":
		return "- (Transport)"
	case "/api/{api_version}/server/preferences", "/api/{api_version}/server/preferences/sync":
		return "- (Personalized)"
	case "/api/{api_version}/server/preferences/sync/import":
		return "- (Cookie write)"
	case "/api/{api_version}/server/auth/ldap", "/api/{api_version}/server/auth/saml":
		return operationIDGraphQLField(route.OperationID)
	}
	if strings.Contains(route.Path, "/server/auth/") {
		return "- (Stateful)"
	}
	return operationIDGraphQLField(route.OperationID)
}

func splitInventoryRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	for index := range parts {
		parts[index] = strings.TrimSpace(parts[index])
	}
	if len(parts) > 0 && strings.Trim(parts[0], "-:") == "" {
		return nil
	}
	return parts
}

func normalizeInventoryRoute(route string) string {
	route = strings.ReplaceAll(route, "/api/v1/", "/api/{api_version}/")
	route = strings.ReplaceAll(route, "/api/v2/", "/api/{api_version}/")
	route = strings.TrimSuffix(route, "/")
	if route == "/api/v1" || route == "/api/v2" {
		return "/api/{api_version}"
	}
	return regexp.MustCompile(`(/users/tokens/)\{(?:id|token_id)\}(/(?:rotate|delete))$`).ReplaceAllString(route, `${1}{token_id}${2}`)
}

func graphqlOperationDataSchema(schema *gqlast.Schema, fieldName string) (map[string]interface{}, map[string]interface{}, error) {
	if schema == nil || schema.Query == nil {
		return nil, nil, fmt.Errorf("GraphQL schema is required")
	}
	query := schema.Types[schema.Query.Name]
	field := query.Fields.ForName(fieldName)
	if field == nil {
		return nil, nil, fmt.Errorf("GraphQL Query.%s does not exist", fieldName)
	}
	components := make(map[string]interface{})
	rootNames := map[string]bool{}
	if schema.Query != nil {
		rootNames[schema.Query.Name] = true
	}
	if schema.Mutation != nil {
		rootNames[schema.Mutation.Name] = true
	}
	if schema.Subscription != nil {
		rootNames[schema.Subscription.Name] = true
	}
	for name, definition := range schema.Types {
		if definition.BuiltIn || rootNames[name] {
			continue
		}
		component, ok := graphqlDefinitionSchema(schema, definition)
		if ok {
			components[name] = component
		}
	}
	return graphqlTypeSchema(schema, field.Type), components, nil
}

func graphqlDefinitionSchema(schema *gqlast.Schema, definition *gqlast.Definition) (map[string]interface{}, bool) {
	switch definition.Kind {
	case gqlast.Object, gqlast.Interface, gqlast.InputObject:
		properties := make(map[string]interface{}, len(definition.Fields))
		var required []string
		for _, field := range definition.Fields {
			properties[field.Name] = graphqlTypeSchema(schema, field.Type)
			if field.Type.NonNull {
				required = append(required, field.Name)
			}
		}
		result := map[string]interface{}{"type": "object", "properties": properties}
		if len(required) > 0 {
			sort.Strings(required)
			result["required"] = required
		}
		return result, true
	case gqlast.Enum:
		values := make([]string, 0, len(definition.EnumValues))
		for _, value := range definition.EnumValues {
			values = append(values, value.Name)
		}
		return map[string]interface{}{"type": "string", "enum": values}, true
	case gqlast.Union:
		var members []map[string]string
		for _, member := range definition.Types {
			members = append(members, map[string]string{"$ref": "#/components/schemas/" + member})
		}
		return map[string]interface{}{"oneOf": members}, true
	case gqlast.Scalar:
		if definition.Name == "Any" || definition.Name == "Upload" {
			return map[string]interface{}{}, true
		}
		if definition.Name == "Time" {
			return map[string]interface{}{"type": "string", "format": "date-time"}, true
		}
		return map[string]interface{}{"type": "string"}, true
	default:
		return nil, false
	}
}

func graphqlTypeSchema(schema *gqlast.Schema, typ *gqlast.Type) map[string]interface{} {
	if typ.Elem != nil {
		return map[string]interface{}{"type": "array", "items": graphqlTypeSchema(schema, typ.Elem)}
	}
	switch typ.NamedType {
	case "String", "ID":
		return map[string]interface{}{"type": "string"}
	case "Int":
		return map[string]interface{}{"type": "integer", "format": "int32"}
	case "Float":
		return map[string]interface{}{"type": "number", "format": "double"}
	case "Boolean":
		return map[string]interface{}{"type": "boolean"}
	default:
		if schema != nil {
			definition := schema.Types[typ.NamedType]
			if definition != nil && definition.Kind == gqlast.Scalar {
				if typ.NamedType == "Any" || typ.NamedType == "Upload" {
					return map[string]interface{}{}
				}
				if typ.NamedType == "Time" {
					return map[string]interface{}{"type": "string", "format": "date-time"}
				}
				return map[string]interface{}{"type": "string"}
			}
		}
		return map[string]interface{}{"$ref": "#/components/schemas/" + typ.NamedType}
	}
}

func graphqlFieldParameters(route Route, field *gqlast.FieldDefinition) ([]map[string]interface{}, error) {
	arguments := make(map[string]*gqlast.ArgumentDefinition, len(field.Arguments))
	for _, argument := range field.Arguments {
		arguments[argument.Name] = argument
	}
	parameters := make([]map[string]interface{}, 0, len(route.QueryParameters)+len(routePathParams(route.Path)))
	for _, name := range routePathParams(route.Path) {
		argumentName := lowerCamelArgumentName(name)
		argument := arguments[argumentName]
		if argument == nil {
			return nil, fmt.Errorf("GraphQL Query field is missing required path argument %q", argumentName)
		}
		if argument.Type.String() != "String!" {
			return nil, fmt.Errorf("GraphQL path argument %q has type %q, want non-null String", argumentName, argument.Type)
		}
		parameters = append(parameters, graphqlArgumentParameter(argument, name, "path", true))
		delete(arguments, argumentName)
	}
	for _, parameter := range route.QueryParameters {
		argumentName := lowerCamelArgumentName(parameter.Name)
		argument := arguments[argumentName]
		if argument == nil {
			return nil, fmt.Errorf("GraphQL Query field is missing route query argument %q", argumentName)
		}
		queryType, err := graphqlTypeForQueryParameter(parameter.Schema)
		if err != nil {
			return nil, fmt.Errorf("route query parameter %q: %w", parameter.Name, err)
		}
		if parameter.Required {
			queryType += "!"
		}
		if argument.Type.String() != queryType {
			return nil, fmt.Errorf("GraphQL query argument %q has type %q, route metadata requires %q", argumentName, argument.Type, queryType)
		}
		parameters = append(parameters, map[string]interface{}{
			"name": parameter.Name, "in": "query", "description": parameter.Description,
			"required": parameter.Required, "schema": parameter.Schema,
		})
		delete(arguments, argumentName)
	}
	if len(arguments) > 0 {
		for name, argument := range arguments {
			return nil, fmt.Errorf("GraphQL argument %q (%s) has no canonical route query parameter", name, argument.Type)
		}
	}
	sort.Slice(parameters, func(i, j int) bool {
		left := parameters[i]["in"].(string) + ":" + parameters[i]["name"].(string)
		right := parameters[j]["in"].(string) + ":" + parameters[j]["name"].(string)
		return left < right
	})
	return parameters, nil
}

func graphqlTypeForQueryParameter(schema map[string]interface{}) (string, error) {
	if schema == nil {
		return "", fmt.Errorf("schema is missing")
	}
	if schema["x-go-type"] == "number" {
		return "Float", nil
	}
	switch schema["type"] {
	case "string":
		return "String", nil
	case "integer":
		return "Int", nil
	case "number":
		return "Float", nil
	case "boolean":
		return "Boolean", nil
	default:
		return "", fmt.Errorf("unsupported GraphQL query parameter schema type %q", schema["type"])
	}
}

func graphqlArgumentParameter(argument *gqlast.ArgumentDefinition, parameterName, location string, required bool) map[string]interface{} {
	return map[string]interface{}{
		"name":     parameterName,
		"in":       location,
		"required": required || argument.Type.NonNull,
		"schema":   graphqlTypeSchema(nil, argument.Type),
	}
}

func lowerCamelArgumentName(value string) string {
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

func graphqlFieldForName(schema *gqlast.Schema, fieldName string) *gqlast.FieldDefinition {
	if schema == nil || schema.Query == nil {
		return nil
	}
	query := schema.Types[schema.Query.Name]
	return query.Fields.ForName(fieldName)
}

func graphqlFieldNamesForRoutes(routes []Route, inventory map[string]routeInventoryEntry) map[string]string {
	baseNames := make(map[string]string)
	counts := make(map[string]int)
	for _, route := range routes {
		if inventory == nil || route.Method != "GET" {
			continue
		}
		entry, exists := inventory["GET "+normalizeInventoryRoute(route.Path)]
		if !exists || !inventoryRouteIsPublic(entry.Authentication) || strings.HasPrefix(strings.TrimSpace(entry.GraphQLField), "-") {
			continue
		}
		if strings.Contains(strings.ToLower(entry.GraphQLField), "internal") || strings.Contains(route.Path, "/metrics") || strings.Contains(route.Path, "/debug/") || strings.Contains(route.Path, "/tor/") {
			continue
		}
		id := routeOperationID(route)
		base := operationIDGraphQLField(id)
		if route.Path == "/api/{api_version}/server/healthz" || route.Path == "/api/healthz" {
			base = "health"
		}
		baseNames[id] = base
		counts[base]++
	}
	result := make(map[string]string, len(baseNames))
	for id, base := range baseNames {
		if base == "health" {
			result[id] = "health"
		} else if counts[base] > 1 {
			result[id] = strings.ToLower(id[:1]) + id[1:]
		} else {
			result[id] = base
		}
	}
	return result
}

func operationIDGraphQLField(operationID string) string {
	for _, prefix := range []string{"get", "list", "read", "fetch"} {
		if strings.HasPrefix(operationID, prefix) && len(operationID) > len(prefix) {
			return strings.ToLower(operationID[len(prefix):len(prefix)+1]) + operationID[len(prefix)+1:]
		}
	}
	return operationID
}
