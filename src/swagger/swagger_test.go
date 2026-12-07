package swagger

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/swagger/generator"
)

func TestGetTheme(t *testing.T) {
	tests := []struct {
		name        string
		query       string
		cookieValue string
		hasCookie   bool
		want        Theme
	}{
		{
			name:  "query param dark takes precedence with no cookie",
			query: "theme=dark",
			want:  ThemeDark,
		},
		{
			name:  "query param light",
			query: "theme=light",
			want:  ThemeLight,
		},
		{
			name:  "query param auto",
			query: "theme=auto",
			want:  ThemeAuto,
		},
		{
			name:        "valid cookie used when no query param",
			cookieValue: "light",
			hasCookie:   true,
			want:        ThemeLight,
		},
		{
			name:        "invalid query param falls through to cookie",
			query:       "theme=garbage",
			cookieValue: "light",
			hasCookie:   true,
			want:        ThemeLight,
		},
		{
			name:        "invalid cookie falls through to default",
			cookieValue: "garbage",
			hasCookie:   true,
			want:        ThemeDark,
		},
		{
			name: "no query no cookie defaults to dark",
			want: ThemeDark,
		},
		{
			name:        "query param wins over a differing cookie",
			query:       "theme=light",
			cookieValue: "dark",
			hasCookie:   true,
			want:        ThemeLight,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url := "/openapi"
			if tt.query != "" {
				url += "?" + tt.query
			}
			req := httptest.NewRequest("GET", url, nil)
			if tt.hasCookie {
				req.AddCookie(&http.Cookie{Name: "theme", Value: tt.cookieValue})
			}

			got := GetTheme(req)
			if got != tt.want {
				t.Errorf("GetTheme() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGeneratedOpenAPIRoutesMatchRouter(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test file path")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(filename), "..", ".."))
	registered, err := ExtractRegisteredAPIRoutes(root)
	if err != nil {
		t.Fatalf("extract registered API routes: %v", err)
	}
	specification, err := OpenAPIJSON()
	if err != nil {
		t.Fatalf("read generated OpenAPI document: %v", err)
	}
	var document struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(specification, &document); err != nil {
		t.Fatalf("decode generated OpenAPI document: %v", err)
	}
	var documented []Route
	for path, operations := range document.Paths {
		for method := range operations {
			documented = append(documented, Route{Method: strings.ToUpper(method), Path: path})
		}
	}
	openAPIRegistered := make([]Route, 0, len(registered))
	for _, route := range registered {
		if !isInternalContractRoute(route.Path) {
			openAPIRegistered = append(openAPIRegistered, route)
		}
	}
	if missing := routeDifference(openAPIRegistered, documented); len(missing) != 0 {
		t.Errorf("generated OpenAPI is missing registered routes: %s", formatRoutes(missing))
	}
	if missing := routeDifference(documented, openAPIRegistered); len(missing) != 0 {
		t.Errorf("generated OpenAPI has routes absent from the router: %s", formatRoutes(missing))
	}
	contract, err := ExtractContractRoutes(filepath.Join(root, "AI.md"), filepath.Join(root, "IDEA.md"))
	if err != nil {
		t.Fatalf("read API route contract: %v", err)
	}
	assertRoutesMatchContract(t, "API", contract, registered)
}

func TestPageAndActionRoutesMatchContract(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test file path")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(filename), "..", ".."))
	registered, err := generator.ExtractRegisteredPageRoutes(root)
	if err != nil {
		t.Fatalf("extract registered page and action routes: %v", err)
	}
	contract, err := ExtractContractPageRoutes(filepath.Join(root, "AI.md"), filepath.Join(root, "IDEA.md"))
	if err != nil {
		t.Fatalf("read page and action route contract: %v", err)
	}
	assertRoutesMatchContract(t, "PAGE", contract, registered)
}

func TestRouteContractInventoriesCannotBeEmpty(t *testing.T) {
	root := t.TempDir()
	aiPath := filepath.Join(root, "AI.md")
	ideaPath := filepath.Join(root, "IDEA.md")
	if err := os.WriteFile(aiPath, []byte("# Template\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ideaPath, []byte("# Project\n### API routes\n| Method | Route |\n|--------|-------|\n### Page routes\n| Path | Method | Description |\n|------|--------|-------------|\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractContractRoutes(aiPath, ideaPath); err == nil || !strings.Contains(err.Error(), "contains no API routes") {
		t.Fatalf("empty API inventory error = %v, want an empty-inventory error", err)
	}
	if _, err := ExtractContractPageRoutes(aiPath, ideaPath); err == nil || !strings.Contains(err.Error(), "contains no PAGE routes") {
		t.Fatalf("empty page inventory error = %v, want an empty-inventory error", err)
	}
}

func assertRoutesMatchContract(t *testing.T, class string, contract, registered []Route) {
	t.Helper()
	var concrete, prefixes []Route
	for _, route := range contract {
		if route.Method == "ALL" && strings.HasSuffix(route.Path, "/*") {
			prefixes = append(prefixes, route)
			continue
		}
		concrete = append(concrete, route)
	}
	for _, prefix := range prefixes {
		found := false
		base := strings.TrimSuffix(prefix.Path, "*")
		for _, route := range registered {
			if routePathMatchesPrefix(route.Path, base) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s route prefix %s has no registered route", class, prefix.Path)
		}
	}
	var uncovered []Route
	for _, route := range registered {
		covered := false
		for _, prefix := range prefixes {
			if routePathMatchesPrefix(route.Path, strings.TrimSuffix(prefix.Path, "*")) {
				covered = true
				break
			}
		}
		if !covered {
			uncovered = append(uncovered, route)
		}
	}
	if missing := routeDifference(concrete, registered); len(missing) != 0 {
		t.Errorf("%s contract routes are not registered: %s", class, formatRoutes(missing))
	}
	if missing := routeDifference(uncovered, concrete); len(missing) != 0 {
		t.Errorf("registered %s routes are missing from AI.md/IDEA.md contract: %s", class, formatRoutes(missing))
	}
}

func routePathMatchesPrefix(path, prefix string) bool {
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(path, prefix)
	}
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// ExtractContractRoutes returns API-class routes from the AI.md template
// inventory and the project's IDEA.md API inventory.
func ExtractContractRoutes(aiPath, ideaPath string) ([]Route, error) {
	return extractRouteContract(aiPath, ideaPath, routeClassAPI)
}

// ExtractContractPageRoutes returns PAGE-class routes from the AI.md template
// inventory and the project's IDEA.md page and action inventory.
func ExtractContractPageRoutes(aiPath, ideaPath string) ([]Route, error) {
	return extractRouteContract(aiPath, ideaPath, routeClassPage)
}

type routeClass int

const (
	routeClassAPI routeClass = iota
	routeClassPage
)

func extractRouteContract(aiPath, ideaPath string, class routeClass) ([]Route, error) {
	aiData, err := os.ReadFile(aiPath)
	if err != nil {
		return nil, fmt.Errorf("read AI.md: %w", err)
	}
	if len(strings.TrimSpace(string(aiData))) == 0 {
		return nil, fmt.Errorf("AI.md is empty")
	}
	ideaData, err := os.ReadFile(ideaPath)
	if err != nil {
		return nil, fmt.Errorf("read IDEA.md: %w", err)
	}
	specData, _ := os.ReadFile(filepath.Join(filepath.Dir(ideaPath), "SPEC.md"))
	contract := make(map[string]Route)
	part35Enabled := regexp.MustCompile(`(?im)^\s*PART\s+35\s*:\s*(REQUIRED|ENABLED)\b`).MatchString(string(ideaData) + "\n" + string(specData))
	add := func(method, path string) error {
		method = strings.ToUpper(strings.Trim(strings.TrimSpace(method), "`"))
		path = normalizeContractPath(path)
		if isPart35Route(path) && !part35Enabled {
			return nil
		}
		if path == "" || !routeBelongsToClass(path, class) {
			return nil
		}
		if method == "ALL" {
			if !strings.HasSuffix(path, "/*") {
				return fmt.Errorf("ALL route %s must declare a /* prefix", path)
			}
		} else if !contractHTTPMethods[method] {
			return fmt.Errorf("unsupported route method %q for %s", method, path)
		}
		contract[method+" "+path] = Route{Method: method, Path: path}
		return nil
	}
	templateRoutes, err := parseTemplateRouteInventory(string(aiData), string(ideaData), string(specData), class)
	if err != nil {
		return nil, fmt.Errorf("read AI.md route inventory: %w", err)
	}
	for _, route := range templateRoutes {
		if err := add(route.Method, route.Path); err != nil {
			return nil, err
		}
	}
	ideaHeading := "### API routes"
	if class == routeClassPage {
		ideaHeading = "### Page routes"
	}
	ideaRoutes, found, err := parseIdeaRouteInventory(string(ideaData), ideaHeading, class)
	if err != nil {
		return nil, fmt.Errorf("read IDEA.md %s inventory: %w", ideaHeading, err)
	}
	if !found {
		return nil, fmt.Errorf("IDEA.md is missing the required %s subsection", ideaHeading)
	}
	if len(ideaRoutes) == 0 {
		return nil, fmt.Errorf("IDEA.md %s subsection contains no %s routes", ideaHeading, routeClassName(class))
	}
	for _, route := range ideaRoutes {
		if err := add(route.Method, route.Path); err != nil {
			return nil, err
		}
	}
	if len(contract) == 0 {
		return nil, fmt.Errorf("AI.md and IDEA.md contain no %s route inventory", routeClassName(class))
	}
	routes := make([]Route, 0, len(contract))
	for _, route := range contract {
		routes = append(routes, route)
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].Path == routes[j].Path {
			return routes[i].Method < routes[j].Method
		}
		return routes[i].Path < routes[j].Path
	})
	return routes, nil
}

