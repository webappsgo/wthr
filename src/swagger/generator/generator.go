package generator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	gqlast "github.com/vektah/gqlparser/v2/ast"
)

// Route identifies one method and path declared by the HTTP router.
type Route struct {
	Method string
	Path   string
}

var routeMethods = map[string]bool{
	"Get": true, "Post": true, "Put": true, "Patch": true, "Delete": true, "Head": true, "Options": true,
}

var apiPathPattern = regexp.MustCompile(`^/api(?:/|$)`)
var apiVersionSegmentPattern = regexp.MustCompile(`^v[0-9]+$`)

func routerSourceFile(root string) string {
	appRouter := filepath.Join(root, "src", "app", "run.go")
	if info, err := os.Stat(appRouter); err == nil && !info.IsDir() {
		return appRouter
	}
	return filepath.Join(root, "src", "main.go")
}

// ExtractRegisteredAPIRoutes reads the router declarations and returns the
// normalized API route set. The router is assembled in app/run.go (or the
// legacy main.go in generator fixtures); mounted subrouters are resolved
// through their Mount calls rather than by guessing from handler names.
func ExtractRegisteredAPIRoutes(root string) ([]Route, error) {
	filename := routerSourceFile(root)
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, nil, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse router declarations: %w", err)
	}

	functionEnvironments := make(map[*ast.FuncDecl]map[string]string)
	for _, declaration := range file.Decls {
		if function, ok := declaration.(*ast.FuncDecl); ok && function.Body != nil {
			functionEnvironments[function] = functionRouteEnvironment(function)
		}
	}
	prefixes := map[string]string{"r": ""}
	for pass := 0; pass < 8; pass++ {
		changed := false
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "Mount" {
				return true
			}
			parent, ok := selector.X.(*ast.Ident)
			if !ok {
				return true
			}
			child, ok := call.Args[1].(*ast.Ident)
			if !ok {
				return true
			}
			parentPrefix, exists := prefixes[parent.Name]
			if !exists {
				return true
			}
			environment := environmentForCall(call, functionEnvironments)
			mount, ok := routeExpression(call.Args[0], environment)
			if !ok {
				return true
			}
			joined := joinRoute(parentPrefix, mount)
			if prefixes[child.Name] != joined {
				prefixes[child.Name] = joined
				changed = true
			}
			return true
		})
		if !changed {
			break
		}
	}

	seen := map[string]bool{}
	var unmodeled []string
	var routes []Route
	add := func(method, path string) {
		method = strings.ToUpper(method)
		path = normalizeAPIRoute(path)
		if path == "" || (!apiPathPattern.MatchString(path) && path != "/mcp") {
			return
		}
		key := method + " " + path
		if !seen[key] {
			seen[key] = true
			routes = append(routes, Route{Method: method, Path: path})
		}
	}

	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		receiver, ok := routeReceiverName(selector.X)
		if !ok {
			return true
		}
		prefix, exists := prefixes[receiver]
		if !exists || len(call.Args) == 0 {
			return true
		}
		if routeMethods[selector.Sel.Name] {
			environment := environmentForCall(call, functionEnvironments)
			path, ok := routeExpression(call.Args[0], environment)
			if ok {
				add(selector.Sel.Name, joinRoute(prefix, path))
			} else if apiPathPattern.MatchString(prefix) {
				position := fset.Position(call.Pos())
				unmodeled = append(unmodeled, fmt.Sprintf("%s:%d: %s route path expression", filepath.Base(filename), position.Line, selector.Sel.Name))
			}
		}
		if apiPathPattern.MatchString(prefix) && (selector.Sel.Name == "Route" || selector.Sel.Name == "Method" || selector.Sel.Name == "HandleFunc") {
			position := fset.Position(call.Pos())
			unmodeled = append(unmodeled, fmt.Sprintf("%s:%d: unsupported chi.Router.%s registration", filepath.Base(filename), position.Line, selector.Sel.Name))
		}
		if selector.Sel.Name == "Handle" {
			environment := environmentForCall(call, functionEnvironments)
			path, ok := routeExpression(call.Args[0], environment)
			if ok {
				full := joinRoute(prefix, path)
				if full == "/mcp" || full == "/api/mcp" || strings.HasSuffix(full, "/server/mcp") {
					add("POST", full)
				}
			} else if apiPathPattern.MatchString(prefix) {
				position := fset.Position(call.Pos())
				unmodeled = append(unmodeled, fmt.Sprintf("%s:%d: Handle route path expression", filepath.Base(filename), position.Line))
			}
		}
		return true
	})

	for _, functionName := range []string{"registerHealthRoutes", "registerMetricsRoutes", "registerAdminMetricsAPIRoutes", "registerGraphQLRoutes", "registerSwaggerRoutes", "registerAPIRoot"} {
		declaration := findFunction(file, functionName)
		if declaration == nil || declaration.Body == nil {
			continue
		}
		env := map[string]string{}
		if declaration.Type.Params != nil {
			for _, field := range declaration.Type.Params.List {
				for _, name := range field.Names {
					switch name.Name {
					case "apiPath":
						env[name.Name] = "/api/{api_version}"
					case "api":
						env[name.Name] = "/api/{api_version}"
					case "adminAPI":
						env[name.Name] = "/api/{api_version}/server/{admin_path}"
					case "r":
						env[name.Name] = ""
					}
				}
			}
		}
		ast.Inspect(declaration.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !routeMethods[selector.Sel.Name] {
				return true
			}
			path, ok := routeExpression(call.Args[0], env)
			if ok {
				if receiver, found := routeReceiverName(selector.X); found && env[receiver] != "" {
					path = joinRoute(env[receiver], path)
				}
				add(selector.Sel.Name, path)
			} else {
				position := fset.Position(call.Pos())
				unmodeled = append(unmodeled, fmt.Sprintf("%s:%d: %s route path expression in %s", filepath.Base(filename), position.Line, selector.Sel.Name, functionName))
			}
			return true
		})
	}
	if len(unmodeled) > 0 {
		sort.Strings(unmodeled)
		return nil, fmt.Errorf("unmodeled dynamic router declarations: %s", strings.Join(unmodeled, "; "))
	}

	sort.Slice(routes, func(i, j int) bool {
		if routes[i].Path == routes[j].Path {
			return routes[i].Method < routes[j].Method
		}
		return routes[i].Path < routes[j].Path
	})
	return routes, nil
}

