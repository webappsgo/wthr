package graphql

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/handler"
	"github.com/webappsgo/wthr/src/server/service"
)

func TestLocalizedSchemaTranslatesTypeAndFieldDescriptions(t *testing.T) {
	schema := localizedSchema("es")
	query := schema.Types["Query"]
	if query == nil {
		t.Fatal("localized schema has no Query type")
	}
	if query.Description != "Tipo de GraphQL Query" {
		t.Errorf("Query description = %q", query.Description)
	}
	for _, field := range query.Fields {
		if field.Name == "weather" {
			if field.Description != "Campo de GraphQL weather" {
				t.Errorf("Query.weather description = %q", field.Description)
			}
			return
		}
	}
	t.Fatal("localized schema has no Query.weather field")
}

func TestLocalizedSchemaHasDescriptionsForEveryTypeAndField(t *testing.T) {
	for _, lang := range []string{"en", "es", "fr", "de", "it", "ar", "ja", "zh"} {
		t.Run(lang, func(t *testing.T) {
			schema := localizedSchema(lang)
			for name, definition := range schema.Types {
				if strings.HasPrefix(name, "__") {
					continue
				}
				if definition.Description == "" || strings.HasPrefix(definition.Description, "graphql.") {
					t.Errorf("type %s has missing or untranslated description %q", name, definition.Description)
				}
				for _, field := range definition.Fields {
					if strings.HasPrefix(field.Name, "__") {
						continue
					}
					if field.Description == "" || strings.HasPrefix(field.Description, "graphql.") {
						t.Errorf("field %s.%s has missing or untranslated description %q", name, field.Name, field.Description)
					}
				}
			}
		})
	}
}

// TestGetTheme mirrors src/swagger/swagger_test.go's TestGetTheme pattern
// (query param > cookie > default), applied to graphql/theme.go's local
// GetTheme implementation, which is a separate function from swagger's.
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
			url := "/graphql"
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

// TestGetDarkThemeCSS and TestGetLightThemeCSS assert the GraphiQL theme CSS
// helpers return non-empty, theme-appropriate content, matching the same
// assertions swagger_test.go makes for its own (separate) copy of this CSS.
func TestGetDarkThemeCSS(t *testing.T) {
	css := GetDarkThemeCSS()

	if css == "" {
		t.Fatal("GetDarkThemeCSS() returned empty string")
	}
	if !strings.Contains(css, "#282a36") {
		t.Error("GetDarkThemeCSS() missing expected Dracula background color #282a36")
	}
}

func TestGetLightThemeCSS(t *testing.T) {
	css := GetLightThemeCSS()

	if css == "" {
		t.Fatal("GetLightThemeCSS() returned empty string")
	}
	if !strings.Contains(css, "#ffffff") {
		t.Error("GetLightThemeCSS() missing expected light background color #ffffff")
	}
}

func TestThemeCSS_DarkAndLightDiffer(t *testing.T) {
	dark := GetDarkThemeCSS()
	light := GetLightThemeCSS()

	if dark == light {
		t.Error("GetDarkThemeCSS() and GetLightThemeCSS() returned identical output")
	}
}

