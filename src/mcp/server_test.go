package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	_ "modernc.org/sqlite"
)

func newTransportTestServer(router chi.Router, cfg *config.AppConfig) *Server {
	server := NewServer(router, cfg, nil, "test")
	server.SetAuthMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := reqctx.SetValue(r.Context(), "user", &model.User{Role: "user"})
			ctx = reqctx.SetValue(ctx, "token", &model.Token{Scope: model.ScopeRead})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	})
	return server
}

func TestToolsListUsesRegisteredAPIRoutes(t *testing.T) {
	router := chi.NewRouter()
	routes := testRouteRegistry(router)
	addTestRoute(t, routes, serverroute.Route{Method: http.MethodGet, Kind: serverroute.KindAPI, Path: "/api/{api_version}/weather/{location}", OperationID: "getWeatherLocation", Summary: "Get weather for a location", Auth: "none", Listed: true, Handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }})
	addTestRoute(t, routes, serverroute.Route{Method: http.MethodGet, Kind: serverroute.KindAPI, Path: "/api/{api_version}/users/settings", OperationID: "getUserSettings", Summary: "Get user settings", Auth: "owner", Listed: true, Handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }})
	addTestRoute(t, routes, serverroute.Route{Method: http.MethodGet, Kind: serverroute.KindAPI, Path: "/api/{api_version}/server/administration/status", OperationID: "getAdminStatus", Summary: "Get admin status", Auth: "operator", Listed: false, Handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }})
	server := newTransportTestServer(router, nil)
	server.SetRouteRegistry(routes)
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", modernVersion)
	request.Header.Set("Mcp-Method", "tools/list")
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("tools/list status = %d, want 200: %s", response.Code, response.Body.String())
	}
	var body struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Result.Tools) != 2 || body.Result.Tools[0].Name != "getUserSettings" || body.Result.Tools[1].Name != "getWeatherLocation" {
		t.Fatalf("tools = %#v, want public and authenticated read operations, but no operator operation", body.Result.Tools)
	}
}

func TestMCPRejectsMissingAuthWithJSONRPCError(t *testing.T) {
	server := NewServer(chi.NewRouter(), nil, nil, "test")
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"tools/list"}`))
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("status/header = %d / %q, want 401 with Bearer challenge", response.Code, response.Header().Get("WWW-Authenticate"))
	}
	if !strings.Contains(response.Body.String(), `"id":7`) || !strings.Contains(response.Body.String(), `"code":-32001`) || strings.Contains(response.Body.String(), `"ok":false`) {
		t.Fatalf("auth failure is not a generic JSON-RPC error: %s", response.Body.String())
	}
}

func TestMCPAuthFailureDoesNotDiscloseCredential(t *testing.T) {
	server := NewServer(chi.NewRouter(), nil, nil, "test")
	server.SetAuthMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="wthr", error="invalid_token"`)
			http.Error(w, "invalid token value leaked", http.StatusUnauthorized)
		})
	})
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":8,"method":"tools/list"}`))
	request.Header.Set("Authorization", "Bearer secret-value")
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || strings.Contains(response.Body.String(), "secret-value") || strings.Contains(response.Body.String(), "invalid token value leaked") {
		t.Fatalf("auth failure leaked middleware details: %d %s", response.Code, response.Body.String())
	}
}

func TestMCPToolVisibilityFollowsTokenScope(t *testing.T) {
	router := chi.NewRouter()
	routes := testRouteRegistry(router)
	for _, route := range []serverroute.Route{
		{Method: http.MethodGet, Kind: serverroute.KindAPI, Path: "/api/{api_version}/weather", OperationID: "getWeather", Summary: "Read weather", Auth: "none", Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})},
		{Method: http.MethodPost, Kind: serverroute.KindAPI, Path: "/api/{api_version}/locations", OperationID: "createLocation", Summary: "Create location", Auth: "token", Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})},
		{Method: http.MethodDelete, Kind: serverroute.KindAPI, Path: "/api/{api_version}/locations/{id}", OperationID: "deleteLocation", Summary: "Delete location", Auth: "token", Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})},
	} {
		addTestRoute(t, routes, route)
	}
	server := NewServer(router, nil, nil, "test")
	server.SetRouteRegistry(routes)
	for _, tc := range []struct {
		scope string
		want  []string
	}{{model.ScopeRead, []string{"getWeather"}}, {model.ScopeReadWrite, []string{"createLocation", "getWeather"}}, {model.ScopeGlobal, []string{"createLocation", "deleteLocation", "getWeather"}}} {
		ctx := reqctx.SetValue(context.Background(), "user", &model.User{Role: "user"})
		ctx = reqctx.SetValue(ctx, "token", &model.Token{Scope: tc.scope})
		got := server.mcpRoutesForRequest(httptest.NewRequest(http.MethodPost, "/mcp", nil).WithContext(ctx))
		var names []string
		for _, route := range got {
			names = append(names, route.OperationID)
		}
		sort.Strings(names)
		if strings.Join(names, ",") != strings.Join(tc.want, ",") {
			t.Errorf("scope %q tools = %v, want %v", tc.scope, names, tc.want)
		}
	}
}

