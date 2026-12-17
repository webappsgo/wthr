package graphql

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2/gqlerror"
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

func TestPresentGraphQLErrorRedactsInternalFailureDetails(t *testing.T) {
	const internalDetail = "database connection failed at private-host:5432"
	err := &RESTFailure{Code: "INTERNAL_ERROR", Status: 500, Err: errors.New(internalDetail)}
	presented := presentGraphQLError(context.Background(), err)
	if strings.Contains(presented.Message, internalDetail) {
		t.Fatalf("message exposed internal detail: %q", presented.Message)
	}
	if got := presented.Extensions["code"]; got != "INTERNAL_ERROR" {
		t.Errorf("code extension = %#v, want INTERNAL_ERROR", got)
	}
	if got := presented.Extensions["status"]; got != 500 {
		t.Errorf("status extension = %#v, want 500", got)
	}
}

func TestPresentGraphQLErrorPreservesSafeClientAndValidationMessages(t *testing.T) {
	clientFailure := &RESTFailure{Code: "NOT_FOUND", Status: 404, Err: errors.New("location was not found")}
	clientPresented := presentGraphQLError(context.Background(), clientFailure)
	if clientPresented.Message != "location was not found" {
		t.Errorf("client message = %q, want the safe REST message", clientPresented.Message)
	}

	validation := &gqlerror.Error{
		Message:   "Cannot query field \"unknownField\" on type \"Query\".",
		Locations: []gqlerror.Location{{Line: 1, Column: 3}},
	}
	validationPresented := presentGraphQLError(context.Background(), validation)
	if validationPresented.Message != validation.Message {
		t.Errorf("validation message = %q, want %q", validationPresented.Message, validation.Message)
	}
	if got := validationPresented.Extensions["code"]; got != "VALIDATION_FAILED" {
		t.Errorf("validation code = %#v, want VALIDATION_FAILED", got)
	}
	if got := validationPresented.Extensions["status"]; got != 400 {
		t.Errorf("validation status = %#v, want 400", got)
	}
}
