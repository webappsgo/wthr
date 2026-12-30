// Package route defines the authoritative HTTP route and rendered-page
// registries.
package route

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
)

const (
	KindAPI      = "api"
	KindPage     = "page"
	KindInternal = "internal"
)

var (
	validMethods = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}
	apiPath      = regexp.MustCompile(`^/api(?:/|$)`)
)

// Route describes one HTTP method/path pair and all metadata consumers need.
type Route struct {
	Method             string
	Kind               string
	Path               string
	ContractIncomplete bool
	OperationID        string
	Summary            string
	Auth               string
	Listed             bool
	Internal           bool
	MountedWhen        string
	Request            any
	RequestMediaType   string
	Response           any
	ErrorResponse      any
	ResponseStatus     int
	ResponseMediaTypes []string
	QueryParameters    []QueryParameter
	Primary            string
	Message            string
	Binary             string
	Stream             string
	Handler            http.HandlerFunc
}

// QueryParameter describes one query parameter in the generated API contract.
type QueryParameter struct {
	Name        string
	Description string
	Required    bool
	Schema      map[string]interface{}
}

// Conditions resolves named, stable mount predicates.
type Conditions map[string]bool

// Registry owns route definitions and mounts enabled routes into a chi router.
type Registry struct {
	router          chi.Router
	conditions      Conditions
	pathValues      map[string]string
	canonicalPrefix string
	runtimePrefix   string
	catalog         *registryCatalog
}

type registryCatalog struct {
	routes     []Route
	seen       map[string]struct{}
	operations map[string]struct{}
}

func NewRegistry(router chi.Router, conditions Conditions, options ...RegistryOption) *Registry {
	copyOfConditions := make(Conditions, len(conditions))
	for name, enabled := range conditions {
		copyOfConditions[name] = enabled
	}
	registry := &Registry{router: router, conditions: copyOfConditions, pathValues: make(map[string]string), catalog: &registryCatalog{seen: make(map[string]struct{}), operations: make(map[string]struct{})}}
	for _, option := range options {
		option(registry)
	}
	return registry
}

// Subrouter creates a scoped registration view that mounts canonical full
// paths relative to a router group while sharing the root route catalog.
func (r *Registry) Subrouter(router chi.Router, canonicalPrefix, runtimePrefix string) *Registry {
	if r == nil {
		return nil
	}
	child := &Registry{
		router:          router,
		conditions:      r.conditions,
		pathValues:      r.pathValues,
		canonicalPrefix: strings.TrimSuffix(canonicalPrefix, "/"),
		runtimePrefix:   strings.TrimSuffix(runtimePrefix, "/"),
		catalog:         r.catalog,
	}
	return child
}

type RegistryOption func(*Registry)

// WithPrefix configures a registry attached to a mounted subrouter. Route.Path
// remains the canonical full path; the router receives the suffix beneath the
// canonical prefix with runtime path parameters substituted.
func WithPrefix(canonical, runtime string, values map[string]string) RegistryOption {
	return func(registry *Registry) {
		registry.canonicalPrefix = strings.TrimSuffix(canonical, "/")
		registry.runtimePrefix = strings.TrimSuffix(runtime, "/")
		for name, value := range values {
			registry.pathValues[name] = value
		}
	}
}

// SetCondition updates a runtime mount predicate before its routes are added.
func (r *Registry) SetCondition(name string, enabled bool) error {
	if r == nil || name == "" {
		return fmt.Errorf("invalid route condition")
	}
	if len(r.catalog.routes) > 0 {
		return fmt.Errorf("route conditions must be set before routes are added")
	}
	r.conditions[name] = enabled
	return nil
}

