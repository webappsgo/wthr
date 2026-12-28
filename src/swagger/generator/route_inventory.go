package generator

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	serverroute "github.com/webappsgo/wthr/src/server/route"
)

// compareAPIRouteLegs compares the generated OpenAPI, canonical router catalog,
// and documented API inventory as separate contract legs.
func compareAPIRouteLegs(openapi, router, inventory map[string]bool) error {
	for _, leg := range []struct {
		name   string
		routes map[string]bool
	}{{"OpenAPI", openapi}, {"router", router}, {"inventory", inventory}} {
		if err := compareRouteSet(leg.name, leg.routes, inventory); err != nil {
			return err
		}
	}
	return nil
}

func compareRouteSet(name string, actual, expected map[string]bool) error {
	var missing, extra []string
	for route := range actual {
		if !expected[route] {
			missing = append(missing, route)
		}
	}
	for route := range expected {
		if !actual[route] {
			extra = append(extra, route)
		}
	}
	if len(missing) > 0 || len(extra) > 0 {
		sort.Strings(missing)
		sort.Strings(extra)
		var parts []string
		if len(missing) > 0 {
			parts = append(parts, fmt.Sprintf("routes present in %s but missing from inventory: %s", name, strings.Join(missing, ", ")))
		}
		if len(extra) > 0 {
			parts = append(parts, fmt.Sprintf("routes present in inventory but missing from %s: %s", name, strings.Join(extra, ", ")))
		}
		return fmt.Errorf("%s", strings.Join(parts, "; "))
	}
	return nil
}

// comparePageRouteLegs separates registered page/actions from rendered pages:
// actions must be routable but must never appear in PageRegistry.
func comparePageRouteLegs(router, pages, inventory, renderedInventory map[string]bool) error {
	if err := compareRouteSet("router", router, inventory); err != nil {
		return err
	}
	for route := range pages {
		if !renderedInventory[route] {
			return fmt.Errorf("rendered page %s is missing from page inventory", route)
		}
	}
	for route := range renderedInventory {
		if !pages[route] {
			return fmt.Errorf("page inventory route %s is missing from PageRegistry", route)
		}
	}
	for route := range pages {
		if !router[route] {
			return fmt.Errorf("PageRegistry route %s is missing from router", route)
		}
	}
	return nil
}

func routeKeySet(routes []inventoryRoute) map[string]bool {
	result := make(map[string]bool, len(routes))
	for _, route := range routes {
		for _, path := range expandEnumeratedPath(route.Path, route.Method) {
			result[route.Method+" "+normalizeInventoryRoute(path)] = true
		}
	}
	return result
}

var inventoryPathPattern = regexp.MustCompile("`(/[^`]*|\\{base\\}(/[^`]+)?)`")
var inventoryMethodPattern = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE)(([/,](GET|POST|PUT|PATCH|DELETE))*)$`)

type inventoryRoute struct {
	Method         string
	Path           string
	Condition      string
	Class          string
	Authentication string
	GraphQLField   string
	Purpose        string
	Request        string
	Response       string
	Prefix         bool
	File           string
	Line           int
	Table          int
}

func projectInventorySet(routes []inventoryRoute, template map[string]bool) map[string]bool {
	result := make(map[string]bool, len(routes))
	for _, route := range routes {
		if route.File == "IDEA.md" && template[route.Method+" "+normalizeInventoryRoute(route.Path)] {
			continue
		}
		for _, path := range expandEnumeratedPath(route.Path, route.Method) {
			result[route.Method+" "+normalizeInventoryRoute(path)] = true
		}
	}
	return result
}

func routeInventoryConditionEnabled(root, condition string) (bool, error) {
	if condition == "" {
		return true, nil
	}
	if condition == "users.enabled" {
		return specRequiresPart(root, 34)
	}
	return false, nil
}

func readTemplateRouteInventory(root string) ([]inventoryRoute, error) {
	path := filepath.Join(root, "AI.md")
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read AI.md route inventory: %w", err)
	}
	routes, err := parseMethodedRouteTables("AI.md", string(contents))
	if err != nil {
		return nil, err
	}
	bases, err := scopedAgentBases(root, string(contents))
	if err != nil {
		return nil, err
	}
	var expanded []inventoryRoute
	for _, row := range routes {
		if !strings.HasPrefix(row.Path, "{base}") {
			expanded = append(expanded, row)
			continue
		}
		for _, base := range bases {
			copy := row
			copy.Path = strings.Replace(row.Path, "{base}", base, 1)
			copy.Class = routeInventoryClass(copy.Path)
			expanded = append(expanded, copy)
		}
	}
	return expanded, nil
}

func scopedAgentBases(root, ai string) ([]string, error) {
	ideaPath := filepath.Join(root, "IDEA.md")
	idea, err := os.ReadFile(ideaPath)
	if err != nil {
		return nil, fmt.Errorf("read IDEA.md scoped-agent activation: %w", err)
	}
	if !regexp.MustCompile(`(?im)^\s*Component:\s*agent\s*$`).Match(idea) {
		return nil, nil
	}
	section := strings.SplitN(ai, "### Scoped Agents API", 2)
	if len(section) != 2 {
		return nil, fmt.Errorf("AI.md has no ### Scoped Agents API section")
	}
	section[1] = strings.SplitN(section[1], "\n### ", 2)[0]
	var headers []string
	bases := make(map[string]string)
	for _, line := range strings.Split(section[1], "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			headers = nil
			continue
		}
		cells := splitRouteTableRow(line)
		if len(cells) == 0 || isMarkdownTableHeader(cells) {
			continue
		}
		normalized := normalizeInventoryHeaders(append([]string(nil), cells...))
		if inventoryHeaderIndex(normalized, "scope") >= 0 && inventoryHeaderIndex(normalized, "base route") >= 0 {
			headers = normalized
			continue
		}
		if len(headers) == 0 || len(cells) != len(headers) {
			continue
		}
		scopeIndex := inventoryHeaderIndex(headers, "scope")
		baseIndex := inventoryHeaderIndex(headers, "base route")
		scope := strings.ToLower(strings.TrimSpace(cells[scopeIndex]))
		base := strings.Trim(cells[baseIndex], "`")
		if scope != "admin" && scope != "user" && scope != "org" {
			continue
		}
		if !strings.HasPrefix(base, "/api/") {
			return nil, fmt.Errorf("AI.md Scoped Agents API has invalid %s Base Route %q", scope, base)
		}
		bases[scope] = base
	}
	var result []string
	for _, scope := range []string{"admin", "user", "org"} {
		if scope == "user" && !strings.Contains(string(idea), "PART 34") {
			continue
		}
		if scope == "org" && strings.Contains(string(idea), "PART 35 not adopted") {
			continue
		}
		if base := bases[scope]; base != "" {
			result = append(result, base)
		}
	}
	return result, nil
}