func callWithinFunction(call *ast.CallExpr, function *ast.FuncDecl) bool {
	return function != nil && function.Body != nil && call.Pos() >= function.Body.Pos() && call.End() <= function.Body.End()
}

func environmentForCall(call *ast.CallExpr, environments map[*ast.FuncDecl]map[string]string) map[string]string {
	var matched *ast.FuncDecl
	for function := range environments {
		if !callWithinFunction(call, function) {
			continue
		}
		if matched == nil || function.Body.End()-function.Body.Pos() < matched.Body.End()-matched.Body.Pos() {
			matched = function
		}
	}
	if matched == nil {
		return nil
	}
	return environments[matched]
}

func functionRouteEnvironment(function *ast.FuncDecl) map[string]string {
	environment := map[string]string{}
	if function == nil || function.Body == nil {
		return environment
	}
	for pass := 0; pass < 8; pass++ {
		changed := false
		ast.Inspect(function.Body, func(node ast.Node) bool {
			switch statement := node.(type) {
			case *ast.AssignStmt:
				for index, lhs := range statement.Lhs {
					identifier, ok := lhs.(*ast.Ident)
					if !ok || index >= len(statement.Rhs) {
						continue
					}
					resolved, ok := routeExpression(statement.Rhs[index], environment)
					if ok && environment[identifier.Name] != resolved {
						environment[identifier.Name] = resolved
						changed = true
					}
				}
			case *ast.ValueSpec:
				for index, name := range statement.Names {
					if index >= len(statement.Values) {
						continue
					}
					resolved, ok := routeExpression(statement.Values[index], environment)
					if ok && environment[name.Name] != resolved {
						environment[name.Name] = resolved
						changed = true
					}
				}
			}
			return true
		})
		if !changed {
			break
		}
	}
	return environment
}

