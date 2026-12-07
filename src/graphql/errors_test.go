package graphql

import (
	"context"
	"errors"
	"testing"
)

func TestPresentGraphQLErrorIncludesRESTCodeAndStatus(t *testing.T) {
	err := &RESTFailure{Code: "NOT_FOUND", Status: 404, Err: errors.New("missing record")}
	presented := presentGraphQLError(context.Background(), err)
	if got := presented.Extensions["code"]; got != "NOT_FOUND" {
		t.Errorf("code extension = %#v, want NOT_FOUND", got)
	}
	if got := presented.Extensions["status"]; got != 404 {
		t.Errorf("status extension = %#v, want 404", got)
	}
}

func TestPresentGraphQLErrorAddsStableFailureMetadata(t *testing.T) {
	presented := presentGraphQLError(context.Background(), errors.New("unexpected failure"))
	if got := presented.Extensions["code"]; got != "INTERNAL_ERROR" {
		t.Errorf("code extension = %#v, want INTERNAL_ERROR", got)
	}
	if got := presented.Extensions["status"]; got != 500 {
		t.Errorf("status extension = %#v, want 500", got)
	}
}