func readProjectPageInventory(root string) ([]inventoryRoute, error) {
	path := filepath.Join(root, "IDEA.md")
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read IDEA.md page routes inventory: %w", err)
	}
	section := strings.SplitN(string(contents), "### Page routes", 2)
	if len(section) != 2 {
		return nil, fmt.Errorf("IDEA.md has no ### Page routes subsection")
	}
	section[1] = sectionUntilNextHeading(section[1])
	routes, err := parseMethodedRouteTables("IDEA.md", "### Page routes\n"+section[1])
	if err != nil {
		return nil, err
	}
	if len(routes) == 0 && !strings.Contains(strings.ToLower(section[1]), "no project-defined pages") {
		return nil, fmt.Errorf("IDEA.md ### Page routes has no methoded route table or explicit no-pages declaration")
	}
	return routes, nil
}

func readProjectAPIRouteInventory(root string) ([]inventoryRoute, error) {
	path := filepath.Join(root, "IDEA.md")
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read IDEA.md API routes inventory: %w", err)
	}
	section := strings.SplitN(string(contents), "### API routes", 2)
	if len(section) != 2 {
		return nil, fmt.Errorf("IDEA.md has no ### API routes section")
	}
	section[1] = sectionUntilNextHeading(section[1])
	return parseMethodedRouteTables("IDEA.md", "### API routes\n"+section[1])
}

func sectionUntilNextHeading(section string) string {
	for index, line := range strings.Split(section, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			return strings.Join(strings.Split(section, "\n")[:index], "\n")
		}
	}
	return section
}