// Add validates a route, records it once, and mounts it when its condition is
// enabled. The route remains in Routes when an optional condition is false.
func (r *Registry) Add(route Route) error {
	if r == nil {
		return fmt.Errorf("route registry is nil")
	}
	if route.ContractIncomplete {
		return nil
	}
	if err := validate(route, r.conditions); err != nil {
		return err
	}
	mounted := route.MountedWhen == "" || r.conditions[route.MountedWhen]
	if mounted && r.router == nil {
		return fmt.Errorf("route %s %s has no router", route.Method, route.Path)
	}
	mountPath := ""
	if mounted {
		var err error
		if route.Path == "/sitemap-{n}.xml" {
			mountPath = "/sitemap-*"
		} else {
			mountPath, err = r.mountPath(route.Path)
		}
		if err != nil {
			return err
		}
	}
	key := route.Method + " " + route.Path
	if _, exists := r.catalog.seen[key]; exists {
		return fmt.Errorf("duplicate route %s", key)
	}
	if route.Kind == KindAPI {
		if _, exists := r.catalog.operations[route.OperationID]; exists {
			return fmt.Errorf("duplicate API operation ID %q", route.OperationID)
		}
	}
	r.catalog.seen[key] = struct{}{}
	if route.Kind == KindAPI {
		r.catalog.operations[route.OperationID] = struct{}{}
	}
	r.catalog.routes = append(r.catalog.routes, route)
	if !mounted {
		return nil
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		captureResponseShape(request.Context(), route)
		request = request.WithContext(context.WithValue(request.Context(), routeContextKey{}, route))
		if metadataWriter, ok := w.(interface{ SetRouteMetadata(Route) }); ok {
			metadataWriter.SetRouteMetadata(route)
		}
		if route.Method == http.MethodGet && request.Method == http.MethodHead {
			headWriter := newHeadResponseWriter(w)
			route.Handler(headWriter, request)
			headWriter.commit()
			return
		}
		route.Handler(w, request)
	})
	switch route.Method {
	case http.MethodGet:
		r.router.Method(http.MethodGet, mountPath, handler)
		r.router.Method(http.MethodHead, mountPath, handler)
	case http.MethodPost:
		r.router.Method(http.MethodPost, mountPath, handler)
	case http.MethodPut:
		r.router.Method(http.MethodPut, mountPath, handler)
	case http.MethodPatch:
		r.router.Method(http.MethodPatch, mountPath, handler)
	case http.MethodDelete:
		r.router.Method(http.MethodDelete, mountPath, handler)
	}
	return nil
}

type headResponseWriter struct {
	http.ResponseWriter
	header http.Header
	status int
}

func newHeadResponseWriter(w http.ResponseWriter) *headResponseWriter {
	return &headResponseWriter{ResponseWriter: w, header: w.Header().Clone()}
}

func (w *headResponseWriter) Header() http.Header {
	return w.header
}

func (w *headResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *headResponseWriter) Write(body []byte) (int, error) {
	if w.Header().Get("Content-Type") == "" && len(body) > 0 {
		prefix := body
		if len(prefix) > 512 {
			prefix = prefix[:512]
		}
		w.Header().Set("Content-Type", http.DetectContentType(prefix))
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return len(body), nil
}

func (w *headResponseWriter) ReadFrom(reader io.Reader) (int64, error) {
	prefix := make([]byte, 512)
	count, err := io.ReadFull(reader, prefix)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return int64(count), err
	}
	if count > 0 {
		if _, writeErr := w.Write(prefix[:count]); writeErr != nil {
			return int64(count), writeErr
		}
	}
	rest, copyErr := io.Copy(io.Discard, reader)
	return int64(count) + rest, copyErr
}