func TestGraphQLHandlerExecutesHealthAndSchemaIntrospection(t *testing.T) {
	publicRouter := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"project":{"name":"wthr","tagline":"","description":""},"status":"healthy","version":"test","go_version":"go","build":{"commit":"","date":""},"uptime":"1s","mode":"server","timestamp":"2026-01-01T00:00:00Z","cluster":{"enabled":false},"features":{"tor":{"enabled":false,"running":false,"status":"disabled","hostname":""},"i2p":{"enabled":false,"running":false,"status":"disabled","hostname":"","provider":""},"geoip":"disabled","multi_user":false},"checks":[],"stats":[]}`))
	})
	server := NewServer(NewResolver(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, publicRouter))
	handler := GraphQLHandler(server)
	queries := []struct {
		name  string
		query string
		check func(map[string]interface{}) bool
	}{
		{
			name:  "health",
			query: `query { health(apiVersion: "v1") { status project { name } version checks { name status } stats { name value } } }`,
			check: func(data map[string]interface{}) bool {
				health, ok := data["health"].(map[string]interface{})
				return ok && health["status"] == "healthy" && health["project"] != nil
			},
		},
		{
			name: "schema introspection",
			query: `query { __schema { queryType { name } types { kind name description fields { name description args { name defaultValue type { kind name ofType { kind name ofType { kind name } } } ` +
				`type { kind name ofType { kind name ofType { kind name } } } isDeprecated deprecationReason } } } } }`,
			check: func(data map[string]interface{}) bool {
				schema, ok := data["__schema"].(map[string]interface{})
				if !ok {
					return false
				}
				queryType, ok := schema["queryType"].(map[string]interface{})
				return ok && queryType["name"] == "Query" && len(schema["types"].([]interface{})) > 0
			},
		},
	}

	for _, tc := range queries {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]string{"query": tc.query})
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
				Data   map[string]interface{} `json:"data"`
				Errors []interface{}          `json:"errors"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatalf("decode GraphQL response: %v; body=%s", err, response.Body.String())
			}
			if len(result.Errors) != 0 {
				t.Fatalf("GraphQL errors: %v", result.Errors)
			}
			if !tc.check(result.Data) {
				t.Fatalf("GraphQL response data failed check: %#v", result.Data)
			}
		})
	}
}

func TestGraphQLIntrospectionExposesCompleteTypeMetadata(t *testing.T) {
	server := NewServer(NewResolver(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil))
	handler := GraphQLHandler(server)
	query := `query {
		__schema {
			types {
				kind name description specifiedByURL isOneOf
				fields(includeDeprecated: true) {
					name description isDeprecated deprecationReason
					args(includeDeprecated: true) {
						name description defaultValue isDeprecated deprecationReason
						type { kind name ofType { kind name ofType { kind name ofType { kind name } } } }
					}
					type { kind name ofType { kind name ofType { kind name ofType { kind name } } } }
				}
				interfaces { kind name ofType { kind name } }
				possibleTypes { kind name ofType { kind name } }
				enumValues(includeDeprecated: true) { name description isDeprecated deprecationReason }
				inputFields(includeDeprecated: true) {
					name description defaultValue isDeprecated deprecationReason
					type { kind name ofType { kind name ofType { kind name ofType { kind name } } } }
				}
			}
			directives {
				name description isRepeatable locations
				args(includeDeprecated: true) {
					name description defaultValue isDeprecated deprecationReason
					type { kind name ofType { kind name ofType { kind name } } }
				}
			}
		}
	}`
	body, err := json.Marshal(map[string]string{"query": query})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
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
	if len(result.Errors) > 0 {
		t.Fatalf("GraphQL introspection errors: %s", response.Body.String())
	}
	var schema struct {
		Types []json.RawMessage `json:"types"`
	}
	if err := json.Unmarshal(result.Data["__schema"], &schema); err != nil {
		t.Fatalf("decode introspection schema: %v", err)
	}
	if len(schema.Types) == 0 {
		t.Fatal("complete introspection returned no schema types")
	}
}

