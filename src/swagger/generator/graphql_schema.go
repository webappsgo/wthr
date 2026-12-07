package generator

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vektah/gqlparser/v2"
	gqlast "github.com/vektah/gqlparser/v2/ast"
)

type routeInventoryEntry struct {
	Authentication string
	GraphQLField   string
}

func isGraphQLExclusionReason(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if !strings.HasPrefix(value, "- (") || !strings.HasSuffix(value, ")") {
		return false
	}
	reason := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(value, "- ("), ")"))
	switch reason {
	case "binary", "service auth", "internal", "authenticated", "token-gated", "transport", "cookie write", "personalized", "redirect":
		return true
	default:
		return false
	}
}

func inventoryRouteIsPublic(authentication string) bool {
	authentication = strings.ToLower(strings.TrimSpace(authentication))
	return strings.HasPrefix(authentication, "public") || strings.HasPrefix(authentication, "guest preference")
}

func readGraphQLSchema(root string) (*gqlast.Schema, error) {
	path := filepath.Join(root, "src", "graphql", "schema.graphqls")
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read GraphQL schema source: %w", err)
	}
	schema, err := gqlparser.LoadSchema(&gqlast.Source{Name: path, Input: string(contents)})
	if err != nil {
		return nil, fmt.Errorf("parse GraphQL schema source: %w", err)
	}
	return schema, nil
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
	var headers []string
	rows := make(map[string]routeInventoryEntry)
	for _, line := range strings.Split(section[1], "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			continue
		}
		cells := splitInventoryRow(line)
		if len(cells) == 0 {
			continue
		}
		if strings.EqualFold(cells[0], "Method") {
			headers = cells
			continue
		}
		if len(headers) == 0 || len(cells) != len(headers) {
			continue
		}
		values := make(map[string]string, len(headers))
		for index, header := range headers {
			values[strings.ToLower(header)] = cells[index]
		}
		route := strings.Trim(values["route"], "`")
		if !strings.HasPrefix(route, "/api/") && route != "/mcp" {
			continue
		}
		methodCell := strings.NewReplacer(",", "/", " ", "").Replace(values["method"])
		for _, method := range strings.Split(methodCell, "/") {
			if method == "" {
				continue
			}
			rows[strings.ToUpper(method)+" "+normalizeInventoryRoute(route)] = routeInventoryEntry{
				Authentication: values["authentication"],
				GraphQLField:   strings.Trim(values["graphql field"], "`"),
			}
		}
	}
	if len(headers) == 0 {
		return nil, fmt.Errorf("IDEA.md ### API routes has no table")
	}
	fieldColumn := false
	for _, header := range headers {
		if strings.EqualFold(header, "GraphQL field") {
			fieldColumn = true
		}
	}
	if !fieldColumn {
		return nil, fmt.Errorf("IDEA.md ### API routes is missing the GraphQL field column")
	}
	return rows, nil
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
	return route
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
	parameters := make([]map[string]interface{}, 0, len(arguments))
	for _, name := range routePathParams(route.Path) {
		argumentName := lowerCamelArgumentName(name)
		argument := arguments[argumentName]
		if argument == nil {
			return nil, fmt.Errorf("GraphQL Query field is missing required path argument %q", argumentName)
		}
		parameters = append(parameters, graphqlArgumentParameter(argument, name, "path", true))
		delete(arguments, argumentName)
	}
	for name, argument := range arguments {
		parameters = append(parameters, graphqlArgumentParameter(argument, snakeCaseArgumentName(name), "query", false))
		delete(arguments, name)
	}
	sort.Slice(parameters, func(i, j int) bool {
		left := parameters[i]["in"].(string) + ":" + parameters[i]["name"].(string)
		right := parameters[j]["in"].(string) + ":" + parameters[j]["name"].(string)
		return left < right
	})
	return parameters, nil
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

func snakeCaseArgumentName(value string) string {
	var result strings.Builder
	for index, char := range value {
		if char >= 'A' && char <= 'Z' {
			if index > 0 {
				result.WriteByte('_')
			}
			result.WriteRune(char + ('a' - 'A'))
		} else {
			result.WriteRune(char)
		}
	}
	return result.String()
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
		id := operationID(route.Method, route.Path)
		base := operationIDGraphQLField(id)
		baseNames[id] = base
		counts[base]++
	}
	result := make(map[string]string, len(baseNames))
	for id, base := range baseNames {
		if counts[base] > 1 {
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