func isPart35Route(path string) bool {
	return path == "/orgs" || strings.HasPrefix(path, "/orgs/") || strings.HasSuffix(path, "/orgs") || strings.Contains(path, "/orgs/")
}

func routeClassName(class routeClass) string {
	if class == routeClassPage {
		return "PAGE"
	}
	return "API"
}

var contractHTTPMethods = map[string]bool{
	"GET": true, "HEAD": true, "POST": true, "PUT": true,
	"PATCH": true, "DELETE": true, "OPTIONS": true,
}

func routeBelongsToClass(path string, class routeClass) bool {
	if strings.HasPrefix(path, "{base}") {
		return class == routeClassAPI
	}
	if class == routeClassPage && path == "/locales/{lang}.json" {
		return false
	}
	api := contractAPIPathPattern.MatchString(path) || path == "/mcp"
	internal := isInternalContractRoute(path)
	if class == routeClassAPI {
		return api || internal && strings.HasPrefix(path, "/api/")
	}
	return !api && !internal
}

func TestLocaleAssetRouteIsNotAPageRoute(t *testing.T) {
	if routeBelongsToClass("/locales/{lang}.json", routeClassPage) {
		t.Fatal("locale asset route was classified as a page")
	}
	if routeBelongsToClass("/locales/{lang}.json", routeClassAPI) {
		t.Fatal("locale asset route was classified as an API route")
	}
}

