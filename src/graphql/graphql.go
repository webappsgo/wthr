package graphql

import (
	"net/http"
	"strings"

	"github.com/99designs/gqlgen/graphql/errcode"
	gqlhandler "github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/99designs/gqlgen/graphql/handler/lru"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

const maxQueryComplexity = 1000
const complexityLimitErrorCode = "COMPLEXITY_LIMIT_EXCEEDED"

func init() {
	errcode.RegisterErrorType(complexityLimitErrorCode, errcode.KindProtocol)
}

// NewServer creates a gqlgen GraphQL server for the provided resolver tree.
func NewServer(resolver ResolverRoot) *gqlhandler.Server {
	srv := gqlhandler.New(NewExecutableSchema(Config{Resolvers: resolver}))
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
