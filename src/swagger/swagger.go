package swagger

//go:generate go run ./generate

import (
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	httpSwagger "github.com/swaggo/http-swagger/v2"
	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/buildstamp"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// openAPIFiles contains the build-generated API contract.
//
//go:embed openapi.json
var openAPIFiles embed.FS

// indexData is the set of fields the themed index page template needs.
// Field names and values mirror the upstream Swagger UI configuration.
type indexData struct {
	Lang                     string
	Direction                string
	Title                    string
	URL                      string
	DocExpansion             string
	DeepLinking              bool
	PersistAuthorization     bool
	DefaultModelsExpandDepth int
	AppJS                    string
}

// themedIndexTpl is our own Swagger UI index page. httpSwagger.Config exposes
// no CSS-injection hook (confirmed against the vendored library source), so
// this reimplements the same bootstrap markup as the library's internal
// template, reusing the identical relative asset URLs (swagger-ui.css,
// swagger-ui-bundle.js, swagger-ui-standalone-preset.js, doc.json) so
// httpSwagger.Handler continues serving those unchanged - only
// index.html and the theme stylesheet are served by this handler.
var themedIndexTpl = template.Must(template.New("swagger_index").Parse(`<!DOCTYPE html>
<html lang="{{.Lang}}" dir="{{.Direction}}">
<head>
  <meta charset="UTF-8">
  <title>{{.Title}}</title>
  <link rel="stylesheet" type="text/css" href="./swagger-ui.css">
  <link rel="icon" type="image/png" href="./favicon-32x32.png" sizes="32x32">
  <link rel="icon" type="image/png" href="./favicon-16x16.png" sizes="16x16">
  <link rel="stylesheet" type="text/css" href="./theme.css">
</head>
<body>
  <div id="swagger-ui" data-spec-url="{{.URL}}" data-doc-expansion="{{.DocExpansion}}" data-deep-linking="{{.DeepLinking}}" data-persist-authorization="{{.PersistAuthorization}}" data-models-depth="{{.DefaultModelsExpandDepth}}"></div>
  <script src="./swagger-ui-bundle.js" charset="UTF-8"></script>
  <script src="./swagger-ui-standalone-preset.js" charset="UTF-8"></script>
  <script src="{{.AppJS}}" defer></script>
</body>
</html>
`))

// isSwaggerIndexRequest reports whether the request targets the Swagger UI
// index page (bare /openapi, /openapi/, or /openapi/index.html) rather than
// a static asset (doc.json, swagger-ui.js, favicons, oauth2-redirect.html)
// that must keep being served unchanged by httpSwagger.Handler.
func isSwaggerIndexRequest(path string) bool {
	trimmed := strings.TrimSuffix(path, "/")
	return trimmed == "/openapi" || strings.HasSuffix(trimmed, "/index.html")
}

// GetSwaggerUI returns the Swagger UI handler with theme support.
// Serves auto-generated Swagger UI from swag annotations, injecting the
// resolved dark/light theme CSS (AI.md requirements) into the index page while
// delegating every other asset path to the upstream library unchanged.
func GetSwaggerUI() http.HandlerFunc {
	return GetSwaggerUIWithURL("doc.json")
}

// GetSwaggerUIWithURL serves Swagger UI configured to load a specific OpenAPI document URL.
func GetSwaggerUIWithURL(docURL string) http.HandlerFunc {
	docExpansion := "list"
	deepLinking := true
	persistAuthorization := true
	defaultModelsExpandDepth := 1
	assetHandler := httpSwagger.Handler(
		httpSwagger.URL(docURL),
		httpSwagger.DocExpansion(docExpansion),
		httpSwagger.DeepLinking(deepLinking),
		httpSwagger.PersistAuthorization(persistAuthorization),
		httpSwagger.DefaultModelsExpandDepth(httpSwagger.ShowModel),
	)

	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), "/theme.css") {
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			if GetTheme(r) == ThemeLight {
				_, _ = w.Write([]byte(GetLightThemeCSS()))
				return
			}
			_, _ = w.Write([]byte(GetDarkThemeCSS()))
			return
		}
		if !isSwaggerIndexRequest(r.URL.Path) {
			assetHandler.ServeHTTP(w, r)
			return
		}

		lang := requestLanguage(r)
		data := indexData{
			Lang:                     lang,
			Direction:                requestTranslation(r, "meta.direction"),
			Title:                    "wthr " + requestTranslation(r, "about.api_documentation"),
			URL:                      docURL,
			DocExpansion:             docExpansion,
			DeepLinking:              deepLinking,
			PersistAuthorization:     persistAuthorization,
			DefaultModelsExpandDepth: defaultModelsExpandDepth,
			AppJS:                    buildstamp.Asset("/static/js/app.js"),
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := themedIndexTpl.Execute(w, data); err != nil {
			http.Error(w, requestTranslation(r, "errors.common.internal_error"), http.StatusInternalServerError)
		}
	}
}