func isInternalContractRoute(path string) bool {
	path = normalizeContractPath(path)
	if path == "/debug" || strings.HasPrefix(path, "/debug/") || path == "/internal" || strings.HasPrefix(path, "/internal/") {
		return true
	}
	if path == "/metrics" || strings.HasPrefix(path, "/metrics/") || path == "/server/metrics" || strings.HasPrefix(path, "/server/metrics/") ||
		path == "/api/metrics" || path == "/api/metrics/{service}" || path == "/api/{api_version}/server/metrics" || path == "/api/{api_version}/server/metrics/{service}" || strings.Contains(path, "/debug/") {
		return true
	}
	return strings.Contains(path, "/tor/control")
}

func parseIdeaRouteInventory(data, heading string, class routeClass) ([]Route, bool, error) {
	lines := strings.Split(data, "\n")
	inInventory, found := false, false
	methodIndex, pathIndex := -1, -1
	var inventory []Route
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "### ") {
			if inInventory {
				break
			}
			inInventory = trimmed == heading
			found = found || inInventory
			continue
		}
		if !inInventory || !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cells := markdownCells(trimmed)
		if len(cells) < 2 {
			continue
		}
		if isMarkdownHeader(cells) {
			methodIndex = markdownColumn(cells, "method", "methods")
			pathIndex = markdownColumn(cells, "path", "route", "endpoint")
			continue
		}
		if methodIndex < 0 || pathIndex < 0 || methodIndex >= len(cells) || pathIndex >= len(cells) {
			continue
		}
		path, ok := markdownRoutePath(cells[pathIndex])
		if !ok || !routeBelongsToClass(path, class) {
			continue
		}
		methods, err := parseRouteMethods(cells[methodIndex])
		if err != nil {
			return nil, found, err
		}
		for _, method := range methods {
			inventory = append(inventory, Route{Method: method, Path: path})
		}
	}
	return inventory, found, nil
}

