package generator

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/webappsgo/wthr/src/config"
)

type annotatedOperation struct {
	Summary     string
	Description string
	Tags        []string
	Parameters  []map[string]interface{}
	RequestBody map[string]interface{}
	Responses   map[string]interface{}
	Security    bool
}

var (
	annotationParamPattern    = regexp.MustCompile(`^@Param\s+(\S+)\s+(\S+)\s+(\S+)\s+(\S+)\s+"(.*)"$`)
	annotationResponsePattern = regexp.MustCompile(`^@(Success|Failure|Response)\s+(\d{3})\s+\{([^}]+)\}\s+(\S+)(?:\s+"(.*)")?$`)
	annotationRouterPattern   = regexp.MustCompile(`^@Router\s+(\S+)\s+\[(\w+)\]$`)
)

func readSwaggerAnnotations(root string) (map[string]annotatedOperation, error) {
	base := filepath.Join(root, "src", "server", "handler")
	operations := make(map[string]annotatedOperation)
	if _, err := os.Stat(base); os.IsNotExist(err) {
		return operations, nil
	} else if err != nil {
		return nil, fmt.Errorf("inspect Swagger annotation directory: %w", err)
	}
	err := filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || filepath.Ext(path) != ".go" {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("parse Swagger annotations in %s: %w", filepath.Base(path), err)
		}
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Doc == nil {
				continue
			}
			operation := annotatedOperation{Responses: make(map[string]interface{})}
			var routes []string
			for _, comment := range function.Doc.List {
				line := strings.TrimSpace(strings.TrimPrefix(comment.Text, "//"))
				switch {
				case strings.HasPrefix(line, "@Summary "):
					operation.Summary = strings.TrimSpace(strings.TrimPrefix(line, "@Summary "))
				case strings.HasPrefix(line, "@Description "):
					operation.Description = strings.TrimSpace(strings.TrimPrefix(line, "@Description "))
				case strings.HasPrefix(line, "@Tags "):
					for _, tag := range strings.Split(strings.TrimPrefix(line, "@Tags "), ",") {
						if tag = strings.TrimSpace(tag); tag != "" {
							operation.Tags = append(operation.Tags, tag)
						}
					}
				case strings.HasPrefix(line, "@Tag "):
					tag := strings.TrimSpace(strings.TrimPrefix(line, "@Tag "))
					if tag != "" {
						operation.Tags = append(operation.Tags, tag)
					}
				case strings.HasPrefix(line, "@Security "):
					operation.Security = true
				case annotationParamPattern.MatchString(line):
					match := annotationParamPattern.FindStringSubmatch(line)
					required, err := config.ParseBool(match[4], false)
					if err != nil {
						return fmt.Errorf("parse required flag for parameter %q: %w", match[1], err)
					}
					schema := annotationSchema(match[3])
					if match[2] == "body" {
						operation.RequestBody = map[string]interface{}{
							"required":    required,
							"description": match[5],
							"content":     map[string]interface{}{"application/json": map[string]interface{}{"schema": schema}},
						}
					} else {
						operation.Parameters = append(operation.Parameters, map[string]interface{}{
							"name": match[1], "in": match[2], "required": required,
							"description": match[5], "schema": schema,
						})
					}
				case annotationResponsePattern.MatchString(line):
					match := annotationResponsePattern.FindStringSubmatch(line)
					operation.Responses[match[2]] = map[string]interface{}{
						"description": match[5],
						"content":     map[string]interface{}{"application/json": map[string]interface{}{"schema": annotationSchema(match[4])}},
					}
				case annotationRouterPattern.MatchString(line):
					match := annotationRouterPattern.FindStringSubmatch(line)
					routes = append(routes, strings.ToUpper(match[2])+" "+normalizeInventoryRoute(match[1]))
				}
			}
			if len(operation.Responses) == 0 {
				operation.Responses = nil
			}
			for _, route := range routes {
				operations[route] = operation
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read Swagger annotations: %w", err)
	}
	return operations, nil
}

func annotationSchema(model string) map[string]interface{} {
	if strings.HasPrefix(model, "[]") {
		return map[string]interface{}{"type": "array", "items": annotationSchema(strings.TrimPrefix(model, "[]"))}
	}
	switch model {
	case "string", "int", "int32", "int64", "float32", "float64", "bool":
		typeName := map[string]string{"int": "integer", "int32": "integer", "int64": "integer", "float32": "number", "float64": "number", "bool": "boolean"}[model]
		if typeName == "" {
			typeName = model
		}
		return map[string]interface{}{"type": typeName}
	case "map[string]interface{}", "map[string]string", "object", "interface{}":
		return map[string]interface{}{"type": "object", "additionalProperties": true}
	case "time.Time":
		return map[string]interface{}{"type": "string", "format": "date-time"}
	default:
		return map[string]interface{}{"type": "object", "x-go-type": model}
	}
}
