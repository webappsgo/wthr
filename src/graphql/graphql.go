package graphql

import (
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/99designs/gqlgen/graphql/errcode"
	gqlhandler "github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/99designs/gqlgen/graphql/handler/lru"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	gqlparser "github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

const maxQueryComplexity = 1000
const complexityLimitErrorCode = "COMPLEXITY_LIMIT_EXCEEDED"

func init() {
	errcode.RegisterErrorType(complexityLimitErrorCode, errcode.KindProtocol)
}

// NewServer creates a gqlgen GraphQL server for the provided resolver tree.
func NewServer(resolver ResolverRoot) *gqlhandler.Server {
	return newServer(resolver, "en")
}

func newServer(resolver ResolverRoot, lang string) *gqlhandler.Server {
	srv := gqlhandler.New(NewExecutableSchema(Config{Schema: localizedSchema(lang), Resolvers: resolver}))
	srv.AddTransport(transport.Options{})
	srv.AddTransport(transport.GET{})
	srv.AddTransport(transport.POST{})
	srv.SetErrorPresenter(presentGraphQLError)
	srv.SetQueryCache(lru.New[*ast.QueryDocument](1000))
	srv.Use(extension.FixedComplexityLimit(maxQueryComplexity))
	srv.Use(extension.Introspection{})
	srv.Use(extension.AutomaticPersistedQuery{Cache: lru.New[string](100)})
	return srv
}

func localizedSchema(lang string) *ast.Schema {
	schema := gqlparser.MustLoadSchema(sources...)
	translations := i18n.GetGlobalI18n()
	for name, definition := range schema.Types {
		if strings.HasPrefix(name, "__") {
			continue
		}
		if translations != nil {
			definition.Description = translations.TranslateFormat(lang, "graphql.type_descriptions."+graphqlNameKey(name), map[string]string{"name": name})
		}
		for _, field := range definition.Fields {
			if strings.HasPrefix(field.Name, "__") {
				continue
			}
			if translations != nil {
				key := "graphql.field_descriptions." + graphqlNameKey(name) + "." + graphqlNameKey(field.Name)
				field.Description = translations.TranslateFormat(lang, key, map[string]string{"name": field.Name})
			}
		}
	}
	return schema
}

func graphqlNameKey(name string) string {
	name = graphqlAcronymBoundary.ReplaceAllString(name, "${1}_${2}")
	name = graphqlWordBoundary.ReplaceAllString(name, "${1}_${2}")
	return strings.ToLower(name)
}

var graphqlAcronymBoundary = regexp.MustCompile(`([A-Z]+)([A-Z][a-z])`)
var graphqlWordBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// GraphQLHandlerForResolver caches one localized schema per supported language.
func GraphQLHandlerForResolver(resolver ResolverRoot) http.HandlerFunc {
	var mu sync.Mutex
	servers := make(map[string]*gqlhandler.Server)
	return func(w http.ResponseWriter, r *http.Request) {
		lang := reqctx.GetString(r.Context(), "lang")
		translations := i18n.GetGlobalI18n()
		if translations == nil || !translations.IsSupported(lang) {
			lang = "en"
		}
		mu.Lock()
		server := servers[lang]
		if server == nil {
			server = newServer(resolver, lang)
			servers[lang] = server
		}
		mu.Unlock()
		GraphQLHandler(server)(w, r)
	}
}

// GraphQLHandler wraps the gqlgen handler for net/http.
func GraphQLHandler(h *gqlhandler.Server) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(withOriginalHTTPRequest(r.Context(), r))
		h.ServeHTTP(w, r)
	}
}

// PlaygroundHandler serves the GraphiQL playground with theme support, from
// this binary's own embedded assets (see playground.go) rather than a CDN.
func PlaygroundHandler(endpoint string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		theme := GetTheme(r)
		lang := "en"
		if value, ok := reqctx.GetValue(r.Context(), "lang"); ok {
			if resolved, ok := value.(string); ok && resolved != "" {
				lang = resolved
			}
		}
		if !strings.Contains(" en ar de es fr it ja zh ", " "+lang+" ") {
			lang = "en"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(renderPlaygroundHTML(theme, lang, endpoint)))
	}
}
