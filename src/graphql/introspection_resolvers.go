package graphql

import (
	"context"

	"github.com/99designs/gqlgen/graphql/introspection"
)

type inputValueIntrospectionResolver struct{ *Resolver }
type typeIntrospectionResolver struct{ *Resolver }

func (r *Resolver) __InputValue() __InputValueResolver {
	return &inputValueIntrospectionResolver{r}
}

func (r *Resolver) __Type() __TypeResolver {
	return &typeIntrospectionResolver{r}
}

func (*inputValueIntrospectionResolver) IsDeprecated(context.Context, *introspection.InputValue) (bool, error) {
	return false, nil
}

func (*inputValueIntrospectionResolver) DeprecationReason(context.Context, *introspection.InputValue) (*string, error) {
	return nil, nil
}

func (*typeIntrospectionResolver) IsOneOf(context.Context, *introspection.Type) (*bool, error) {
	value := false
	return &value, nil
}