func parseTemplateRouteInventory(aiData, ideaData, specData string, class routeClass) ([]Route, error) {
	enabledParts := make(map[int]bool)
	for part := 1; part <= 36; part++ {
		enabledParts[part] = regexp.MustCompile(fmt.Sprintf(`(?im)^\s*PART\s+%d\s*:\s*(REQUIRED|ENABLED)\b`, part)).MatchString(ideaData + "\n" + specData)
	}
	agentEnabled := regexp.MustCompile(`(?im)^\s*Component:\s*agent\s*$`).MatchString(ideaData)
	baseRoutes := extractScopedAgentBaseRoutes(aiData, enabledParts, agentEnabled)
	lines := strings.Split(aiData, "\n")
	var routes []Route
	var headingStack []string
	previousText := ""
	inFence := false
	for index := 0; index < len(lines); {
		trimmed := strings.TrimSpace(lines[index])
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			index++
			continue
		}
		if inFence {
			index++
			continue
		}
		if level, heading, ok := markdownHeading(trimmed); ok {
			for len(headingStack) >= level {
				headingStack = headingStack[:len(headingStack)-1]
			}
			headingStack = append(headingStack, heading)
			previousText = heading
			index++
			continue
		}
		if !strings.HasPrefix(trimmed, "|") {
			if trimmed != "" {
				previousText = trimmed
			}
			index++
			continue
		}
		end := index
		for end < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[end]), "|") {
			end++
		}
		table := lines[index:end]
		tableRoutes, parsed, err := parseTemplateRouteTable(table, strings.Join(headingStack, " ")+" "+previousText, ideaData, enabledParts, agentEnabled, baseRoutes, class)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", index+1, err)
		}
		if parsed {
			routes = append(routes, tableRoutes...)
		}
		previousText = strings.Join(table, " ")
		index = end
	}
	return routes, nil
}

func parseTemplateRouteTable(table []string, context, ideaData string, enabledParts map[int]bool, agentEnabled bool, baseRoutes []string, class routeClass) ([]Route, bool, error) {
	if len(table) < 2 {
		return nil, false, nil
	}
	contextLower := strings.ToLower(context)
	if isIllustrativeContext(contextLower) || isDisabledOptionalContext(contextLower, ideaData, enabledParts, agentEnabled) {
		return nil, false, nil
	}
	header := markdownCells(strings.TrimSpace(table[0]))
	if isMarkdownHeaderSeparator(header) || isFilesystemInventoryHeader(header) {
		return nil, false, nil
	}
	pathIndex := markdownColumn(header, "endpoint", "path", "route")
	if pathIndex < 0 {
		pathIndex = markdownColumn(header, "web action")
		if pathIndex < 0 {
			return nil, false, nil
		}
	}
	methodIndex := markdownColumn(header, "method", "methods")
	webAction := markdownColumn(header, "web action") >= 0
	if methodIndex < 0 && class != routeClassPage {
		return nil, false, nil
	}
	if methodIndex < 0 && !isMethodlessRouteTable(contextLower, header) {
		return nil, false, nil
	}
	var routes []Route
	for _, row := range table[1:] {
		cells := markdownCells(strings.TrimSpace(row))
		if isMarkdownHeaderSeparator(cells) || pathIndex >= len(cells) {
			continue
		}
		var path string
		var methods []string
		if webAction {
			path, methods = parseWebActionCell(cells[pathIndex])
		} else {
			var ok bool
			path, ok = markdownRoutePath(cells[pathIndex])
			if !ok {
				continue
			}
			if methodIndex >= 0 {
				if methodIndex >= len(cells) {
					continue
				}
				var err error
				methods, err = parseRouteMethods(cells[methodIndex])
				if err != nil {
					return nil, true, err
				}
			} else {
				methods = []string{"GET", "HEAD"}
			}
		}
		if path == "" || !routeBelongsToClass(path, class) {
			continue
		}
		paths := []string{path}
		if strings.HasPrefix(path, "{base}") {
			if !agentEnabled {
				continue
			}
			if len(baseRoutes) == 0 {
				return nil, true, fmt.Errorf("scoped `{base}` route has no enabled agent scope")
			}
			paths = nil
			for _, base := range baseRoutes {
				paths = append(paths, strings.TrimSuffix(base, "/")+strings.TrimPrefix(path, "{base}"))
			}
		}
		var expanded []string
		for _, candidate := range paths {
			expanded = append(expanded, expandOptionalRouteSegments(candidate)...)
		}
		for _, candidate := range expanded {
			for _, method := range methods {
				routes = append(routes, Route{Method: method, Path: candidate})
			}
		}
	}
	return routes, true, nil
}

