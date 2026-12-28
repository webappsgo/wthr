package graphql

import (
	"context"
	"reflect"
	"time"

	serverroute "github.com/webappsgo/wthr/src/server/route"
)

type coverageResolver struct {
	*Resolver
	query QueryResolver
}

func (r *coverageResolver) Query() QueryResolver { return r.query }

type coverageQueryResolver struct{}

func graphQLCoverageFixture[T any]() T {
	var value T
	fixtureGraphQLValue(reflect.ValueOf(&value).Elem(), 0)
	return value
}

func fixtureGraphQLValue(value reflect.Value, depth int) {
	if !value.IsValid() || !value.CanSet() || depth > 8 {
		return
	}
	switch value.Kind() {
	case reflect.Pointer:
		value.Set(reflect.New(value.Type().Elem()))
		fixtureGraphQLValue(value.Elem(), depth+1)
	case reflect.Interface:
		if value.NumMethod() == 0 {
			value.Set(reflect.ValueOf(map[string]interface{}{}))
		}
	case reflect.Struct:
		if value.Type() == reflect.TypeOf(time.Time{}) {
			value.Set(reflect.ValueOf(time.Unix(1, 0).UTC()))
			return
		}
		for index := 0; index < value.NumField(); index++ {
			fixtureGraphQLValue(value.Field(index), depth+1)
		}
	case reflect.Slice:
		value.Set(reflect.MakeSlice(value.Type(), 1, 1))
		fixtureGraphQLValue(value.Index(0), depth+1)
	case reflect.Map:
		value.Set(reflect.MakeMap(value.Type()))
	case reflect.String:
		value.SetString("value")
	case reflect.Bool:
		value.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		value.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		value.SetUint(1)
	case reflect.Float32, reflect.Float64:
		value.SetFloat(1)
	}
}

func (coverageQueryResolver) API(ctx context.Context, apiVersion string) (*APIDiscoveryResponse, error) {
	return graphQLCoverageFixture[*APIDiscoveryResponse](), nil
}

func (coverageQueryResolver) Health(ctx context.Context, apiVersion string) (*PublicHealthResponse, error) {
	return graphQLCoverageFixture[*PublicHealthResponse](), nil
}

func (coverageQueryResolver) LDAPProviders(ctx context.Context, apiVersion string) (*serverroute.LDAPLoginProvidersResponse, error) {
	return graphQLCoverageFixture[*serverroute.LDAPLoginProvidersResponse](), nil
}

func (coverageQueryResolver) PublicUserProfile(ctx context.Context, apiVersion string, username string) (*PublicUserAPIProfile, error) {
	return graphQLCoverageFixture[*PublicUserAPIProfile](), nil
}

func (coverageQueryResolver) ServerAbout(ctx context.Context, apiVersion string) (*AboutResponse, error) {
	return graphQLCoverageFixture[*AboutResponse](), nil
}

func (coverageQueryResolver) ServerAuthSaml(ctx context.Context, apiVersion string) ([]*serverroute.SAMLAPIProvider, error) {
	return graphQLCoverageFixture[[]*serverroute.SAMLAPIProvider](), nil
}

func (coverageQueryResolver) ServerContact(ctx context.Context, apiVersion string) (*ContactFormResponse, error) {
	return graphQLCoverageFixture[*ContactFormResponse](), nil
}

func (coverageQueryResolver) ServerDpo(ctx context.Context, apiVersion string) (*DPOResponse, error) {
	return graphQLCoverageFixture[*DPOResponse](), nil
}

func (coverageQueryResolver) ServerHelp(ctx context.Context, apiVersion string) (*HelpResponse, error) {
	return graphQLCoverageFixture[*HelpResponse](), nil
}

func (coverageQueryResolver) ServerHelpMcp(ctx context.Context, apiVersion string) (*MCPHelpResponse, error) {
	return graphQLCoverageFixture[*MCPHelpResponse](), nil
}

func (coverageQueryResolver) ServerPrivacy(ctx context.Context, apiVersion string) (*PrivacyResponse, error) {
	return graphQLCoverageFixture[*PrivacyResponse](), nil
}

func (coverageQueryResolver) ServerSecurity(ctx context.Context, apiVersion string) (*SecurityOverviewResponse, error) {
	return graphQLCoverageFixture[*SecurityOverviewResponse](), nil
}

func (coverageQueryResolver) ServerSecurityPolicy(ctx context.Context, apiVersion string) (*PublicSecurityPolicyResponse, error) {
	return graphQLCoverageFixture[*PublicSecurityPolicyResponse](), nil
}

func (coverageQueryResolver) ServerSecurityThanks(ctx context.Context, apiVersion string) (*SecurityThanksResponse, error) {
	return graphQLCoverageFixture[*SecurityThanksResponse](), nil
}

func (coverageQueryResolver) ServerTerms(ctx context.Context, apiVersion string) (*TermsResponse, error) {
	return graphQLCoverageFixture[*TermsResponse](), nil
}