func validateCatalogRouteDrift(root string) error {
	templateRows, err := readTemplateRouteInventory(root)
	if err != nil {
		return err
	}
	projectRows, err := readProjectAPIRouteInventory(root)
	if err != nil {
		return err
	}
	pageRows, err := readProjectPageInventory(root)
	if err != nil {
		return err
	}
	templateSet := routeKeySet(templateRows)
	projectAPI := projectInventorySet(projectRows, templateSet)
	pageInventory := projectInventorySet(pageRows, templateSet)
	registry := serverroute.Catalog()
	registered := make(map[string]bool)
	registeredInventory := make(map[string]bool)
	internal := make(map[string]bool)
	openapiInventory := make(map[string]bool)
	mountedConditions := make(map[string]string)
	for _, definition := range registry {
		route := definition.Route
		for _, path := range expandEnumeratedPath(route.Path, route.Method) {
			key := route.Method + " " + normalizeInventoryRoute(path)
			switch route.Kind {
			case serverroute.KindAPI, serverroute.KindInternal:
				registered[key] = true
				internal[key] = route.Internal || route.Kind == serverroute.KindInternal
				if isPublicOpenAPIRoute(route) {
					openapiInventory[route.Method+" "+normalizeInventoryRoute(route.Path)] = true
				}
			case serverroute.KindPage:
				registered[key] = true
			}
			mountedConditions[key] = route.MountedWhen
		}
		if isPublicOpenAPIRoute(route) {
			openapiInventory[route.Method+" "+normalizeInventoryRoute(route.Path)] = true
		}
	}
	for _, row := range append(append([]inventoryRoute(nil), projectRows...), pageRows...) {
		if templateSet[row.Method+" "+normalizeInventoryRoute(row.Path)] {
			continue
		}
		key := row.Method + " " + normalizeInventoryRoute(row.Path)
		if row.Condition != "" && mountedConditions[key] != row.Condition {
			return fmt.Errorf("%s:%d: route %s has x-mounted-when %q, but RouteRegistry has %q", row.File, row.Line, key, row.Condition, mountedConditions[key])
		}
	}
	for _, row := range templateRows {
		key := row.Method + " " + normalizeInventoryRoute(row.Path)
		if row.Prefix {
			continue
		}
		if row.File == "AI.md" && hasInventoryPathSegment(row.Path, "orgs") {
			part35Enabled, err := specRequiresPart(root, 35)
			if err != nil {
				return err
			}
			if !part35Enabled {
				continue
			}
		}
		if row.File == "AI.md" && hasInventoryPathSegment(row.Path, "agents") {
			idea, err := os.ReadFile(filepath.Join(root, "IDEA.md"))
			if err != nil {
				return err
			}
			if !regexp.MustCompile(`(?im)^\s*Component:\s*agent\s*$`).Match(idea) {
				continue
			}
		}
		if row.File == "AI.md" && strings.Contains(strings.ToLower(row.Condition), "billing is enabled") {
			idea, err := os.ReadFile(filepath.Join(root, "IDEA.md"))
			if err != nil {
				return err
			}
			if !strings.Contains(strings.ToLower(string(idea)), "billing") {
				continue
			}
		}
		if row.File == "AI.md" && strings.Contains(strings.ToLower(row.Condition), "is declared in idea.md") {
			idea, err := os.ReadFile(filepath.Join(root, "IDEA.md"))
			if err != nil {
				return err
			}
			conditionKey := strings.Fields(row.Condition)[0]
			if !strings.Contains(strings.ToLower(string(idea)), strings.ToLower(conditionKey)) {
				continue
			}
		}
		if row.Class != "api" && row.Class != "internal" && row.Class != "page" && row.Class != "action" && row.Class != "static" {
			continue
		}
		if row.Condition != "" {
			if row.File == "AI.md" && strings.Contains(strings.ToLower(row.Condition), "only when idea.md declares a domain-targetable resource type") {
				declared, err := ideaDeclaresDomainTargetableResource(root)
				if err != nil {
					return err
				}
				if !declared {
					continue
				}
			}
			if partMatch := regexp.MustCompile(`(?i)PART\s+(\d+)`).FindStringSubmatch(row.Condition); len(partMatch) == 2 {
				part, err := strconv.Atoi(partMatch[1])
				if err != nil {
					return fmt.Errorf("%s:%d: invalid mounted-when part %q: %w", row.File, row.Line, partMatch[1], err)
				}
				partEnabled, err := specRequiresPart(root, part)
				if err != nil {
					return err
				}
				if !partEnabled {
					continue
				}
			}
			listed := row.File == "AI.md" || projectAPI[key]
			if row.File == "IDEA.md" {
				switch row.Class {
				case "page", "action":
					listed = pageInventory[key]
				case "internal", "static":
					listed = true
				}
			}
			partEnabled, err := optionalConditionPartEnabled(root, row.Condition)
			if err != nil {
				return err
			}
			optionalFeature := strings.Contains(strings.ToUpper(row.Condition), "OPTIONAL") && !partEnabled || strings.Contains(strings.ToLower(row.Condition), "is declared")
			if row.File == "AI.md" && strings.Contains(strings.ToUpper(row.Condition), "OPTIONAL") {
				partMatch := regexp.MustCompile(`(?i)PART\s+\d+`).MatchString(row.Condition)
				if partMatch && !partEnabled {
					continue
				}
				listed = true
			}
			if row.File == "AI.md" && routeInventoryMountedWhen(row.Path) == "users.enabled" && !optionalFeature {
				enabled, err := specRequiresPart(root, 34)
				if err != nil {
					return err
				}
				listed = enabled
			}
			if !listed {
				continue
			}
			actualCondition := mountedConditions[key]
			requiredCondition := routeInventoryMountedWhen(row.Path)
			if actualCondition == "" && requiredCondition != "" {
				return fmt.Errorf("%s:%d: optional route %s has no MountedWhen condition in RouteRegistry", row.File, row.Line, key)
			}
			if requiredCondition != "" && actualCondition != requiredCondition {
				return fmt.Errorf("%s:%d: optional route %s has MountedWhen %q, want %q", row.File, row.Line, key, actualCondition, requiredCondition)
			}
		}
		registeredInventory[key] = true
	}
	clusterIdentityRoute := "GET /api/{api_version}/server/cluster/identity"
	if registered[clusterIdentityRoute] {
		registeredInventory[clusterIdentityRoute] = true
	}
	for key := range projectAPI {
		enabled, err := routeInventoryConditionEnabled(root, mountedConditions[key])
		if err != nil {
			return err
		}
		if enabled {
			registeredInventory[key] = true
		}
	}
	for key := range pageInventory {
		enabled, err := routeInventoryConditionEnabled(root, mountedConditions[key])
		if err != nil {
			return err
		}
		if enabled {
			registeredInventory[key] = true
		}
	}
	if err := validateInventoryPrefixes(templateRows, registered, registeredInventory); err != nil {
		return err
	}
	if err := compareRouteSet("router", registered, registeredInventory); err != nil {
		return err
	}

	generatedOpenAPI, _, err := generateAPISnapshots(root)
	if err != nil {
		return fmt.Errorf("generate OpenAPI for route drift comparison: %w", err)
	}
	openapi, err := openAPIRouteKeys(generatedOpenAPI)
	if err != nil {
		return err
	}
	if err := compareRouteSet("OpenAPI", openapi, openapiInventory); err != nil {
		return err
	}

	for key := range pageInventory {
		if !registered[key] {
			return fmt.Errorf("page route %s is missing from the router registry", key)
		}
	}
	expectedRenderedPages := make(map[string]bool)
	for _, row := range templateRows {
		if row.Class == "page" && row.Method == "GET" {
			if row.File == "AI.md" && hasInventoryPathSegment(row.Path, "agents") {
				idea, err := os.ReadFile(filepath.Join(root, "IDEA.md"))
				if err != nil {
					return err
				}
				if !regexp.MustCompile(`(?im)^\s*Component:\s*agent\s*$`).Match(idea) {
					continue
				}
			}
			if row.Condition != "" {
				if partMatch := regexp.MustCompile(`(?i)PART\s+(\d+)`).FindStringSubmatch(row.Condition); len(partMatch) == 2 {
					part, err := strconv.Atoi(partMatch[1])
					if err != nil {
						return fmt.Errorf("%s:%d: invalid mounted-when part %q: %w", row.File, row.Line, partMatch[1], err)
					}
					partEnabled, err := specRequiresPart(root, part)
					if err != nil {
						return err
					}
					if !partEnabled {
						continue
					}
				}
			}
			if row.File == "AI.md" && hasInventoryPathSegment(row.Path, "orgs") {
				part35Enabled, err := specRequiresPart(root, 35)
				if err != nil {
					return err
				}
				if !part35Enabled {
					continue
				}
			}
			if row.File == "AI.md" && strings.Contains(strings.ToLower(row.Condition), "billing is enabled") {
				idea, err := os.ReadFile(filepath.Join(root, "IDEA.md"))
				if err != nil {
					return err
				}
				if !strings.Contains(strings.ToLower(string(idea)), "billing") {
					continue
				}
			}
			expectedRenderedPages[row.Method+" "+normalizeInventoryRoute(row.Path)] = true
		}
	}
	for _, row := range pageRows {
		if row.Class == "page" && row.Method == "GET" {
			expectedRenderedPages[row.Method+" "+normalizeInventoryRoute(row.Path)] = true
		}
	}
	pageCatalog := make(map[string]bool)
	for _, page := range serverroute.PageCatalog() {
		for _, path := range expandEnumeratedPath(page.Route.Path, page.Route.Method) {
			key := page.Route.Method + " " + normalizeInventoryRoute(path)
			pageCatalog[key] = true
		}
	}
	if err := compareRouteSet("PageRegistry", pageCatalog, expectedRenderedPages); err != nil {
		return err
	}
	return nil
}