func routeReceiverName(expression ast.Expr) (string, bool) {
	switch value := expression.(type) {
	case *ast.Ident:
		return value.Name, true
	case *ast.CallExpr:
		if selector, ok := value.Fun.(*ast.SelectorExpr); ok {
			return routeReceiverName(selector.X)
		}
	}
	return "", false
}

func findFunction(file *ast.File, name string) *ast.FuncDecl {
	for _, declaration := range file.Decls {
		if function, ok := declaration.(*ast.FuncDecl); ok && function.Name.Name == name {
			return function
		}
	}
	return nil
}

func routeExpression(expression ast.Expr, environment map[string]string) (string, bool) {
	switch value := expression.(type) {
	case *ast.BasicLit:
		if value.Kind != token.STRING {
			return "", false
		}
		decoded, err := strconv.Unquote(value.Value)
		return decoded, err == nil
	case *ast.Ident:
		resolved, ok := environment[value.Name]
		return resolved, ok
	case *ast.CallExpr:
		selector, ok := value.Fun.(*ast.SelectorExpr)
		if ok && selector.Sel.Name == "GetAPIPath" {
			return "/api/{api_version}", true
		}
		if ok && selector.Sel.Name == "GetAdminAPIPath" {
			return "/api/{api_version}/server/{admin_path}", true
		}
		if ok && selector.Sel.Name == "GetAdminPath" {
			return "{admin_path}", true
		}
	case *ast.BinaryExpr:
		left, okLeft := routeExpression(value.X, environment)
		right, okRight := routeExpression(value.Y, environment)
		if okLeft && okRight {
			return left + right, true
		}
	}
	return "", false
}

func joinRoute(prefix, path string) string {
	return normalizeAPIRoute(strings.TrimRight(prefix, "/") + "/" + strings.TrimLeft(path, "/"))
}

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
	routes, err := ExtractRegisteredAPIRoutes(root)
	if err != nil {
		return nil, nil, err
	}
	schema, err := readGraphQLSchema(root)
	if err != nil {
		return nil, nil, err
	}
	inventory, err := readRouteInventory(root)
	if err != nil {
		return nil, nil, err
	}
	data, err := marshalOpenAPIWithGraphQL(routes, schema, inventory)
	if err != nil {
		return nil, nil, err
	}
	graphQL, err := os.ReadFile(filepath.Join(root, "src", "graphql", "schema.graphqls"))
	if err != nil {
		return nil, nil, fmt.Errorf("read GraphQL schema snapshot source: %w", err)
	}
	return data, graphQL, nil
}

func marshalOpenAPI(routes []Route) ([]byte, error) {
	return marshalOpenAPIWithGraphQL(routes, nil, nil)
}