func TestMCPSharedTokenValidatorRejectsExpiredAndRevokedTokens(t *testing.T) {
	seed := time.Now().UnixNano()
	serverDB, err := sql.Open("sqlite", fmt.Sprintf("file:mcp_server_%d?mode=memory&cache=shared", seed))
	if err != nil {
		t.Fatalf("open server test database: %v", err)
	}
	t.Cleanup(func() { _ = serverDB.Close() })
	if _, err := serverDB.Exec(database.ServerSchema); err != nil {
		t.Fatalf("apply server schema: %v", err)
	}
	usersDB, err := sql.Open("sqlite", fmt.Sprintf("file:mcp_users_%d?mode=memory&cache=shared", seed+1))
	if err != nil {
		t.Fatalf("open users test database: %v", err)
	}
	t.Cleanup(func() { _ = usersDB.Close() })
	if _, err := usersDB.Exec(database.UsersSchema); err != nil {
		t.Fatalf("apply users schema: %v", err)
	}
	database.SetGlobalDualDB(&database.DualDB{Server: serverDB, Users: usersDB})
	t.Cleanup(func() { database.SetGlobalDualDB(nil) })
	if _, err := usersDB.Exec(`INSERT INTO users (id, username, email, password_hash) VALUES (19, 'mcpuser', 'mcpuser@example.test', 'argon2id$test')`); err != nil {
		t.Fatalf("insert token owner: %v", err)
	}
	tokenModel := &model.TokenModelV2{Store: database.GetUsersStore()}
	valid, err := tokenModel.CreateToken(model.OwnerTypeUser, 19, "valid MCP", model.ScopeRead, 0)
	if err != nil {
		t.Fatalf("create valid token: %v", err)
	}
	expired, err := tokenModel.CreateToken(model.OwnerTypeUser, 19, "expired MCP", model.ScopeRead, 0)
	if err != nil {
		t.Fatalf("create expired-token fixture: %v", err)
	}
	if _, err := usersDB.Exec(`UPDATE tokens SET expires_at = ? WHERE id = ?`, time.Now().Add(-time.Minute), expired.ID); err != nil {
		t.Fatalf("expire token fixture: %v", err)
	}
	revoked, err := tokenModel.CreateToken(model.OwnerTypeUser, 19, "revoked MCP", model.ScopeRead, 0)
	if err != nil {
		t.Fatalf("create revoked-token fixture: %v", err)
	}
	if _, err := usersDB.Exec(`DELETE FROM tokens WHERE id = ?`, revoked.ID); err != nil {
		t.Fatalf("revoke token fixture: %v", err)
	}
	server := NewServer(chi.NewRouter(), nil, database.GetServerStore(), "test")
	server.SetAuthMiddleware(middleware.TokenAuthMiddleware(database.GetServerStore(), database.GetUsersStore()))
	for _, tc := range []struct {
		name   string
		token  string
		status int
	}{{"valid", valid.Token, http.StatusOK}, {"expired", expired.Token, http.StatusUnauthorized}, {"revoked", revoked.Token, http.StatusUnauthorized}} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}`))
			request.Header.Set("Authorization", "Bearer "+tc.token)
			request.Header.Set("Accept", "application/json, text/event-stream")
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("MCP-Protocol-Version", modernVersion)
			request.Header.Set("Mcp-Method", "tools/list")
			response := httptest.NewRecorder()
			server.ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", response.Code, tc.status, response.Body.String())
			}
			if tc.status == http.StatusUnauthorized && (!strings.Contains(response.Body.String(), `"jsonrpc":"2.0"`) || strings.Contains(response.Body.String(), tc.token)) {
				t.Fatalf("rejected token response is not safe JSON-RPC: %s", response.Body.String())
			}
		})
	}
}

func TestCallToolDispatchesIntoRegisteredRouter(t *testing.T) {
	router := chi.NewRouter()
	apiRouter := chi.NewRouter()
	router.Mount("/api/v1", apiRouter)
	routes := testRouteRegistry(apiRouter)
	addTestRoute(t, routes, serverroute.Route{Method: http.MethodGet, Kind: serverroute.KindAPI, Path: "/api/{api_version}/weather/{location}", OperationID: "getWeatherLocation", Summary: "Get weather for a location", Auth: "none", Listed: true, Handler: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"location":"` + chi.URLParam(r, "location") + `"}`))
	}})
	server := newTransportTestServer(router, nil)
	server.SetRouteRegistry(routes)
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":"c1","method":"tools/call","_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"},"params":{"name":"getWeatherLocation","arguments":{"location":"New York"}}}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", modernVersion)
	request.Header.Set("Mcp-Method", "tools/call")
	request.Header.Set("Mcp-Name", "getWeatherLocation")
	request.Header.Set("Cookie", "weather_session=must-not-be-forwarded")
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("tools/call status = %d, want 200: %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `New York`) {
		t.Fatalf("tool result did not contain dispatched response: %s", response.Body.String())
	}
}