func routeInventoryMountedWhen(path string) string {
	switch {
	case path == "/server/auth/oidc/{provider}/backchannel-logout":
		return "oidc.backchannel.enabled"
	case path == "/healthz":
		return "healthz.root.enabled"
	case path == "/metrics" || strings.HasPrefix(path, "/metrics/"):
		return "metrics.root.enabled"
	case path == "/debug" || strings.HasPrefix(path, "/debug/"):
		return "debug.enabled"
	case hasInventoryPathSegment(path, "users"):
		return "users.enabled"
	case path == "/server/metrics" || strings.HasPrefix(path, "/server/metrics/") || strings.HasPrefix(path, "/api/{api_version}/server/metrics") || path == "/api/metrics" || strings.HasPrefix(path, "/api/metrics/"):
		return "metrics.enabled"
	case strings.Contains(path, "/server/auth/register") || strings.Contains(path, "/server/auth/verify") || strings.Contains(path, "/server/auth/activate/") || strings.Contains(path, "/server/auth/invite/user/"):
		return "users.enabled"
	default:
		return ""
	}
}

func hasInventoryPathSegment(path, segment string) bool {
	for _, candidate := range strings.Split(path, "/") {
		if candidate == segment {
			return true
		}
	}
	return false
}

func ideaDeclaresDomainTargetableResource(root string) (bool, error) {
	contents, err := os.ReadFile(filepath.Join(root, "IDEA.md"))
	if err != nil {
		return false, err
	}
	pattern := regexp.MustCompile(`(?im)^\s*(?:[-*]\s*)?(?:domain[- ]targetable resource type|domain target type)\s*:\s*\S`)
	return pattern.Match(contents), nil
}

