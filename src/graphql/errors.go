package graphql

import (
	"context"
	"errors"

	gqlruntime "github.com/99designs/gqlgen/graphql"
	"github.com/vektah/gqlparser/v2/gqlerror"
	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

// RESTFailure carries the code and status of an equivalent REST failure into a
// GraphQL error response.
type RESTFailure struct {
	Code   string
	Status int
	Err    error
}

func (e *RESTFailure) Error() string {
	if e == nil || e.Err == nil {
		return "request failed"
	}
	return e.Err.Error()
}

func (e *RESTFailure) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func presentGraphQLError(ctx context.Context, err error) *gqlerror.Error {
	presented := gqlruntime.DefaultErrorPresenter(ctx, err)
	var restFailure *RESTFailure
	if errors.As(err, &restFailure) && restFailure != nil && restFailure.Code != "" && restFailure.Status > 0 {
		presented.Extensions = ensureExtensions(presented.Extensions)
		presented.Extensions["code"] = restFailure.Code
		presented.Extensions["status"] = restFailure.Status
		if restFailure.Status >= 500 {
			presented.Message = internalGraphQLErrorMessage(ctx)
		}
		return presented
	}
	presented.Extensions = ensureExtensions(presented.Extensions)
	if len(presented.Path) == 0 && len(presented.Locations) > 0 {
		if _, exists := presented.Extensions["code"]; !exists {
			presented.Extensions["code"] = "VALIDATION_FAILED"
		}
		if _, exists := presented.Extensions["status"]; !exists {
			presented.Extensions["status"] = 400
		}
		return presented
	}
	if presented.Extensions["code"] == complexityLimitErrorCode {
		presented.Extensions["status"] = 422
		return presented
	}
	if _, exists := presented.Extensions["code"]; !exists {
		presented.Extensions["code"] = "INTERNAL_ERROR"
	}
	if _, exists := presented.Extensions["status"]; !exists {
		presented.Extensions["status"] = 500
	}
	presented.Message = internalGraphQLErrorMessage(ctx)
	return presented
}

func internalGraphQLErrorMessage(ctx context.Context) string {
	if translations := i18n.GetGlobalI18n(); translations != nil {
		return translations.T(reqctx.GetString(ctx, "lang"), "errors.internal_error")
	}
	return "Internal server error"
}

func ensureExtensions(extensions map[string]interface{}) map[string]interface{} {
	if extensions != nil {
		return extensions
	}
	return make(map[string]interface{})
}