func marshalOpenAPIWithGraphQL(routes []Route, graphSchema *gqlast.Schema, inventory map[string]routeInventoryEntry) ([]byte, error) {
	paths := make(map[string]map[string]interface{})
	operationIDs := make(map[string]string, len(routes))
	components := map[string]interface{}{
		"APIResponse": map[string]interface{}{"type": "object", "properties": map[string]interface{}{"ok": map[string]string{"type": "boolean"}, "data": map[string]interface{}{}, "message": map[string]string{"type": "string"}}},
		"APIError":    map[string]interface{}{"type": "object", "required": []string{"ok", "error", "message"}, "properties": map[string]interface{}{"ok": map[string]interface{}{"type": "boolean", "enum": []bool{false}}, "error": map[string]string{"type": "string"}, "message": map[string]string{"type": "string"}, "details": map[string]interface{}{}}},
	}
	graphQLFieldNames := graphqlFieldNamesForRoutes(routes, inventory)
	for _, route := range routes {
		entry := routeInventoryEntry{}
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
		pathItem := paths[route.Path]
		if pathItem == nil {
			pathItem = map[string]interface{}{}
			paths[route.Path] = pathItem
		}
		id := operationID(route.Method, route.Path)
		if previous, exists := operationIDs[id]; exists {
			return nil, fmt.Errorf("duplicate OpenAPI operationId %q for %s and %s", id, previous, route.Method+" "+route.Path)
		}
		operationIDs[id] = route.Method + " " + route.Path
		security := []map[string][]string{{}, {"BearerAuth": {}}}
		var graphField *gqlast.FieldDefinition
		var graphFieldName string
		if inventory != nil {
			if !inventoryRouteIsPublic(entry.Authentication) {
				security = []map[string][]string{{"BearerAuth": {}}}
			}
			if route.Method == "GET" && inventoryRouteIsPublic(entry.Authentication) {
				if !strings.HasPrefix(strings.TrimSpace(entry.GraphQLField), "-") {
					graphFieldName = graphQLFieldNames[id]
					graphField = graphqlFieldForName(graphSchema, graphFieldName)
					if entry.GraphQLField == "" || entry.GraphQLField != graphFieldName {
						return nil, fmt.Errorf("IDEA.md GraphQL field for GET %s is %q, want %q from operationId %q", route.Path, entry.GraphQLField, graphFieldName, id)
					}
					if graphField == nil {
						return nil, fmt.Errorf("GraphQL Query.%s for GET %s does not exist", graphFieldName, route.Path)
					}
				} else if !isGraphQLExclusionReason(entry.GraphQLField) {
					return nil, fmt.Errorf("public GET %s may omit GraphQL only with a recognized inventory exclusion reason", route.Path)
				}
			}
		}
		if isSetupAPIRoute(route.Path) {
			security = []map[string][]string{{"BearerAuth": {}}}
		}
		operation := map[string]interface{}{
			"operationId": id,
			"summary":     route.Method + " " + route.Path,
			"description": "API operation registered by the wthr server.",
			"responses": map[string]interface{}{
				"200": map[string]interface{}{"description": "Successful response", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIResponse"}}}},
				"400": map[string]interface{}{"description": "Invalid request", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}},
				"401": map[string]interface{}{"description": "Authentication required", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}},
				"500": map[string]interface{}{"description": "Server error", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}},
			},
			"security": security,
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
				"501": map[string]interface{}{"description": "Local SQLite maintenance is unavailable", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}},
				"503": map[string]interface{}{"description": "Maintenance task could not be scheduled", "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"$ref": "#/components/schemas/APIError"}}}},
			}
		}
		if graphField == nil {
			parameters := []map[string]interface{}{}
			for _, name := range routePathParams(route.Path) {
				parameters = append(parameters, map[string]interface{}{"name": name, "in": "path", "required": true, "schema": map[string]string{"type": "string"}})
			}
			if len(parameters) > 0 {
				operation["parameters"] = parameters
			}
		}
		if (route.Method == "POST" || route.Method == "PUT" || route.Method == "PATCH") && !maintenanceVacuum {
			requestBody := map[string]interface{}{"required": false, "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{"type": "object", "additionalProperties": true}}}}
			if route.Method == "POST" && strings.HasSuffix(route.Path, "/nodes/join") {
				requestBody = map[string]interface{}{"required": true, "content": map[string]interface{}{"application/json": map[string]interface{}{"schema": map[string]interface{}{
					"type":     "object",
					"required": []string{"version", "hostname"},
					"properties": map[string]interface{}{
						"token":    map[string]string{"type": "string", "description": "One-time join token; omit when authenticating with a cluster API key"},
						"version":  map[string]string{"type": "string", "description": "Must match the version of the node receiving the request"},
						"hostname": map[string]string{"type": "string", "description": "Hostname bound to the one-time join token"},
					},
				}}}}
			}
			operation["requestBody"] = requestBody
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