func specRequiresPart(root string, part int) (bool, error) {
	path := filepath.Join(root, "SPEC.md")
	contents, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("read SPEC.md optional-part activation: %w", err)
	}
	pattern := regexp.MustCompile(fmt.Sprintf(`(?im)^\s*-\s*PART\s+%d:\s*REQUIRED\s*$`, part))
	return pattern.Match(contents), nil
}

func optionalConditionPartEnabled(root, condition string) (bool, error) {
	if !strings.Contains(strings.ToUpper(condition), "OPTIONAL") {
		return false, nil
	}
	partMatch := regexp.MustCompile(`(?i)PART\s+(\d+)`).FindStringSubmatch(condition)
	if len(partMatch) != 2 {
		return false, nil
	}
	part, err := strconv.Atoi(partMatch[1])
	if err != nil {
		return false, fmt.Errorf("parse optional AI.md part number %q: %w", partMatch[1], err)
	}
	return specRequiresPart(root, part)
}

func openAPIRouteKeys(data []byte) (map[string]bool, error) {
	var document struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, fmt.Errorf("decode generated OpenAPI route list: %w", err)
	}
	if document.Paths == nil {
		return nil, fmt.Errorf("generated OpenAPI document has no paths")
	}
	result := make(map[string]bool)
	for path, operations := range document.Paths {
		for method := range operations {
			method = strings.ToUpper(method)
			if method != "GET" && method != "POST" && method != "PUT" && method != "PATCH" && method != "DELETE" {
				continue
			}
			result[method+" "+normalizeInventoryRoute(path)] = true
		}
	}
	return result, nil
}

func validateInventoryPrefixes(rows []inventoryRoute, registered, inventoried map[string]bool) error {
	for _, prefix := range rows {
		if !prefix.Prefix {
			continue
		}
		base := strings.TrimSuffix(prefix.Path, "*")
		count := 0
		for route := range registered {
			parts := strings.SplitN(route, " ", 2)
			if len(parts) == 2 && strings.HasPrefix(parts[1], base) {
				count++
				if !inventoried[route] {
					inventoried[route] = true
				}
			}
		}
		if count == 0 {
			return fmt.Errorf("%s:%d: prefix %s has no registered routes", prefix.File, prefix.Line, prefix.Path)
		}
	}
	return nil
}

func isInternalRoutePath(path string) bool {
	return path == "/healthz" || path == "/server/healthz" || path == "/metrics" || strings.HasPrefix(path, "/metrics/") ||
		path == "/server/metrics" || strings.HasPrefix(path, "/server/metrics/") ||
		path == "/api/metrics" || strings.HasPrefix(path, "/api/metrics/") ||
		strings.HasPrefix(path, "/api/{api_version}/metrics") ||
		strings.Contains(path, "/server/metrics/") || strings.Contains(path, "/server/metrics") ||
		path == "/debug" || strings.HasPrefix(path, "/debug/") || strings.HasSuffix(path, "/tor/control")
}