func TestMethodAndOriginValidation(t *testing.T) {
	server := newTransportTestServer(chi.NewRouter(), nil)
	get := httptest.NewRecorder()
	server.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/mcp", nil))
	if get.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", get.Code)
	}
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "https://attacker.invalid")
	request.Header.Set("Accept", "application/json, text/event-stream")
	post := httptest.NewRecorder()
	server.ServeHTTP(post, request)
	if post.Code != http.StatusForbidden {
		t.Fatalf("invalid Origin status = %d, want 403", post.Code)
	}
}

func TestConfiguredOriginMatchesSchemeAndDefaultPort(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Server.FQDN = "weather.example"
	cfg.Server.SSL.Enabled = true
	server := newTransportTestServer(chi.NewRouter(), cfg)
	request := httptest.NewRequest(http.MethodPost, "http://backend.internal:8080/mcp", nil)
	request.Header.Set("Origin", "https://weather.example")
	if !server.validOrigin(request) {
		t.Fatal("configured HTTPS origin should be accepted")
	}
	request.Header.Set("Origin", "https://weather.example:8443")
	if server.validOrigin(request) {
		t.Fatal("configured FQDN on an unconfigured port should be rejected")
	}
	request.Header.Set("Origin", "http://weather.example")
	if server.validOrigin(request) {
		t.Fatal("configured FQDN on the wrong scheme should be rejected")
	}
}