func markdownHeading(line string) (int, string, bool) {
	level := 0
	for level < len(line) && line[level] == '#' {
		level++
	}
	if level == 0 || level >= len(line) || line[level] != ' ' {
		return 0, "", false
	}
	return level, strings.TrimSpace(line[level:]), true
}

func isIllustrativeContext(context string) bool {
	return strings.Contains(context, "illustrative example") || strings.Contains(context, "example route") ||
		strings.Contains(context, "example endpoint") || strings.Contains(context, "for example:") ||
		strings.Contains(context, "example table")
}

func isDisabledOptionalContext(context, ideaData string, enabledParts map[int]bool, agentEnabled bool) bool {
	if !strings.Contains(context, "optional") {
		return false
	}
	partPattern := regexp.MustCompile(`(?i)part\s+(\d+)`)
	for _, match := range partPattern.FindAllStringSubmatch(context, -1) {
		if len(match) != 2 {
			continue
		}
		var part int
		if _, err := fmt.Sscanf(match[1], "%d", &part); err == nil && !enabledParts[part] {
			return true
		}
	}
	if strings.Contains(context, "agent") && !agentEnabled {
		return true
	}
	if strings.Contains(context, "organization") && !enabledParts[35] {
		return true
	}
	return false
}

func isFilesystemInventoryHeader(header []string) bool {
	for _, cell := range header {
		value := strings.ToLower(strings.Trim(strings.TrimSpace(cell), "`*"))
		switch value {
		case "platform", "os", "placeholder", "gitignored", "present", "allowed":
			return true
		}
	}
	return false
}

func isMethodlessRouteTable(context string, header []string) bool {
	return strings.Contains(context, "page registry") || strings.Contains(context, "frontend pages") ||
		strings.Contains(context, "static-file") || strings.Contains(context, "static file") ||
		strings.Contains(context, "public pages") || markdownColumn(header, "page") >= 0
}

func isMarkdownHeader(cells []string) bool {
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		value := strings.Trim(strings.ToLower(strings.TrimSpace(cell)), "`* ")
		if value == "method" || value == "methods" || value == "path" || value == "route" || value == "endpoint" {
			return true
		}
	}
	return false
}

func isMarkdownHeaderSeparator(cells []string) bool {
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		value := strings.TrimSpace(cell)
		if value == "" || strings.Trim(value, ":-") != "" {
			return false
		}
	}
	return true
}

func markdownColumn(cells []string, names ...string) int {
	for index, cell := range cells {
		value := strings.Trim(strings.ToLower(strings.TrimSpace(cell)), "`* ")
		for _, name := range names {
			if value == name {
				return index
			}
		}
	}
	return -1
}

func markdownRoutePath(cell string) (string, bool) {
	cell = strings.TrimSpace(cell)
	if len(cell) < 3 || cell[0] != '`' || cell[len(cell)-1] != '`' || strings.Contains(cell[1:len(cell)-1], "`") {
		return "", false
	}
	path := normalizeContractPath(cell[1 : len(cell)-1])
	return path, strings.HasPrefix(path, "/") || strings.HasPrefix(path, "{base}")
}