func (w *headResponseWriter) commit() {
	for key, values := range w.header {
		if strings.EqualFold(key, "Set-Cookie") {
			continue
		}
		w.ResponseWriter.Header()[key] = append([]string(nil), values...)
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.ResponseWriter.WriteHeader(w.status)
}

func (w *headResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (r *Registry) mountPath(path string) (string, error) {
	local := path
	if r.canonicalPrefix != "" {
		if path == r.canonicalPrefix {
			local = "/"
		} else if strings.HasPrefix(path, r.canonicalPrefix+"/") {
			local = strings.TrimPrefix(path, r.canonicalPrefix)
		} else {
			return "", fmt.Errorf("route %s is outside registry prefix %s", path, r.canonicalPrefix)
		}
	}
	for name, value := range r.pathValues {
		local = strings.ReplaceAll(local, "{"+name+"}", value)
	}
	return local, nil
}

// RuntimePath returns the active, configured path corresponding to a
// canonical route path.
func (r *Registry) RuntimePath(path string) (string, error) {
	if r == nil {
		return "", fmt.Errorf("route registry is nil")
	}
	local, err := r.mountPath(path)
	if err != nil {
		return "", err
	}
	if r.runtimePrefix == "" || r.canonicalPrefix == "" {
		return local, nil
	}
	if local == "/" {
		return r.runtimePrefix, nil
	}
	return r.runtimePrefix + local, nil
}

func validate(route Route, conditions Conditions) error {
	if !validMethods[route.Method] {
		return fmt.Errorf("invalid route method %q for %q", route.Method, route.Path)
	}
	if route.Path == "" || !strings.HasPrefix(route.Path, "/") || (strings.HasSuffix(route.Path, "/") && route.Path != "/") {
		return fmt.Errorf("invalid route path %q", route.Path)
	}
	if route.Handler == nil {
		return fmt.Errorf("route %s %s has no handler", route.Method, route.Path)
	}
	if route.MountedWhen != "" {
		if _, ok := conditions[route.MountedWhen]; !ok {
			return fmt.Errorf("route %s %s uses unknown mount condition %q", route.Method, route.Path, route.MountedWhen)
		}
	}
	if route.Internal != (route.Kind == KindInternal) {
		return fmt.Errorf("route %s %s Internal must match Kind", route.Method, route.Path)
	}
	expected := expectedKind(route.Path, route.Kind)
	if route.Kind != expected {
		return fmt.Errorf("route %s %s kind %q contradicts path class %q", route.Method, route.Path, route.Kind, expected)
	}
	if route.Kind == KindAPI && (route.OperationID == "" || route.Summary == "") {
		return fmt.Errorf("API route %s %s requires operation ID and summary", route.Method, route.Path)
	}
	if route.ResponseStatus != 0 && route.ResponseStatus != http.StatusOK && route.ResponseStatus != http.StatusCreated && route.ResponseStatus != http.StatusAccepted && route.ResponseStatus != http.StatusNoContent {
		return fmt.Errorf("route %s %s has unsupported response status %d", route.Method, route.Path, route.ResponseStatus)
	}
	if route.ResponseStatus == http.StatusNoContent && (route.Response != nil || route.Binary != "") {
		return fmt.Errorf("204 route %s %s cannot declare a response model or binary body", route.Method, route.Path)
	}
	if route.Stream != "" && (route.Response != nil || route.Binary != "" || route.ResponseStatus == http.StatusNoContent) {
		return fmt.Errorf("route %s %s has conflicting stream and response metadata", route.Method, route.Path)
	}
	if route.Stream != "" && route.Stream != "text/event-stream" && route.Stream != "websocket" {
		return fmt.Errorf("route %s %s has unsupported stream metadata %q", route.Method, route.Path, route.Stream)
	}
	if len(route.ResponseMediaTypes) > 0 && (route.Kind != KindAPI || route.Response == nil || route.Binary != "") {
		return fmt.Errorf("route %s %s response media types require a non-binary API response model", route.Method, route.Path)
	}
	if route.Auth != "none" && route.Auth != "owner" && route.Auth != "operator" && route.Auth != "token" && route.Auth != "service" && route.Auth != "signed" {
		return fmt.Errorf("route %s %s has invalid auth %q", route.Method, route.Path, route.Auth)
	}
	if route.Internal && route.Listed {
		return fmt.Errorf("internal route %s %s cannot be listed", route.Method, route.Path)
	}
	if route.Listed && (route.Auth == "operator" || route.Auth == "service") {
		return fmt.Errorf("route %s %s with %q auth cannot be listed", route.Method, route.Path, route.Auth)
	}
	return nil
}

func expectedKind(path, declaredKind string) string {
	if path == "/server/auth/oidc/{provider}/backchannel-logout" {
		return KindAPI
	}
	if strings.HasPrefix(path, "/metrics") || strings.HasPrefix(path, "/server/metrics") ||
		strings.HasPrefix(path, "/api/metrics") || strings.Contains(path, "/server/metrics") ||
		strings.HasPrefix(path, "/debug/") || strings.Contains(path, "/debug/") {
		return KindInternal
	}
	if apiPath.MatchString(path) || path == "/mcp" {
		return KindAPI
	}
	if declaredKind == KindAPI {
		return KindAPI
	}
	return KindPage
}

// Routes returns a copy of all route definitions, including disabled optional
// routes, in registration order.
func (r *Registry) Routes() []Route {
	if r == nil {
		return nil
	}
	return append([]Route(nil), r.catalog.routes...)
}

// MountedRoutes returns only routes enabled by the registry's conditions.
func (r *Registry) MountedRoutes() []Route {
	var routes []Route
	for _, candidate := range r.Routes() {
		if candidate.MountedWhen == "" || r.conditions[candidate.MountedWhen] {
			routes = append(routes, candidate)
		}
	}
	return routes
}

// OpenAPIRoutes returns listed API routes for the generated OpenAPI superset.
// Mount predicates are retained so generators can emit x-mounted-when.
func (r *Registry) OpenAPIRoutes() []Route {
	var routes []Route
	for _, candidate := range r.Routes() {
		if candidate.Kind == KindAPI && candidate.Listed && !candidate.Internal && candidate.Auth != "service" {
			routes = append(routes, candidate)
		}
	}
	return routes
}

func (r *Registry) ServedOpenAPIRoutes() []Route {
	var routes []Route
	for _, candidate := range r.MountedRoutes() {
		if candidate.Kind == KindAPI && candidate.Listed && !candidate.Internal && candidate.Auth != "service" {
			routes = append(routes, candidate)
		}
	}
	return routes
}

// LLMSRoutes returns the public and authenticated routes that are listed for
// clients, excluding internal and service-only endpoints.
func (r *Registry) LLMSRoutes() []Route {
	var routes []Route
	for _, candidate := range r.MountedRoutes() {
		if candidate.Listed && !candidate.Internal && candidate.Auth != "service" && candidate.Auth != "operator" {
			routes = append(routes, candidate)
		}
	}
	return routes
}

// MCPRoutes returns API tools visible to the caller's authorization class.
func (r *Registry) MCPRoutes(auth string) []Route {
	var routes []Route
	for _, candidate := range r.MountedRoutes() {
		if candidate.Kind != KindAPI || candidate.Internal || candidate.Auth == "service" {
			continue
		}
		if strings.HasPrefix(candidate.Path, "/api/{api_version}/server/preferences") {
			continue
		}
		if candidate.Path == "/mcp" || candidate.Path == "/api/mcp" || candidate.Path == "/api/{api_version}/server/mcp" {
			continue
		}
		if candidate.Auth == "operator" && auth != "operator" {
			continue
		}
		if candidate.Auth == "owner" && auth != "owner" && auth != "operator" {
			continue
		}
		if candidate.Auth == "token" && auth != "token" && auth != "owner" && auth != "operator" {
			continue
		}
		routes = append(routes, candidate)
	}
	return routes
}

// Find returns a registered method/path definition.
func (r *Registry) Find(method, path string) (Route, bool) {
	for _, candidate := range r.Routes() {
		if candidate.Method == method && candidate.Path == path {
			return candidate, true
		}
	}
	return Route{}, false
}

type routeContextKey struct{}

// ResponseShapeCapture lets the output sanitizer receive the selected route's
// declared response model without depending on ResponseWriter middleware order.
type ResponseShapeCapture struct {
	Route Route
	Set   bool
}

type responseShapeCaptureKey struct{}

// WithResponseShapeCapture attaches a request-scoped response shape receiver.
func WithResponseShapeCapture(ctx context.Context, capture *ResponseShapeCapture) context.Context {
	return context.WithValue(ctx, responseShapeCaptureKey{}, capture)
}

func captureResponseShape(ctx context.Context, route Route) {
	capture, ok := ctx.Value(responseShapeCaptureKey{}).(*ResponseShapeCapture)
	if ok && capture != nil {
		capture.Route = route
		capture.Set = true
	}
}

func FromContext(ctx context.Context) (Route, bool) {
	route, ok := ctx.Value(routeContextKey{}).(Route)
	return route, ok
}