func TestGraphQLRejectsQueriesOverComplexityLimit(t *testing.T) {
	var query strings.Builder
	query.WriteString("query {")
	for index := 0; index < 100; index++ {
		fmt.Fprintf(&query, " health%d: health(apiVersion: \"v1\") { project { name tagline description } status features { geoip multiUser } checks { name status message } stats { name value } }", index)
	}
	query.WriteByte('}')
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		t.Run(method, func(t *testing.T) {
			var request *http.Request
			if method == http.MethodPost {
				body, err := json.Marshal(map[string]string{"query": query.String()})
				if err != nil {
					t.Fatal(err)
				}
				request = httptest.NewRequest(method, "/graphql", strings.NewReader(string(body)))
				request.Header.Set("Content-Type", "application/json")
			} else {
				values := url.Values{"query": []string{query.String()}}
				request = httptest.NewRequest(method, "/graphql?"+values.Encode(), nil)
			}
			handler := GraphQLHandler(NewServer(NewResolver(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)))
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusUnprocessableEntity {
				t.Fatalf("complex query status = %d, want %d; body=%s", response.Code, http.StatusUnprocessableEntity, response.Body.String())
			}
			var result struct {
				Errors []struct {
					Extensions struct {
						Code   string `json:"code"`
						Status int    `json:"status"`
					} `json:"extensions"`
				} `json:"errors"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatalf("decode complexity error: %v; body=%s", err, response.Body.String())
			}
			if len(result.Errors) != 1 || result.Errors[0].Extensions.Code != complexityLimitErrorCode || result.Errors[0].Extensions.Status != http.StatusUnprocessableEntity {
				t.Fatalf("complexity error = %#v, want code %s and status %d", result.Errors, complexityLimitErrorCode, http.StatusUnprocessableEntity)
			}
		})
	}
}

func TestGraphQLSevereWeatherDetailDispatchesToPublicAPI(t *testing.T) {
	publicRouter := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("public API method = %q, want GET", r.Method)
		}
		if got, want := r.URL.Path, "/api/v1/severe-weather/alert-1"; got != want {
			t.Errorf("public API path = %q, want %q", got, want)
		}
		if got := r.Header.Get("Accept"); got != "application/json" {
			t.Errorf("public API Accept = %q, want application/json", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"ok":true,"alert":{"id":"alert-1","headline":"Severe weather"}}}`))
	})
	handler := GraphQLHandler(NewServer(NewResolver(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, publicRouter)))
	body, err := json.Marshal(map[string]string{"query": `{ severeWeatherId(apiVersion: "v1", id: "alert-1") { ok alert { id headline } } }`})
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
		t.Fatalf("GraphQL errors = %s", response.Body.String())
	}
	var detail struct {
		OK    bool `json:"ok"`
		Alert struct {
			ID       string `json:"id"`
			Headline string `json:"headline"`
		} `json:"alert"`
	}
	if err := json.Unmarshal(result.Data["severeWeatherId"], &detail); err != nil {
		t.Fatalf("decode severe-weather detail: %v", err)
	}
	if !detail.OK || detail.Alert.ID != "alert-1" || detail.Alert.Headline != "Severe weather" {
		t.Fatalf("unexpected severe-weather detail: %+v", detail)
	}
}