func parseWebActionCell(cell string) (string, []string) {
	cell = strings.TrimSpace(cell)
	parts := strings.Fields(cell)
	if len(parts) != 2 {
		return "", nil
	}
	method := strings.ToUpper(parts[0])
	if !contractHTTPMethods[method] {
		return "", nil
	}
	path := strings.Trim(parts[1], "`")
	path = normalizeContractPath(path)
	if !strings.HasPrefix(path, "/") {
		return "", nil
	}
	return path, []string{method}
}

func parseRouteMethods(cell string) ([]string, error) {
	cell = strings.Trim(strings.ToUpper(strings.TrimSpace(cell)), "` ")
	if cell == "ALL" {
		return []string{"ALL"}, nil
	}
	parts := regexp.MustCompile(`[,/]`).Split(cell, -1)
	methods := make([]string, 0, len(parts))
	for _, part := range parts {
		method := strings.TrimSpace(part)
		if method == "" {
			continue
		}
		if !contractHTTPMethods[method] {
			return nil, fmt.Errorf("unsupported HTTP method %q", method)
		}
		methods = append(methods, method)
	}
	return methods, nil
}

func expandOptionalRouteSegments(path string) []string {
	open := strings.IndexByte(path, '[')
	if open < 0 {
		return []string{path}
	}
	close := strings.IndexByte(path[open+1:], ']')
	if close < 0 {
		return []string{path}
	}
	close += open + 1
	before, optional, after := path[:open], path[open+1:close], path[close+1:]
	without := expandOptionalRouteSegments(before + after)
	with := expandOptionalRouteSegments(before + optional + after)
	return append(without, with...)
}

func extractScopedAgentBaseRoutes(aiData string, enabledParts map[int]bool, agentEnabled bool) []string {
	if !agentEnabled {
		return nil
	}
	lines := strings.Split(aiData, "\n")
	inSection, inTable := false, false
	scopeIndex, baseIndex := -1, -1
	var routes []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "### ") || strings.HasPrefix(trimmed, "## ") {
			inSection = trimmed == "### Scoped Agents API"
			inTable = false
			continue
		}
		if !inSection || !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cells := markdownCells(trimmed)
		if !inTable {
			scopeIndex = markdownColumn(cells, "scope")
			baseIndex = markdownColumn(cells, "base route")
			inTable = scopeIndex >= 0 && baseIndex >= 0
			continue
		}
		if len(cells) <= scopeIndex || len(cells) <= baseIndex {
			continue
		}
		scope := strings.ToLower(strings.TrimSpace(cells[scopeIndex]))
		if scope == "admin" || scope == "user" && enabledParts[34] || scope == "org" && enabledParts[35] {
			if path, ok := markdownRoutePath(cells[baseIndex]); ok {
				routes = append(routes, strings.TrimSuffix(path, "/"))
			}
		}
	}
	return routes
}

var contractAPIPathPattern = regexp.MustCompile(`^/api(?:/|$)`)

func normalizeContractPath(path string) string {
	path = regexp.MustCompile(`/+`).ReplaceAllString(strings.TrimSpace(path), "/")
	if len(path) > 1 {
		path = strings.TrimSuffix(path, "/")
	}
	return path
}

func markdownCells(line string) []string {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "|") {
		return nil
	}
	parts := strings.Split(strings.Trim(line, "|"), "|")
	cells := make([]string, 0, len(parts))
	for _, part := range parts {
		cells = append(cells, strings.TrimSpace(part))
	}
	return cells
}

func routeDifference(left, right []Route) []Route {
	rightSet := make(map[string]struct{}, len(right))
	for _, route := range right {
		rightSet[route.Method+" "+route.Path] = struct{}{}
	}
	var difference []Route
	for _, route := range left {
		if _, exists := rightSet[route.Method+" "+route.Path]; !exists {
			difference = append(difference, route)
		}
	}
	sort.Slice(difference, func(i, j int) bool {
		return difference[i].Path+" "+difference[i].Method < difference[j].Path+" "+difference[j].Method
	})
	return difference
}

func formatRoutes(routes []Route) string {
	formatted := make([]string, 0, len(routes))
	for _, route := range routes {
		formatted = append(formatted, fmt.Sprintf("%s %s", route.Method, route.Path))
	}
	return strings.Join(formatted, ", ")
}

