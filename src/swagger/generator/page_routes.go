package generator

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
)

// ExtractRegisteredPageRoutes reads server-rendered page and HTML action
// registrations from the app router and its mounted routers.
func ExtractRegisteredPageRoutes(root string) ([]Route, error) {
	filename := routerSourceFile(root)
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, nil, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse page router declarations: %w", err)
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
			parent, ok := routeReceiverName(selector.X)
			if !ok {
				return true
			}
			child, ok := call.Args[1].(*ast.Ident)
			if !ok {
				return true
			}
			parentPrefix, exists := prefixes[parent]
			if !exists {
				return true
			}
			mount, ok := routeExpression(call.Args[0], environmentForCall(call, functionEnvironments))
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

	type sourceRange struct{ start, end token.Pos }
	var internalGroups []sourceRange
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "Route" {
			return true
		}
		body, ok := call.Args[1].(*ast.FuncLit)
		if !ok {
			return true
		}
		receiver, ok := routeReceiverName(selector.X)
		if !ok {
			return true
		}
		prefix, exists := prefixes[receiver]
		if !exists {
			return true
		}
		path, ok := routeExpression(call.Args[0], environmentForCall(call, functionEnvironments))
		if ok && isInternalPagePath(joinRoute(prefix, path)) {
			internalGroups = append(internalGroups, sourceRange{start: body.Pos(), end: body.End()})
		}
		return true
	})

	seen := make(map[string]struct{})
	var routes []Route
	var unmodeled []string
	add := func(method, path string) {
		path = normalizeAPIRoute(path)
		if path == "" || isAPIRoute(path) || isInternalPagePath(path) || isStaticAssetClassRoute(path) {
			return
		}
		method = strings.ToUpper(method)
		key := method + " " + path
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		routes = append(routes, Route{Method: method, Path: path})
	}
	ast.Inspect(file, func(node ast.Node) bool {
		if node == nil {
			return false
		}
		for _, group := range internalGroups {
			if node.Pos() >= group.start && node.End() <= group.end {
				return false
			}
		}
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
		environment := environmentForCall(call, functionEnvironments)
		if routeMethods[selector.Sel.Name] {
			path, ok := routeExpression(call.Args[0], environment)
			if ok {
				add(selector.Sel.Name, joinRoute(prefix, path))
			} else if prefix != "" && !isAPIRoute(prefix) && !isInternalPagePath(prefix) {
				position := fset.Position(call.Pos())
				unmodeled = append(unmodeled, fmt.Sprintf("%s:%d: %s page route path expression", filepath.Base(filename), position.Line, selector.Sel.Name))
			}
		}
		if selector.Sel.Name == "Handle" {
			path, ok := routeExpression(call.Args[0], environment)
			if ok {
				full := joinRoute(prefix, path)
				add("GET", full)
				add("HEAD", full)
			} else if prefix != "" && !isAPIRoute(prefix) && !isInternalPagePath(prefix) {
				position := fset.Position(call.Pos())
				unmodeled = append(unmodeled, fmt.Sprintf("%s:%d: Handle page route path expression", filepath.Base(filename), position.Line))
			}
		}
		return true
	})
	if len(unmodeled) > 0 {
		sort.Strings(unmodeled)
		return nil, fmt.Errorf("unmodeled page router declarations: %s", strings.Join(unmodeled, "; "))
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].Path == routes[j].Path {
			return routes[i].Method < routes[j].Method
		}
		return routes[i].Path < routes[j].Path
	})
	return routes, nil
}

func isStaticAssetClassRoute(path string) bool {
	return path == "/locales/{lang}.json"
}

func isAPIRoute(path string) bool {
	return apiPathPattern.MatchString(path) || path == "/mcp"
}

func isInternalPagePath(path string) bool {
	path = normalizeAPIRoute(path)
	if path == "/debug" || strings.HasPrefix(path, "/debug/") || path == "/internal" || strings.HasPrefix(path, "/internal/") {
		return true
	}
	if path == "/metrics" || strings.HasPrefix(path, "/metrics/") || path == "/server/metrics" || strings.HasPrefix(path, "/server/metrics/") {
		return true
	}
	return strings.Contains(path, "/tor/control")
}