// parseMethodedRouteTables reads only tables with both a recognized path
// header and an explicit method header. Descriptive tables are ignored.
func parseMethodedRouteTables(file, contents string) ([]inventoryRoute, error) {
	var routes []inventoryRoute
	var headers []string
	var fenced bool
	var condition string
	var webRoutesSection bool
	var apiInventorySection bool
	var pageInventorySection bool
	var lastParagraph string
	var optionalHeadingDepth int
	tableID := 0
	seen := make(map[string]inventoryRoute)
	lines := strings.Split(contents, "\n")
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
			headers = nil
			continue
		}
		if fenced {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			headingDepth := len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
			if headingDepth == 2 {
				webRoutesSection = trimmed == "## Web Routes"
			}
			apiInventorySection = strings.HasPrefix(trimmed, "### API routes")
			pageInventorySection = strings.HasPrefix(trimmed, "### Page routes")
			if strings.Contains(strings.ToUpper(trimmed), "OPTIONAL") {
				condition = trimmed
				optionalHeadingDepth = headingDepth
			} else if optionalHeadingDepth == 0 || headingDepth <= optionalHeadingDepth {
				condition = ""
				optionalHeadingDepth = 0
			}
			headers = nil
			lastParagraph = ""
			continue
		}
		if !strings.HasPrefix(trimmed, "|") {
			if trimmed != "" {
				lastParagraph = strings.ToLower(trimmed)
				upper := strings.ToUpper(trimmed)
				if strings.HasPrefix(upper, "**OPTIONAL") || strings.HasPrefix(upper, "OPTIONAL ") {
					condition = trimmed
				}
				headers = nil
				continue
			}
			if file != "IDEA.md" || (!apiInventorySection && !pageInventorySection) {
				headers = nil
			}
			continue
		}
		cells := splitRouteTableRow(trimmed)
		if len(cells) == 0 || isMarkdownTableHeader(cells) {
			continue
		}
		normalizedCells := normalizeInventoryHeaders(append([]string(nil), cells...))
		if inventoryHeaderIndex(normalizedCells, "web action") >= 0 {
			tableID++
			headers = normalizedCells
			lastParagraph = ""
			continue
		}
		pathHeader := inventoryHeaderIndex(normalizedCells, "endpoint", "path", "route", "api route")
		methodHeader := inventoryHeaderIndex(normalizedCells, "method", "methods")
		if pathHeader >= 0 && (methodHeader >= 0 || webRoutesSection) {
			tableID++
			headers = normalizedCells
			lastParagraph = ""
			continue
		}
		if len(headers) == 0 || strings.Contains(lastParagraph, "example") || strings.Contains(lastParagraph, "illustrative") {
			continue
		}
		webActionIndex := inventoryHeaderIndex(headers, "web action")
		if webActionIndex >= 0 {
			if len(cells) != len(headers) {
				return nil, fmt.Errorf("%s:%d: malformed Web action table row", file, index+1)
			}
			action := strings.TrimSpace(cells[webActionIndex])
			if strings.HasPrefix(action, "`") && strings.HasSuffix(action, "`") {
				action = strings.Trim(action, "`")
			}
			parts := strings.Fields(action)
			if len(parts) != 2 || !regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE)$`).MatchString(parts[0]) || !strings.HasPrefix(parts[1], "/") {
				return nil, fmt.Errorf("%s:%d: malformed Web action cell %q", file, index+1, cells[webActionIndex])
			}
			row := inventoryRoute{Method: parts[0], Path: parts[1], Condition: condition, Class: "action", File: file, Line: index + 1, Table: tableID}
			for _, path := range expandEnumeratedPath(row.Path, row.Method) {
				row.Path = path
				if err := addInventoryRoute(seen, &routes, row); err != nil {
					return nil, err
				}
			}
			continue
		}
		pathIndex := inventoryHeaderIndex(headers, "endpoint", "path", "route", "api route")
		methodIndex := inventoryHeaderIndex(headers, "method", "methods")
		if pathIndex < 0 {
			continue
		}
		if methodIndex < 0 && !webRoutesSection {
			continue
		}
		if len(cells) != len(headers) {
			return nil, fmt.Errorf("%s:%d: malformed route table row: expected %d cells, got %d in %q", file, index+1, len(headers), len(cells), trimmed)
		}
		pathCell := cells[pathIndex]
		pathMatches := inventoryPathPattern.FindAllStringSubmatch(pathCell, -1)
		unmatchedPathText := inventoryPathPattern.ReplaceAllString(pathCell, "")
		if len(pathMatches) == 0 || strings.Trim(unmatchedPathText, " ,\t") != "" {
			return nil, fmt.Errorf("%s:%d: malformed path cell %q; expected comma-separated backticked route paths", file, index+1, pathCell)
		}
		methodCell := "GET"
		nonPage := false
		if methodIndex >= 0 {
			methodCell = strings.Join(strings.Fields(cells[methodIndex]), "")
		}
		if methodIndex < 0 {
			description := strings.ToLower(strings.Join(cells, " "))
			if strings.Contains(description, "post only") {
				methodCell = "POST"
			}
			nonPage = strings.Contains(description, "not a page") || strings.Contains(description, "protocol endpoint")
		}
		if len(pathMatches) == 1 && pathMatches[0][1] != "" && strings.HasSuffix(pathMatches[0][1], "/*") && strings.EqualFold(methodCell, "ALL") {
			row := inventoryRoute{Method: "ALL", Path: pathMatches[0][1], Condition: condition, Class: routeInventoryClass(pathMatches[0][1]), Prefix: true, File: file, Line: index + 1, Table: tableID}
			if err := addInventoryRoute(seen, &routes, row); err != nil {
				return nil, err
			}
			continue
		}
		if strings.EqualFold(methodCell, "ALL") {
			return nil, fmt.Errorf("%s:%d: malformed route row: ALL is valid only for a /* prefix path", file, index+1)
		}
		if !inventoryMethodPattern.MatchString(methodCell) {
			return nil, fmt.Errorf("%s:%d: malformed method cell %q; expected GET, POST, PUT, PATCH, DELETE separated by / or ,", file, index+1, methodCell)
		}
		methods := strings.FieldsFunc(methodCell, func(r rune) bool { return r == '/' || r == ',' })
		if len(pathMatches) > 1 && len(methods) > 1 && len(methods) != len(pathMatches) {
			return nil, fmt.Errorf("%s:%d: method and path counts do not match in route row", file, index+1)
		}
		for pathIndex, pathMatch := range pathMatches {
			path := pathMatch[1]
			rowMethods := methods
			if len(pathMatches) > 1 && len(methods) == len(pathMatches) {
				rowMethods = methods[pathIndex : pathIndex+1]
			}
			for _, method := range rowMethods {
				for _, optionalPath := range expandOptionalPaths(path) {
					for _, path := range expandEnumeratedPath(optionalPath, method) {
						class := routeInventoryClass(path)
						rowCondition := condition
						description := strings.ToLower(strings.Join(cells, " "))
						if strings.Contains(description, "when billing is enabled") {
							rowCondition = "billing is enabled"
						}
						if mountedIndex := inventoryHeaderIndex(headers, "x-mounted-when", "mounted-when"); mountedIndex >= 0 {
							rowCondition = strings.TrimSpace(cells[mountedIndex])
						}
						required := routeInventoryMountedWhen(path)
						optionalFeature := strings.Contains(strings.ToUpper(condition), "OPTIONAL") && !strings.Contains(strings.ToUpper(condition), "PART 34") || strings.Contains(strings.ToLower(condition), "is declared")
						if required != "" && (required != "users.enabled" || !optionalFeature) && !strings.Contains(strings.ToUpper(rowCondition), "PART ") {
							rowCondition = required
						}
						if apiInventorySection && class != "internal" {
							class = "api"
						}
						if pageInventorySection {
							class = "page"
						}
						if webRoutesSection {
							class = routeInventoryClass(path)
						}
						pathClass := routeInventoryClass(path)
						if actionIndex := inventoryHeaderIndex(headers, "page or action"); actionIndex >= 0 {
							switch strings.ToLower(strings.TrimSpace(cells[actionIndex])) {
							case "page":
								class = "page"
							case "action", "form action":
								class = "action"
							case "download", "static", "static resource":
								class = "static"
							}
						}
						if strings.Contains(description, "not a page") || strings.Contains(description, "protocol endpoint") || strings.Contains(description, "redirect →") || strings.Contains(description, "redirect to ") || pathClass == "action" {
							class = "action"
						} else if strings.Contains(description, "download") || strings.Contains(description, "attachment") {
							if actionIndex := inventoryHeaderIndex(headers, "page or action"); actionIndex < 0 || !strings.EqualFold(strings.TrimSpace(cells[actionIndex]), "page") {
								class = "static"
							}
						} else if pathClass == "static" || pathClass == "api" || pathClass == "internal" {
							class = pathClass
						}
						if inventoryHeaderIndex(headers, "page") >= 0 {
							class = "page"
						}
						if nonPage {
							class = "action"
						}
						row := inventoryRoute{Method: method, Path: path, Condition: rowCondition, Class: class, File: file, Line: index + 1, Table: tableID}
						row.Authentication = inventoryRouteCell(headers, cells, "authentication", "auth")
						row.GraphQLField = inventoryRouteCell(headers, cells, "graphql field")
						row.Purpose = inventoryRouteCell(headers, cells, "purpose")
						row.Request = inventoryRouteCell(headers, cells, "request summary", "request")
						row.Response = inventoryRouteCell(headers, cells, "response summary", "response")
						if err := addInventoryRoute(seen, &routes, row); err != nil {
							return nil, err
						}
					}
				}
			}
		}
	}
	return routes, nil
}

func inventoryRouteCell(headers, cells []string, names ...string) string {
	index := inventoryHeaderIndex(headers, names...)
	if index < 0 || index >= len(cells) {
		return ""
	}
	return strings.Trim(strings.TrimSpace(cells[index]), "`")
}