func TestHealthCheck(t *testing.T) {
	router := chi.NewRouter()
	router.Get("/openapi/health", HealthCheck())

	req := httptest.NewRequest("GET", "/openapi/health", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("HealthCheck status = %d, want 200", w.Code)
	}

	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response body: %v", err)
	}

	if body["status"] != "ok" {
		t.Errorf("body[status] = %q, want %q", body["status"], "ok")
	}
	if body["service"] != "swagger-ui" {
		t.Errorf("body[service] = %q, want %q", body["service"], "swagger-ui")
	}
}

func TestGetOpenAPIJSONServesGeneratedDocument(t *testing.T) {
	router := chi.NewRouter()
	router.Get("/openapi.json", GetOpenAPIJSON())

	req := httptest.NewRequest("GET", "/openapi.json", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("GetOpenAPIJSON status = %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	var document map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &document); err != nil {
		t.Fatalf("generated OpenAPI document is invalid JSON: %v", err)
	}
	if document["openapi"] != "3.0.3" {
		t.Errorf("OpenAPI version = %v, want 3.0.3", document["openapi"])
	}
}

// TestGetSwaggerUI exercises the swagger UI handler's code paths, including
// the theme cookie/query parsing branch, without asserting exact embedded
// HTML content (which depends on the swaggo/files embedded asset set).
func TestGetSwaggerUI(t *testing.T) {
	router := chi.NewRouter()
	router.Get("/openapi", GetSwaggerUI())
	router.Get("/openapi/*", GetSwaggerUI())

	t.Run("plain request does not panic", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/openapi/index.html", nil)
		w := httptest.NewRecorder()

		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("GetSwaggerUI panicked: %v", r)
				}
			}()
			router.ServeHTTP(w, req)
		}()

		if w.Code == 0 {
			t.Error("expected some HTTP status to be written, got 0")
		}
	})

	t.Run("theme query param does not panic", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/openapi/index.html?theme=dark", nil)
		w := httptest.NewRecorder()

		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("GetSwaggerUI panicked with theme query param: %v", r)
				}
			}()
			router.ServeHTTP(w, req)
		}()

		if w.Code == 0 {
			t.Error("expected some HTTP status to be written, got 0")
		}
	})

	t.Run("theme cookie does not panic", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/openapi/index.html", nil)
		req.AddCookie(&http.Cookie{Name: "theme", Value: "light"})
		w := httptest.NewRecorder()

		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("GetSwaggerUI panicked with theme cookie: %v", r)
				}
			}()
			router.ServeHTTP(w, req)
		}()

		if w.Code == 0 {
			t.Error("expected some HTTP status to be written, got 0")
		}
	})
}

func TestRegisterRoutes(t *testing.T) {
	router := chi.NewRouter()
	RegisterRoutes(router)

	var hasOpenAPI, hasOpenAPIWildcard bool
	err := chi.Walk(router, func(method string, route string, handler http.Handler, middlewares ...func(http.Handler) http.Handler) error {
		if method != "GET" {
			return nil
		}
		switch route {
		case "/openapi":
			hasOpenAPI = true
		case "/openapi/*":
			hasOpenAPIWildcard = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk failed: %v", err)
	}

	if !hasOpenAPI {
		t.Error("expected a GET route registered at /openapi")
	}
	if !hasOpenAPIWildcard {
		t.Error("expected a GET route registered at /openapi/*")
	}
}

func TestGetDarkThemeCSS(t *testing.T) {
	css := string(GetDarkThemeCSS())

	if css == "" {
		t.Fatal("GetDarkThemeCSS() returned empty string")
	}
	if !strings.Contains(css, "#282a36") {
		t.Error("GetDarkThemeCSS() missing expected Dracula background color #282a36")
	}
}

func TestGetLightThemeCSS(t *testing.T) {
	css := string(GetLightThemeCSS())

	if css == "" {
		t.Fatal("GetLightThemeCSS() returned empty string")
	}
	if !strings.Contains(css, "#ffffff") {
		t.Error("GetLightThemeCSS() missing expected light background color #ffffff")
	}
}

func TestThemeCSS_DarkAndLightDiffer(t *testing.T) {
	dark := string(GetDarkThemeCSS())
	light := string(GetLightThemeCSS())

	if dark == light {
		t.Error("GetDarkThemeCSS() and GetLightThemeCSS() returned identical output")
	}
}