func TestModernDiscoveryAndStatelessToolsList(t *testing.T) {
	server := newTransportTestServer(chi.NewRouter(), nil)
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"server/discover","_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", "2026-07-28")
	request.Header.Set("Mcp-Method", "server/discover")
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("server/discover status = %d, want 200: %s", response.Code, response.Body.String())
	}
	var body struct {
		Result struct {
			SupportedVersions []string                   `json:"supportedVersions"`
			ResultType        string                     `json:"resultType"`
			TTL               int                        `json:"ttlMs"`
			CacheScope        string                     `json:"cacheScope"`
			Meta              map[string]json.RawMessage `json:"_meta"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !contains(body.Result.SupportedVersions, modernVersion) || body.Result.ResultType != "complete" || body.Result.TTL != 0 || body.Result.CacheScope != "private" {
		t.Fatalf("discover result missing modern protocol fields: %#v", body.Result)
	}
	if _, ok := body.Result.Meta["io.modelcontextprotocol/serverInfo"]; !ok {
		t.Fatalf("discover result missing server identity metadata: %#v", body.Result.Meta)
	}

	request = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list","_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", "2026-07-28")
	request.Header.Set("Mcp-Method", "tools/list")
	request.Header.Set("Mcp-Method", "tools/list")
	response = httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"ttlMs":0`) || !strings.Contains(response.Body.String(), `"resultType":"complete"`) {
		t.Fatalf("modern tools/list response missing protocol fields: status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestModernProtocolRejectsHeaderMismatchAndUnsupportedVersion(t *testing.T) {
	server := newTransportTestServer(chi.NewRouter(), nil)
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", "2026-07-28")
	request.Header.Set("Mcp-Method", "tools/call")
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":-32020`) {
		t.Fatalf("mismatched header status/body = %d %s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"server/discover","_meta":{"io.modelcontextprotocol/protocolVersion":"2099-01-01"}}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", "2099-01-01")
	request.Header.Set("Mcp-Method", "server/discover")
	response = httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":-32022`) || !strings.Contains(response.Body.String(), modernVersion) {
		t.Fatalf("unsupported version status/body = %d %s", response.Code, response.Body.String())
	}

	for _, method := range []string{"initialize", "ping"} {
		request = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"`+method+`","_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"},"params":{"protocolVersion":"2026-07-28"}}`))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		request.Header.Set("MCP-Protocol-Version", "2026-07-28")
		request.Header.Set("Mcp-Method", method)
		response = httptest.NewRecorder()
		server.ServeHTTP(response, request)
		wantStatus, wantCode := http.StatusNotFound, `"code":-32601`
		if method == "initialize" {
			wantStatus, wantCode = http.StatusBadRequest, `"code":-32022`
		}
		if response.Code != wantStatus || !strings.Contains(response.Body.String(), wantCode) {
			t.Errorf("modern %s status/body = %d %s", method, response.Code, response.Body.String())
		}
	}
}

func TestLLMSUsesPublicRouteCatalog(t *testing.T) {
	t.Setenv("DOMAIN", "example.com")
	router := chi.NewRouter()
	routes := testRouteRegistry(router)
	addTestRoute(t, routes, serverroute.Route{Method: http.MethodGet, Kind: serverroute.KindAPI, Path: "/api/{api_version}/weather/{location}", OperationID: "getWeatherLocation", Summary: "Get weather for a location", Auth: "none", Listed: true, Handler: func(http.ResponseWriter, *http.Request) {}})
	addTestRoute(t, routes, serverroute.Route{Method: http.MethodGet, Kind: serverroute.KindAPI, Path: "/api/{api_version}/server/administration/status", OperationID: "getAdminStatus", Summary: "Get admin status", Auth: "operator", Listed: false, Handler: func(http.ResponseWriter, *http.Request) {}})
	addTestRoute(t, routes, serverroute.Route{Method: http.MethodGet, Kind: serverroute.KindInternal, Path: "/api/{api_version}/server/metrics", Auth: "service", Internal: true, Handler: func(http.ResponseWriter, *http.Request) {}})
	cfg := &config.AppConfig{}
	cfg.Server.Branding.Title = "Weather"
	cfg.Server.Branding.Description = "Forecasts for everyone"
	cfg.Web.LLMS.Enabled = true
	cfg.Web.LLMS.IncludeEndpoints = true
	server := newTransportTestServer(router, cfg)
	server.SetRouteRegistry(routes)
	response := httptest.NewRecorder()
	server.LLMS(response, httptest.NewRequest(http.MethodGet, "/llms.txt", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("LLMS status = %d, want 200", response.Code)
	}
	body := response.Body.String()
	for _, want := range []string{"# Weather", "Base URL: http://example.com/api/v1", "GET /weather/{location}", "MCP: http://example.com/mcp"} {
		if !strings.Contains(body, want) {
			t.Errorf("llms.txt missing %q: %s", want, body)
		}
	}
	for _, excluded := range []string{"/server/administration", "/server/metrics"} {
		if strings.Contains(body, excluded) {
			t.Errorf("llms.txt must omit %q: %s", excluded, body)
		}
	}
}

func TestLLMSIsAlwaysAvailable(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Web.LLMS.Enabled = false
	server := newTransportTestServer(chi.NewRouter(), cfg)
	response := httptest.NewRecorder()
	server.LLMS(response, httptest.NewRequest(http.MethodGet, "/llms.txt", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("llms status = %d, want 200", response.Code)
	}
}

func testRouteRegistry(router chi.Router) *serverroute.Registry {
	return serverroute.NewRegistry(router, nil, serverroute.WithPrefix("/api/{api_version}", "/api/v1", map[string]string{"api_version": "v1"}))
}

func addTestRoute(t *testing.T, registry *serverroute.Registry, route serverroute.Route) {
	t.Helper()
	if err := registry.Add(route); err != nil {
		t.Fatalf("register test route %s %s: %v", route.Method, route.Path, err)
	}
}
