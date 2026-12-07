package graphql

import "context"

func resolvePublicObject[T any](r *queryResolver, ctx context.Context, field string, args map[string]interface{}) (*T, error) {
	var value T
	if err := r.dispatchPublicAPI(ctx, field, args, &value); err != nil {
		return nil, err
	}
	return &value, nil
}

func resolvePublicList[T any](r *queryResolver, ctx context.Context, field string, args map[string]interface{}) ([]*T, error) {
	var values []*T
	if err := r.dispatchPublicAPI(ctx, field, args, &values); err != nil {
		return nil, err
	}
	return values, nil
}

func publicArgs(apiVersion string, args map[string]interface{}) map[string]interface{} {
	if args == nil {
		args = make(map[string]interface{})
	}
	if apiVersion != "" {
		args["apiVersion"] = apiVersion
	}
	return args
}