func routeInventoryClass(path string) string {
	if isInternalRoutePath(path) {
		return "internal"
	}
	if strings.HasPrefix(path, "/api/") || path == "/mcp" || path == "/server/auth/oidc/{provider}/backchannel-logout" {
		return "api"
	}
	if strings.HasPrefix(path, "/ws/") || strings.HasSuffix(path, "/ws") {
		return "action"
	}
	if path == "/server/preferences/sync/import" {
		return "action"
	}
	if strings.HasPrefix(path, "/server/auth/saml/") && strings.HasSuffix(path, "/metadata") {
		return "static"
	}
	if strings.HasPrefix(path, "/server/auth/saml/") && (strings.Contains(path, "/slo") || !strings.Contains(strings.TrimPrefix(path, "/server/auth/saml/"), "/")) || strings.HasPrefix(path, "/server/auth/oidc/") && (strings.HasSuffix(path, "/callback") || !strings.Contains(strings.TrimPrefix(path, "/server/auth/oidc/"), "/")) {
		return "action"
	}
	if isStaticPagePath(path) {
		return "static"
	}
	return "page"
}

func isStaticPagePath(path string) bool {
	for _, prefix := range []string{"/assets/", "/static/", "/uploads/", "/server/docs/graphql/assets/", "/server/docs/swagger/", "/cli/binaries/", "/locales/", "/.well-known/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	for _, suffix := range []string{".ico", ".json", ".txt", ".xml", ".asc", ".js", ".css", ".map"} {
		if strings.HasSuffix(path, suffix) {
			return true
		}
	}
	return false
}

