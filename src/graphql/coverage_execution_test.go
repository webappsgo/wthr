package graphql

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2/ast"
)

func TestGraphQLSchemaRootFieldsExecuteThroughGeneratedExecutor(t *testing.T) {
	schema := NewExecutableSchema(Config{}).Schema()
	resolver := &coverageResolver{
		Resolver: &Resolver{},
		query:    coverageQueryResolver{},
	}
	handler := GraphQLHandler(NewServer(resolver))

	for _, operation := range []struct {
		name string
		root *ast.Definition
	}{
		{name: "query", root: schema.Query},
	} {
		if operation.root == nil {
			continue
		}
		for _, field := range operation.root.Fields {
			field := field
			t.Run(operation.name+"/"+field.Name, func(t *testing.T) {
				if strings.HasPrefix(field.Name, "__") {
					t.Skip("built-in introspection fields are exercised by the schema introspection test")
				}
				args, ok := graphQLCoverageArguments(schema, field.Arguments)
				if !ok {
					t.Skip("required argument has no safe GraphQL literal")
				}
				selection, ok := graphQLCoverageSelection(schema, field.Type, 0, map[string]bool{})
				if !ok {
					t.Skip("root field has no selectable output type")
				}
				query := operation.name + " { " + field.Name + args + selection + " }"
				body, err := json.Marshal(map[string]string{"query": query})
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(string(body)))
				req.Header.Set("Content-Type", "application/json")
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, req)
				if response.Code != http.StatusOK {
					t.Fatalf("GraphQL status = %d, body=%s", response.Code, response.Body.String())
				}
				var result struct {
					Data   map[string]json.RawMessage `json:"data"`
					Errors []json.RawMessage          `json:"errors"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
					t.Fatalf("decode GraphQL response: %v; body=%s", err, response.Body.String())
				}
				if _, ok := result.Data[field.Name]; !ok {
					t.Fatalf("GraphQL response omitted %q for query %s: %s", field.Name, query, response.Body.String())
				}
				if len(result.Errors) > 0 {
					t.Fatalf("GraphQL query %s returned errors: %s", query, response.Body.String())
				}
				if string(result.Data[field.Name]) == "null" {
					t.Fatalf("GraphQL query %s returned a null value: %s", query, response.Body.String())
				}
			})
		}
	}
}

func TestGraphQLRootResolversDispatchToPublicAPI(t *testing.T) {
	schema := NewExecutableSchema(Config{}).Schema()
	var currentField *ast.FieldDefinition
	publicRouter := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if currentField == nil {
			t.Fatal("public API request arrived without an active GraphQL field")
		}
		if r.Method != http.MethodGet || r.Header.Get("Accept") != "application/json" {
			t.Errorf("public API request method/header = %s/%q, want GET/application/json", r.Method, r.Header.Get("Accept"))
		}
		if _, ok := publicRouteForGraphQLField(currentField.Name); !ok {
			t.Errorf("GraphQL root %q has no public API route", currentField.Name)
		}
		value, ok := graphQLCoverageJSONValue(schema, currentField.Type, 0, map[string]bool{})
		if !ok {
			t.Fatalf("could not construct API fixture for GraphQL root %q", currentField.Name)
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"data": value}); err != nil {
			t.Errorf("encode public API fixture: %v", err)
		}
	})
	resolver := NewResolver(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, publicRouter)
	handler := GraphQLHandler(NewServer(resolver))

	for _, field := range schema.Query.Fields {
		field := field
		t.Run(field.Name, func(t *testing.T) {
			if strings.HasPrefix(field.Name, "__") {
				t.Skip("built-in introspection fields are exercised separately")
			}
			args, ok := graphQLCoverageArguments(schema, field.Arguments)
			if !ok {
				t.Skip("required argument has no safe GraphQL literal")
			}
			selection, ok := graphQLCoverageSelection(schema, field.Type, 0, map[string]bool{})
			if !ok {
				t.Skip("root field has no selectable output type")
			}
			currentField = field
			body, err := json.Marshal(map[string]string{"query": "{ " + field.Name + args + selection + " }"})
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(string(body)))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusOK {
				t.Fatalf("GraphQL status = %d, body = %s", response.Code, response.Body.String())
			}
			var result struct {
				Data   map[string]json.RawMessage `json:"data"`
				Errors []json.RawMessage          `json:"errors"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatalf("decode GraphQL response: %v; body = %s", err, response.Body.String())
			}
			if len(result.Errors) != 0 {
				t.Fatalf("GraphQL root %q returned errors: %s", field.Name, response.Body.String())
			}
			if _, ok := result.Data[field.Name]; !ok {
				t.Fatalf("GraphQL root %q returned no data: %s", field.Name, response.Body.String())
			}
		})
	}
}

