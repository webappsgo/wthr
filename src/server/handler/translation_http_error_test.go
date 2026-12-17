package handler

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestProductionHTTPErrorMessagesUseTranslationKeys(t *testing.T) {
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test file path")
	}
	serverDir := filepath.Dir(filepath.Dir(currentFile))
	set := token.NewFileSet()
	if err := filepath.WalkDir(serverDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(set, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) != 3 {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "Error" {
				return true
			}
			pkg, ok := selector.X.(*ast.Ident)
			if !ok || pkg.Name != "http" {
				return true
			}
			if filepath.Base(path) == "external_blocklist.go" {
				if message, ok := call.Args[1].(*ast.SelectorExpr); ok && message.Sel.Name == "RejectMessage" {
					return true
				}
			}
			translated, ok := call.Args[1].(*ast.CallExpr)
			if !ok {
				t.Errorf("%s: http.Error message must use a translation helper", set.Position(call.Pos()))
				return true
			}
			helper, ok := translated.Fun.(*ast.Ident)
			if !ok || (helper.Name != "Translate" && helper.Name != "setupTranslate") || len(translated.Args) != 2 {
				t.Errorf("%s: http.Error message must use Translate(r, \"errors.*\")", set.Position(call.Pos()))
				return true
			}
			keyLiteral, ok := translated.Args[1].(*ast.BasicLit)
			if !ok || keyLiteral.Kind != token.STRING {
				t.Errorf("%s: http.Error translation key must be a string literal", set.Position(call.Pos()))
				return true
			}
			key, err := strconv.Unquote(keyLiteral.Value)
			if err != nil || !strings.HasPrefix(key, "errors.") {
				t.Errorf("%s: http.Error translation key must use the errors namespace", set.Position(call.Pos()))
			}
			return true
		})
		return nil
	}); err != nil {
		t.Fatalf("scan server Go files: %v", err)
	}
}