func addInventoryRoute(seen map[string]inventoryRoute, routes *[]inventoryRoute, row inventoryRoute) error {
	key := fmt.Sprintf("%d:%s %s", row.Table, row.Method, normalizeInventoryRoute(row.Path))
	if previous, exists := seen[key]; exists {
		if previous.Condition == row.Condition && previous.Class == row.Class && previous.Prefix == row.Prefix {
			return nil
		}
		return fmt.Errorf("%s:%d: duplicate route %s (first declared at %s:%d)", row.File, row.Line, key, previous.File, previous.Line)
	}
	seen[key] = row
	*routes = append(*routes, row)
	return nil
}

func isMarkdownTableHeader(cells []string) bool {
	for _, cell := range cells {
		if strings.Trim(cell, "-:") != "" {
			return false
		}
	}
	return true
}

func splitRouteTableRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := make([]string, 0, strings.Count(line, "|")+1)
	start := 0
	codeTicks := 0
	for index := 0; index < len(line); index++ {
		switch line[index] {
		case '\\':
			if index+1 < len(line) && line[index+1] == '|' {
				index++
			}
		case '`':
			run := 1
			for index+run < len(line) && line[index+run] == '`' {
				run++
			}
			switch codeTicks {
			case 0:
				codeTicks = run
			case run:
				codeTicks = 0
			}
			index += run - 1
		case '|':
			if codeTicks == 0 {
				parts = append(parts, line[start:index])
				start = index + 1
			}
		}
	}
	parts = append(parts, line[start:])
	for index := range parts {
		parts[index] = strings.TrimSpace(strings.ReplaceAll(parts[index], `\|`, "|"))
	}
	return parts
}

func normalizeInventoryHeaders(cells []string) []string {
	for i := range cells {
		cells[i] = strings.ToLower(strings.Trim(strings.TrimSpace(cells[i]), "`"))
	}
	return cells
}

func inventoryHeaderIndex(headers []string, names ...string) int {
	for index, header := range headers {
		for _, name := range names {
			if header == name {
				return index
			}
		}
	}
	return -1
}

func expandOptionalPaths(path string) []string {
	open := strings.Index(path, "[")
	close := strings.Index(path, "]")
	if open < 0 || close <= open {
		return []string{path}
	}
	return []string{path[:open] + path[close+1:], path[:open] + path[open+1:close] + path[close+1:]}
}

func expandEnumeratedPath(path string, methods ...string) []string {
	placeholder := ""
	var values []string
	switch {
	case strings.Contains(path, "/security/auth/") && strings.Contains(path, "{kind}"):
		placeholder = "{kind}"
		values = []string{"oidc", "ldap", "saml"}
	case strings.Contains(path, "/pages/{page}"):
		placeholder = "{page}"
		values = []string{"about", "privacy", "contact", "help", "terms"}
		deleteMethod := len(methods) > 0 && methods[0] == "DELETE"
		if deleteMethod || strings.HasSuffix(path, "/delete") || strings.HasSuffix(path, "/preview") {
			values = []string{"about", "privacy", "help", "terms"}
		}
	default:
		return []string{path}
	}
	paths := make([]string, 0, len(values))
	for _, value := range values {
		paths = append(paths, strings.ReplaceAll(path, placeholder, value))
	}
	return paths
}