func graphQLCoverageJSONValue(schema *ast.Schema, typ *ast.Type, depth int, seen map[string]bool) (any, bool) {
	if typ == nil || depth > 16 {
		return nil, false
	}
	if typ.Elem != nil {
		value, ok := graphQLCoverageJSONValue(schema, typ.Elem, depth+1, seen)
		if !ok {
			return nil, false
		}
		return []any{value}, true
	}
	switch typ.NamedType {
	case "String", "ID":
		return "value", true
	case "Int":
		return 1, true
	case "Int64":
		return 1, true
	case "Float":
		return 1.5, true
	case "Boolean":
		return true, true
	case "Time":
		return "2026-01-01T00:00:00Z", true
	case "Any":
		return map[string]any{}, true
	}
	definition := schema.Types[typ.NamedType]
	if definition == nil {
		return nil, false
	}
	if definition.Kind == ast.Enum {
		if len(definition.EnumValues) == 0 {
			return nil, false
		}
		return definition.EnumValues[0].Name, true
	}
	if definition.Kind != ast.Object && definition.Kind != ast.Interface {
		return nil, false
	}
	if seen[definition.Name] {
		return map[string]any{"__typename": definition.Name}, true
	}
	seen[definition.Name] = true
	defer delete(seen, definition.Name)
	value := map[string]any{"__typename": definition.Name}
	for _, field := range definition.Fields {
		fieldValue, ok := graphQLCoverageJSONValue(schema, field.Type, depth+1, seen)
		if !ok {
			return nil, false
		}
		value[field.Name] = fieldValue
	}
	return value, true
}

func graphQLCoverageArguments(schema *ast.Schema, args ast.ArgumentDefinitionList) (string, bool) {
	values := make([]string, 0, len(args))
	for _, arg := range args {
		literal, ok := graphQLCoverageInputLiteral(schema, arg.Type, 0)
		if !ok {
			if arg.Type.NonNull && arg.DefaultValue == nil {
				return "", false
			}
			continue
		}
		values = append(values, arg.Name+":"+literal)
	}
	if len(values) == 0 {
		return "", true
	}
	return "(" + strings.Join(values, ",") + ")", true
}

func graphQLCoverageInputLiteral(schema *ast.Schema, typ *ast.Type, depth int) (string, bool) {
	if depth > 5 || typ == nil {
		return "", false
	}
	if typ.Elem != nil {
		return "[]", true
	}
	switch typ.NamedType {
	case "String", "ID":
		return strconv.Quote("value"), true
	case "Int":
		return "1", true
	case "Int64":
		return "1", true
	case "Float":
		return "1.5", true
	case "Boolean":
		return "true", true
	case "Time":
		return strconv.Quote("2026-01-01T00:00:00Z"), true
	case "Any":
		return "{}", true
	case "Upload":
		return "", false
	}
	definition := schema.Types[typ.NamedType]
	if definition == nil {
		return "", false
	}
	switch definition.Kind {
	case ast.Enum:
		if len(definition.EnumValues) == 0 {
			return "", false
		}
		return definition.EnumValues[0].Name, true
	case ast.InputObject:
		values := make([]string, 0, len(definition.Fields))
		for _, field := range definition.Fields {
			if !field.Type.NonNull || field.DefaultValue != nil {
				continue
			}
			value, ok := graphQLCoverageInputLiteral(schema, field.Type, depth+1)
			if !ok {
				return "", false
			}
			values = append(values, field.Name+":"+value)
		}
		return "{" + strings.Join(values, ",") + "}", true
	default:
		return "", false
	}
}

func graphQLCoverageSelection(schema *ast.Schema, typ *ast.Type, depth int, seen map[string]bool) (string, bool) {
	if typ == nil || typ.Elem != nil {
		if typ == nil {
			return "", false
		}
		return graphQLCoverageSelection(schema, typ.Elem, depth, seen)
	}
	definition := schema.Types[typ.NamedType]
	if definition == nil || (definition.Kind != ast.Object && definition.Kind != ast.Interface) {
		return "", true
	}
	if depth >= 16 || seen[definition.Name] {
		return " { __typename }", true
	}
	seen[definition.Name] = true
	defer delete(seen, definition.Name)
	fields := []string{"__typename"}
	for _, field := range definition.Fields {
		args, ok := graphQLCoverageArguments(schema, field.Arguments)
		if !ok {
			continue
		}
		child, ok := graphQLCoverageSelection(schema, field.Type, depth+1, seen)
		if !ok {
			continue
		}
		fields = append(fields, field.Name+args+child)
	}
	return " { " + strings.Join(fields, " ") + " }", true
}