// TestNewResolver verifies the constructor assigns every field positionally
// and correctly -- a real bug here (e.g. two params swapped) would silently
// wire the wrong handler/service into the GraphQL resolver tree at runtime.
func TestNewResolver(t *testing.T) {
	serverDB := &sql.DB{}
	usersDB := &sql.DB{}
	weatherService := &service.WeatherService{}
	apiHandler := &handler.APIHandler{}
	authHandler := &handler.AuthHandler{}
	locationHandler := &handler.LocationHandler{}
	notificationHandler := &handler.NotificationHandler{}
	adminHandler := &handler.AdminHandler{}
	torAdminHandler := &handler.TorAdminHandler{}
	settingsHandler := &handler.AdminSettingsHandler{}
	schedulerHandler := &handler.SchedulerHandler{}
	earthquakeHandler := &handler.EarthquakeHandler{}
	hurricaneHandler := &handler.HurricaneHandler{}
	severeWeatherHandler := &handler.SevereWeatherHandler{}
	moonHandler := &handler.MoonHandler{}

	r := NewResolver(
		database.NewStore(serverDB), database.NewStore(usersDB),
		weatherService,
		apiHandler,
		authHandler,
		locationHandler,
		notificationHandler,
		adminHandler,
		torAdminHandler,
		settingsHandler,
		schedulerHandler,
		earthquakeHandler,
		hurricaneHandler,
		severeWeatherHandler,
		moonHandler,
	)

	if r == nil {
		t.Fatal("NewResolver() returned nil")
	}
	if r.ServerDB.DB() != serverDB {
		t.Error("ServerDB not wired to the correct argument")
	}
	if r.UsersDB.DB() != usersDB {
		t.Error("UsersDB not wired to the correct argument")
	}
	if r.WeatherService != weatherService {
		t.Error("WeatherService not wired to the correct argument")
	}
	if r.APIHandler != apiHandler {
		t.Error("APIHandler not wired to the correct argument")
	}
	if r.AuthHandler != authHandler {
		t.Error("AuthHandler not wired to the correct argument")
	}
	if r.LocationHandler != locationHandler {
		t.Error("LocationHandler not wired to the correct argument")
	}
	if r.NotificationHandler != notificationHandler {
		t.Error("NotificationHandler not wired to the correct argument")
	}
	if r.AdminHandler != adminHandler {
		t.Error("AdminHandler not wired to the correct argument")
	}
	if r.TorAdminHandler != torAdminHandler {
		t.Error("TorAdminHandler not wired to the correct argument")
	}
	if r.SettingsHandler != settingsHandler {
		t.Error("SettingsHandler not wired to the correct argument")
	}
	if r.SchedulerHandler != schedulerHandler {
		t.Error("SchedulerHandler not wired to the correct argument")
	}
	if r.EarthquakeHandler != earthquakeHandler {
		t.Error("EarthquakeHandler not wired to the correct argument")
	}
	if r.HurricaneHandler != hurricaneHandler {
		t.Error("HurricaneHandler not wired to the correct argument")
	}
	if r.SevereWeatherHandler != severeWeatherHandler {
		t.Error("SevereWeatherHandler not wired to the correct argument")
	}
	if r.MoonHandler != moonHandler {
		t.Error("MoonHandler not wired to the correct argument")
	}
}

func TestRenderPlaygroundHTMLIncludesAccessibleLocaleAndTheme(t *testing.T) {
	html := renderPlaygroundHTML(ThemeLight, "ar", "/api/graphql?query=one&other=two")
	for _, expected := range []string{
		`<html lang="ar" dir="rtl" class="theme-light">`,
		`<main id="main-content" class="site-main"><h1 class="page-title">`,
		`class="graphiql-container theme-light"`,
		`data-endpoint="/api/graphql?query=one&amp;other=two"`,
		`data-query-label=`,
		`data-variables-label=`,
		`data-headers-label=`,
		`/static/js/docs-graphql.js`,
	} {
		if !strings.Contains(html, expected) {
			t.Errorf("playground HTML does not contain %q", expected)
		}
	}
}

func TestPlaygroundAssetHandler(t *testing.T) {
	handler := PlaygroundAssetHandler()
	tests := []struct {
		name        string
		path        string
		contentType string
		wantStatus  int
		wantBody    bool
		wantCache   bool
	}{
		{"javascript asset", playgroundAssetPrefix + "vendor/react.production.min.js", "application/javascript; charset=utf-8", http.StatusOK, true, true},
		{"css asset", playgroundAssetPrefix + "graphiql-theme.css", "text/css; charset=utf-8", http.StatusOK, true, true},
		{"missing asset", playgroundAssetPrefix + "missing.js", "text/plain; charset=utf-8", http.StatusNotFound, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, tt.path, nil)
			handler(response, request)

			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", response.Code, tt.wantStatus)
			}
			if got := response.Header().Get("Cache-Control"); tt.wantCache && got != "public, max-age=31536000, immutable" {
				t.Errorf("Cache-Control = %q", got)
			} else if !tt.wantCache && got != "" {
				t.Errorf("Cache-Control = %q, want empty", got)
			}
			if got := response.Header().Get("Content-Type"); got != tt.contentType {
				t.Errorf("Content-Type = %q, want %q", got, tt.contentType)
			}
			if got := response.Body.Len() > 0; got != tt.wantBody {
				t.Errorf("body nonempty = %t, want %t", got, tt.wantBody)
			}
		})
	}
}
