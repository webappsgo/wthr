package generator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	gqlast "github.com/vektah/gqlparser/v2/ast"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

// Route is the canonical route contract consumed by the API generator.
type Route = serverroute.Route

var apiVersionSegmentPattern = regexp.MustCompile(`^v[0-9]+$`)

func normalizeAPIRoute(path string) string {
	path = regexp.MustCompile(`/+`).ReplaceAllString(path, "/")
	path = regexp.MustCompile(`\{([^}:]+):[^}]+\}`).ReplaceAllString(path, `{$1}`)
	if len(path) > 1 {
		path = strings.TrimSuffix(path, "/")
	}
	return path
}

// GenerateOpenAPI writes the deterministic OpenAPI artifact used by the server.
func GenerateOpenAPI(root string) error {
	data, _, err := generateAPISnapshots(root)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, "src", "swagger", "openapi.json"), data, 0644)
}

// GenerateAPICandidates writes deterministic OpenAPI and GraphQL candidates
// into the supplied generated-api directory without modifying source snapshots.
func GenerateAPICandidates(root, outputDir string) error {
	if strings.TrimSpace(outputDir) == "" {
		return fmt.Errorf("candidate output directory is required")
	}
	openAPI, graphQL, err := generateAPISnapshots(root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(outputDir, 0o700); err != nil {
		return fmt.Errorf("create API candidate directory: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outputDir, "openapi.json"), openAPI, 0o644); err != nil {
		return fmt.Errorf("write OpenAPI candidate: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outputDir, "schema.graphql"), graphQL, 0o644); err != nil {
		return fmt.Errorf("write GraphQL candidate: %w", err)
	}
	return nil
}

func generateAPISnapshots(root string) ([]byte, []byte, error) {
	routes := catalogOpenAPIRoutes()
	graphQLRoutes := catalogAPIRoutes()
	inventory, err := readRouteInventory(root)
	if err != nil {
		return nil, nil, err
	}
	graphQL, schema, err := loadGraphQLSchema(root, graphQLRoutes, inventory)
	if err != nil {
		return nil, nil, err
	}
	annotations, err := readSwaggerAnnotations(root)
	if err != nil {
		return nil, nil, err
	}
	data, err := marshalOpenAPIWithMetadata(routes, schema, inventory, annotations)
	if err != nil {
		return nil, nil, err
	}
	return data, graphQL, nil
}

func catalogAPIRoutes() []Route {
	var routes []Route
	for _, candidate := range catalogAPIRouteInventory() {
		if candidate.Internal || !candidate.Listed || candidate.Auth == "operator" || candidate.Auth == "service" {
			continue
		}
		routes = append(routes, candidate)
	}
	return routes
}

func catalogOpenAPIRoutes() []Route {
	var routes []Route
	for _, candidate := range catalogAPIRouteInventory() {
		if !isPublicOpenAPIRoute(candidate) {
			continue
		}
		routes = append(routes, candidate)
	}
	return routes
}

func isPublicOpenAPIRoute(route Route) bool {
	return route.Kind == serverroute.KindAPI && !route.Internal && route.Listed
}

func catalogAPIRouteInventory() []Route {
	var routes []Route
	for _, definition := range serverroute.Catalog() {
		candidate := definition.Route
		if candidate.Kind == serverroute.KindAPI || candidate.Kind == serverroute.KindInternal && candidate.OperationID != "" {
			routes = append(routes, candidate)
		}
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].Path == routes[j].Path {
			return routes[i].Method < routes[j].Method
		}
		return routes[i].Path < routes[j].Path
	})
	return routes
}

func modelSchema(model any, components map[string]interface{}) map[string]interface{} {
	return reflectModelSchema(reflect.TypeOf(model), components, make(map[reflect.Type]bool))
}

func isSuccessEnvelopeModel(model any) bool {
	typ := reflect.TypeOf(model)
	for typ != nil && typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ == nil || typ.Kind() != reflect.Struct {
		return false
	}
	hasOK := false
	hasData := false
	for index := 0; index < typ.NumField(); index++ {
		field := typ.Field(index)
		if field.PkgPath != "" {
			continue
		}
		name := strings.Split(field.Tag.Get("json"), ",")[0]
		hasOK = hasOK || name == "ok" && field.Type.Kind() == reflect.Bool
		hasData = hasData || name == "data"
	}
	return hasOK && hasData
}

func isBareResponseRoute(path string) bool {
	if path == "/api/{api_version}/server/healthz" || path == "/api/healthz" || path == "/api/{api_version}/server/healthz.txt" {
		return true
	}
	if path == "/api/{api_version}/server/graphql" || path == "/api/graphql" || path == "/api/{api_version}/server/mcp" || path == "/api/mcp" || path == "/mcp" {
		return true
	}
	return false
}

func reflectModelSchema(typ reflect.Type, components map[string]interface{}, visiting map[reflect.Type]bool) map[string]interface{} {
	if typ == reflect.TypeOf(json.RawMessage{}) {
		return map[string]interface{}{}
	}
	for typ != nil && typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ == nil {
		return map[string]interface{}{}
	}
	if typ.Kind() == reflect.Interface {
		return map[string]interface{}{}
	}
	switch typ.Kind() {
	case reflect.Struct:
		if typ.PkgPath() == "github.com/webappsgo/wthr/src/server/route" && typ.Name() == "GeoJSONCoordinate" {
			name := typ.Name()
			if _, exists := components[name]; !exists && !visiting[typ] {
				visiting[typ] = true
				components[name] = map[string]interface{}{"oneOf": []interface{}{
					map[string]interface{}{"type": "number"},
					map[string]interface{}{"type": "array", "items": map[string]interface{}{"$ref": "#/components/schemas/GeoJSONCoordinate"}},
				}}
				delete(visiting, typ)
			}
			return map[string]interface{}{"$ref": "#/components/schemas/" + name}
		}
		name := typ.Name()
		if name == "" {
			return reflectStructSchema(typ, components, visiting)
		}
		if _, exists := components[name]; !exists && !visiting[typ] {
			visiting[typ] = true
			components[name] = reflectStructSchema(typ, components, visiting)
			delete(visiting, typ)
		}
		return map[string]interface{}{"$ref": "#/components/schemas/" + name}
	case reflect.String:
		return map[string]interface{}{"type": "string"}
	case reflect.Bool:
		return map[string]interface{}{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32:
		return map[string]interface{}{"type": "integer"}
	case reflect.Int64, reflect.Uint64:
		return map[string]interface{}{"type": "integer", "format": "int64"}
	case reflect.Float32:
		return map[string]interface{}{"type": "number", "format": "float"}
	case reflect.Float64:
		return map[string]interface{}{"type": "number", "format": "double"}
	case reflect.Slice, reflect.Array:
		return map[string]interface{}{"type": "array", "items": reflectModelSchema(typ.Elem(), components, visiting)}
	case reflect.Map:
		return map[string]interface{}{"type": "object", "additionalProperties": reflectModelSchema(typ.Elem(), components, visiting)}
	default:
		return map[string]interface{}{}
	}
}

func reflectStructSchema(typ reflect.Type, components map[string]interface{}, visiting map[reflect.Type]bool) map[string]interface{} {
	properties := make(map[string]interface{})
	var required []string
	for index := 0; index < typ.NumField(); index++ {
		field := typ.Field(index)
		if field.PkgPath != "" {
			continue
		}
		jsonName := strings.Split(field.Tag.Get("json"), ",")[0]
		if jsonName == "-" {
			continue
		}
		if jsonName == "" {
			jsonName = field.Name
		}
		properties[jsonName] = reflectModelSchema(field.Type, components, visiting)
		if maxLength, err := strconv.Atoi(field.Tag.Get("maxLength")); err == nil && maxLength > 0 {
			properties[jsonName].(map[string]interface{})["maxLength"] = maxLength
		}
		if !strings.Contains(field.Tag.Get("json"), "omitempty") {
			required = append(required, jsonName)
		}
	}
	schema := map[string]interface{}{"type": "object", "properties": properties}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func marshalOpenAPI(routes []Route) ([]byte, error) {
	return marshalOpenAPIWithGraphQL(routes, nil, nil)
}

func marshalOpenAPIWithGraphQL(routes []Route, graphSchema *gqlast.Schema, inventory map[string]routeInventoryEntry) ([]byte, error) {
	return marshalOpenAPIWithMetadata(routes, graphSchema, inventory, nil)
}

func marshalOpenAPIWithMetadata(routes []Route, graphSchema *gqlast.Schema, inventory map[string]routeInventoryEntry, annotations map[string]annotatedOperation) ([]byte, error) {
	paths := make(map[string]map[string]interface{})
	operationIDs := make(map[string]string, len(routes))
	components := map[string]interface{}{
		"APIResponse": map[string]interface{}{"type": "object", "required": []string{"ok", "data"}, "properties": map[string]interface{}{"ok": map[string]interface{}{"type": "boolean", "enum": []bool{true}}, "data": map[string]interface{}{}, "message": map[string]string{"type": "string"}}},
		"APIError":    map[string]interface{}{"type": "object", "required": []string{"ok", "error", "message"}, "properties": map[string]interface{}{"ok": map[string]interface{}{"type": "boolean", "enum": []bool{false}}, "error": map[string]string{"type": "string"}, "message": map[string]string{"type": "string"}, "details": map[string]interface{}{}}},
	}
	graphQLFieldNames := graphqlFieldNamesForRoutes(routes, inventory)
	for _, route := range routes {
		entry := routeInventoryEntry{}
		annotation := annotatedOperation{}
		if inventory != nil {
			var exists bool
			entry, exists = inventory[strings.ToUpper(route.Method)+" "+normalizeInventoryRoute(route.Path)]
			if !exists {
				return nil, fmt.Errorf("IDEA.md API route inventory is missing %s %s", route.Method, route.Path)
			}
			if strings.Contains(strings.ToLower(entry.GraphQLField), "internal") {
				continue
			}
		}
		if annotations != nil {
			annotation = annotations[strings.ToUpper(route.Method)+" "+normalizeInventoryRoute(route.Path)]
		}
		pathItem := paths[route.Path]
		if pathItem == nil {
			pathItem = map[string]interface{}{}
			paths[route.Path] = pathItem
		}
		id := routeOperationID(route)
		if previous, exists := operationIDs[id]; exists {
			return nil, fmt.Errorf("duplicate OpenAPI operationId %q for %s and %s", id, previous, route.Method+" "+route.Path)
		}
		operationIDs[id] = route.Method + " " + route.Path
		security := []map[string][]string{{}, {"BearerAuth": {}}}
		var graphField *gqlast.FieldDefinition
		var graphFieldName string
		oneShotToken := false
		if inventory != nil {
			authentication := strings.ToLower(entry.Authentication)
			oneShotToken = strings.Contains(authentication, "one-time") || strings.Contains(authentication, "one-shot") || strings.Contains(authentication, "single-use")
		}
		if strings.HasPrefix(route.Path, "/api/") && strings.Contains(route.Path, "/server/auth/") && strings.Contains(route.Path, "{token}") {
			oneShotToken = true
		}
		if route.Auth != "none" {
			security = []map[string][]string{{"BearerAuth": {}}}
		}
		if inventory != nil {
			if route.Method == "GET" && route.Auth == "none" && route.Listed {
				if !strings.HasPrefix(strings.TrimSpace(entry.GraphQLField), "-") {
					if route.Path == "/api/healthz" {
						if strings.Trim(entry.GraphQLField, "`") != "health" {
							return nil, fmt.Errorf("IDEA.md GraphQL field for GET %s must be health, got %q", route.Path, entry.GraphQLField)
						}
					} else {
						graphFieldName = graphQLFieldNames[id]
						graphField = graphqlFieldForName(graphSchema, graphFieldName)
						if entry.GraphQLField == "" || entry.GraphQLField != graphFieldName {
							return nil, fmt.Errorf("IDEA.md GraphQL field for GET %s is %q, want %q from operationId %q", route.Path, entry.GraphQLField, graphFieldName, id)
						}
						if graphField == nil {
							return nil, fmt.Errorf("GraphQL Query.%s for GET %s does not exist", graphFieldName, route.Path)
						}
					}
				} else if !isGraphQLExclusionReason(entry.GraphQLField) {
					return nil, fmt.Errorf("public GET %s may omit GraphQL only with a recognized inventory exclusion reason", route.Path)
				}
			}
		}
		if isSetupAPIRoute(route.Path) {
			security = []map[string][]string{{"BearerAuth": {}}}
		}
		summary := route.Summary
		if summary == "" {
			return nil, fmt.Errorf("API route %s %s has no route-summary metadata", route.Method, route.Path)
		}
		description := route.Summary
		if annotation.Summary != "" {
			summary = annotation.Summary
		}
		if annotation.Description != "" {
			description = annotation.Description
		}
		responseStatus := route.ResponseStatus
		if responseStatus == 0 {
			responseStatus = 200
		}
		if route.Stream == "websocket" {
			responseStatus = 101
		}
		responseKey := strconv.Itoa(responseStatus)
		successResponse := map[string]interface{}{"description": "Successful response", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIResponse"}}}}
		if responseStatus == 204 {
			successResponse = map[string]interface{}{"description": "No content"}
		}
		if route.Stream == "websocket" {
			successResponse = map[string]interface{}{"description": "WebSocket protocol upgrade"}
		}
		if route.Stream == "text/event-stream" {
			successResponse = map[string]interface{}{"description": "Server-sent event stream", "content": map[string]interface{}{"text/event-stream": map[string]interface{}{"schema": map[string]interface{}{"type": "string"}}}}
		}
		operation := map[string]interface{}{
			"operationId": id,
			"summary":     summary,
			"description": description,
			"responses": map[string]interface{}{
				responseKey: successResponse,
				"400":       map[string]interface{}{"description": "Invalid request", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}},
				"401":       map[string]interface{}{"description": "Authentication required", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}},
				"500":       map[string]interface{}{"description": "Server error", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}},
			},
			"security": security,
		}
		if oneShotToken {
			delete(operation, "security")
		}
		if route.Auth == "signed" {
			delete(operation, "security")
		}
		if route.Binary != "" {
			responses := operation["responses"].(map[string]interface{})
			response := responses[responseKey].(map[string]interface{})
			mediaType := strings.Split(route.Binary, ",")[0]
			response["content"] = map[string]interface{}{strings.TrimSpace(mediaType): map[string]interface{}{"schema": map[string]interface{}{"type": "string", "format": "binary"}}}
		}
		if route.Request != nil {
			requestSchema := modelSchema(route.Request, components)
			requestMediaType := route.RequestMediaType
			if requestMediaType == "" {
				requestMediaType = "application/json"
			}
			operation["requestBody"] = map[string]interface{}{
				"required": true,
				"content":  map[string]interface{}{requestMediaType: map[string]interface{}{"schema": requestSchema}},
			}
		}
		if route.Response != nil && responseStatus != 204 {
			responses := operation["responses"].(map[string]interface{})
			response := responses[responseKey].(map[string]interface{})
			content := response["content"].(map[string]interface{})
			if route.Binary == "" {
				mediaType := "application/json"
				if strings.HasSuffix(route.Path, ".txt") {
					mediaType = "text/plain"
					delete(content, "application/json")
				}
				if isBareResponseRoute(route.Path) || isSuccessEnvelopeModel(route.Response) || strings.HasSuffix(route.Path, ".txt") {
					schema := modelSchema(route.Response, components)
					if strings.HasSuffix(route.Path, ".txt") {
						schema = map[string]interface{}{"type": "string"}
					}
					content[mediaType] = map[string]interface{}{"schema": schema}
				} else {
					jsonContent := content[mediaType].(map[string]interface{})
					jsonContent["schema"] = map[string]interface{}{
						"type": "object", "required": []string{"ok", "data"},
						"properties": map[string]interface{}{
							"ok":      map[string]string{"type": "boolean"},
							"data":    modelSchema(route.Response, components),
							"message": map[string]string{"type": "string"},
						},
					}
				}
			}
		}
		if len(route.ResponseMediaTypes) > 0 {
			content := operation["responses"].(map[string]interface{})[responseKey].(map[string]interface{})["content"].(map[string]interface{})
			for _, mediaType := range route.ResponseMediaTypes {
				content[mediaType] = map[string]interface{}{"schema": map[string]interface{}{"type": "string"}}
			}
		}
		if route.MountedWhen != "" {
			operation["x-mounted-when"] = route.MountedWhen
		}
		if route.OperationID == "postOIDCBackchannelLogout" {
			responses := operation["responses"].(map[string]interface{})
			delete(responses, "401")
			delete(responses, "500")
			for status, description := range map[string]string{
				"400": "Invalid logout token or replayed jti", "404": "Provider is unavailable or back-channel logout is disabled",
				"413": "Request body exceeds 8 KiB", "415": "Content-Type must be application/x-www-form-urlencoded",
				"503": "Shared replay cache or session store is unavailable",
			} {
				responses[status] = map[string]interface{}{
					"description": description,
					"content":     map[string]interface{}{"application/json": map[string]interface{}{"schema": modelSchema(route.ErrorResponse, components)}},
				}
			}
		}
		if route.Method == "GET" && route.Path == "/api/{api_version}/earthquakes" {
			responses := operation["responses"].(map[string]interface{})
			responses["503"] = map[string]interface{}{"description": "Earthquake feed is temporarily unavailable", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}}
		}
		if route.Method == "POST" && strings.HasSuffix(route.Path, "/nodes/join") {
			responses := operation["responses"].(map[string]interface{})
			responses["409"] = map[string]interface{}{"description": "Joining node version does not match this cluster node", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}}
		}
		if graphField != nil {
			parameters, err := graphqlFieldParameters(route, graphField)
			if err != nil {
				return nil, fmt.Errorf("GET %s GraphQL parameter mapping: %w", route.Path, err)
			}
			if len(parameters) > 0 {
				operation["parameters"] = parameters
			}
			dataSchema, graphComponents, err := graphqlOperationDataSchema(graphSchema, graphFieldName)
			if err != nil {
				return nil, fmt.Errorf("GET %s GraphQL response mapping: %w", route.Path, err)
			}
			for name, value := range graphComponents {
				components[name] = value
			}
			responses := operation["responses"].(map[string]interface{})
			response := responses["200"].(map[string]interface{})
			content := response["content"].(map[string]interface{})
			jsonContent := content["application/json"].(map[string]interface{})
			jsonContent["schema"] = map[string]interface{}{
				"type": "object", "required": []string{"ok", "data"},
				"properties": map[string]interface{}{
					"ok": map[string]string{"type": "boolean"}, "data": dataSchema,
					"message": map[string]string{"type": "string"},
				},
			}
		}
		maintenanceVacuum := route.Method == "POST" && route.Path == "/api/{api_version}/server/{admin_path}/database/vacuum"
		if maintenanceVacuum {
			operation["summary"] = "Queue SQLite database vacuum maintenance"
			operation["description"] = "Queues database_vacuum for local SQLite databases. The operation runs asynchronously in the maintenance scheduler."
			operation["responses"] = map[string]interface{}{
				"202": map[string]interface{}{"description": "Maintenance task accepted", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIResponse"}}}},
				"401": map[string]interface{}{"description": "Authentication required", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}},
				"500": map[string]interface{}{"description": "Server error", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}},
				"409": map[string]interface{}{"description": "SQLite-only operation requested for a remote database", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}},
				"503": map[string]interface{}{"description": "Maintenance task could not be scheduled", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}},
			}
		}
		if graphField == nil {
			parameters := []map[string]interface{}{}
			for _, name := range routePathParams(route.Path) {
				parameters = append(parameters, map[string]interface{}{"name": name, "in": "path", "required": true, "schema": map[string]string{"type": "string"}})
			}
			for _, parameter := range route.QueryParameters {
				parameters = append(parameters, map[string]interface{}{"name": parameter.Name, "in": "query", "description": parameter.Description, "required": parameter.Required, "schema": parameter.Schema})
			}
			if len(parameters) > 0 {
				operation["parameters"] = parameters
			}
		}
		if route.Request != nil && (route.Method == "POST" || route.Method == "PUT" || route.Method == "PATCH") {
			requestMediaType := route.RequestMediaType
			if requestMediaType == "" {
				requestMediaType = "application/json"
			}
			operation["requestBody"] = map[string]interface{}{
				"required": true,
				"content":  map[string]interface{}{requestMediaType: map[string]interface{}{"schema": modelSchema(route.Request, components)}},
			}
		}
		if len(annotation.Tags) > 0 {
			operation["tags"] = annotation.Tags
		}
		if len(annotation.Parameters) > 0 {
			parameters, _ := operation["parameters"].([]map[string]interface{})
			known := make(map[string]bool, len(parameters))
			for _, parameter := range parameters {
				known[fmt.Sprint(parameter["in"], "\x00", parameter["name"])] = true
			}
			for _, parameter := range annotation.Parameters {
				key := fmt.Sprint(parameter["in"], "\x00", parameter["name"])
				if !known[key] {
					parameters = append(parameters, parameter)
					known[key] = true
				}
			}
			if len(parameters) > 0 {
				operation["parameters"] = parameters
			}
		}
		if annotation.RequestBody != nil {
			operation["requestBody"] = annotation.RequestBody
		}
		if len(annotation.Responses) > 0 {
			responses := operation["responses"].(map[string]interface{})
			for status, response := range annotation.Responses {
				if existing, ok := responses[status].(map[string]interface{}); ok {
					if annotated, ok := response.(map[string]interface{}); ok && annotated["description"] != "" {
						existing["description"] = annotated["description"]
					}
					continue
				}
				if statusCode, err := strconv.Atoi(status); err == nil && statusCode >= 200 && statusCode < 300 && statusCode != 204 && route.Binary == "" && !isBareResponseRoute(route.Path) {
					if annotated, ok := response.(map[string]interface{}); ok {
						if content, ok := annotated["content"].(map[string]interface{}); ok {
							if media, ok := content["application/json"].(map[string]interface{}); ok {
								if dataSchema, ok := media["schema"]; ok {
									media["schema"] = map[string]interface{}{"type": "object", "required": []string{"ok", "data"}, "properties": map[string]interface{}{"ok": map[string]interface{}{"type": "boolean", "enum": []bool{true}}, "data": dataSchema}}
								}
							}
						}
					}
				}
				responses[status] = response
			}
		}
		pathItem[strings.ToLower(route.Method)] = operation
	}
	document := map[string]interface{}{
		"openapi": "3.0.3",
		"info": map[string]string{
			"title":       "wthr API",
			"version":     "1.0.0",
			"description": "Weather forecasts, severe weather alerts, earthquakes, tropical storms, astronomy, locations and account operations.",
		},
		"servers": []map[string]string{{"url": "/", "description": "Current application origin"}},
		"paths":   paths,
		"components": map[string]interface{}{
			"securitySchemes": map[string]interface{}{"BearerAuth": map[string]string{"type": "http", "scheme": "bearer"}},
			"schemas":         components,
		},
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(document); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func isSetupAPIRoute(path string) bool {
	const setupPrefix = "/api/{api_version}/server/{admin_path}/setup"
	return path == setupPrefix || strings.HasPrefix(path, setupPrefix+"/")
}

func operationID(method, path string) string {
	if path == "/mcp" {
		return strings.ToLower(method) + "McpRootAlias"
	}
	if strings.EqualFold(method, "GET") && path == "/api/healthz" {
		return "getHealth"
	}
	var words []string
	for _, segment := range strings.Split(strings.Trim(path, "/"), "/") {
		part := strings.Trim(segment, "{}")
		if part == "" || part == "api" || part == "api_version" || apiVersionSegmentPattern.MatchString(part) {
			continue
		}
		for _, word := range strings.FieldsFunc(part, func(r rune) bool { return r == '-' || r == '_' }) {
			if word != "" {
				words = append(words, strings.ToUpper(word[:1])+word[1:])
			}
		}
	}
	if len(words) == 0 {
		words = []string{"Api"}
	}
	return strings.ToLower(method) + strings.Join(words, "")
}

func routeOperationID(route Route) string {
	if route.OperationID != "" {
		return route.OperationID
	}
	return operationID(route.Method, route.Path)
}

func routePathParams(path string) []string {
	var params []string
	for rest := path; ; {
		start := strings.IndexByte(rest, '{')
		if start < 0 {
			return params
		}
		rest = rest[start+1:]
		end := strings.IndexByte(rest, '}')
		if end < 0 {
			return params
		}
		params = append(params, rest[:end])
		rest = rest[end+1:]
	}
}