// OpenAPIJSON returns the build-generated OpenAPI document.
func OpenAPIJSON() ([]byte, error) {
	return openAPIFiles.ReadFile("openapi.json")
}

// GetOpenAPIJSON serves the build-generated OpenAPI JSON document.
func GetOpenAPIJSON() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		spec, err := OpenAPIJSON()
		if err != nil {
			http.Error(w, requestTranslation(r, "errors.common.internal_error"), http.StatusInternalServerError)
			return
		}
		var document map[string]interface{}
		if err := json.Unmarshal(spec, &document); err != nil {
			http.Error(w, requestTranslation(r, "errors.common.internal_error"), http.StatusInternalServerError)
			return
		}
		document["servers"] = []map[string]string{{"url": util.BuildURL(r, ""), "description": requestTranslation(r, "swagger.server.current_origin_description")}}
		paths, ok := document["paths"].(map[string]interface{})
		if ok {
			listed := make(map[string]serverroute.Route)
			for _, definition := range serverroute.Catalog() {
				route := definition.Route
				if route.Kind == serverroute.KindAPI && route.Listed && !route.Internal && route.Auth != "operator" && route.Auth != "service" || route.Kind == serverroute.KindInternal && route.OperationID != "" {
					listed[strings.ToUpper(route.Method)+" "+route.Path] = route
				}
			}
			for path, rawItem := range paths {
				operations, ok := rawItem.(map[string]interface{})
				if !ok {
					delete(paths, path)
					continue
				}
				for method, rawOperation := range operations {
					canonical, exists := listed[strings.ToUpper(method)+" "+path]
					if !exists || (canonical.MountedWhen == "users.enabled" && !config.IsMultiUserEnabled()) || (canonical.MountedWhen == "oidc.backchannel.enabled" && !service.NewOIDCService().BackchannelLogoutEnabled()) {
						delete(operations, method)
						continue
					}
					if canonical.MountedWhen == "users.enabled" {
						if metadata, ok := rawOperation.(map[string]interface{}); ok {
							metadata["x-mounted-when"] = "multi-user enabled"
						}
					}
					if canonical.MountedWhen == "oidc.backchannel.enabled" {
						if metadata, ok := rawOperation.(map[string]interface{}); ok {
							metadata["x-mounted-when"] = "OIDC provider back-channel logout enabled"
						}
					}
				}
				if len(operations) == 0 {
					delete(paths, path)
				}
			}
		}
		localizeOpenAPI(document, r)
		encoded, err := json.MarshalIndent(document, "", "  ")
		if err != nil {
			http.Error(w, requestTranslation(r, "errors.common.internal_error"), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(encoded)
	}
}

func localizeOpenAPI(value interface{}, r *http.Request) {
	switch current := value.(type) {
	case map[string]interface{}:
		for field, child := range current {
			if text, ok := child.(string); ok && (field == "summary" || field == "description" || field == "x-description") {
				digest := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))[:16]
				key := "swagger.generated." + strings.ReplaceAll(field, "-", "_") + "." + digest
				if translated := requestTranslation(r, key); translated != key {
					current[field] = translated
				}
				continue
			}
			localizeOpenAPI(child, r)
		}
	case []interface{}:
		for _, child := range current {
			localizeOpenAPI(child, r)
		}
	}
}

func requestLanguage(r *http.Request) string {
	translations := i18n.GetGlobalI18n()
	if value, ok := reqctx.GetValue(r.Context(), "lang"); ok {
		if language, ok := value.(string); ok && language != "" {
			if translations != nil && translations.IsSupported(language) {
				return language
			}
		}
	}
	return "en"
}

func requestTranslation(r *http.Request, key string) string {
	if translations := i18n.GetGlobalI18n(); translations != nil {
		return translations.T(requestLanguage(r), key)
	}
	return key
}

// HealthCheck for /openapi/health (separate from main health endpoint)
func HealthCheck() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status":  "ok",
			"service": "swagger-ui",
		})
	}
}
