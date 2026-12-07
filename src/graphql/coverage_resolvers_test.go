package graphql

import (
	"context"
	"reflect"
	"time"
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

func (coverageQueryResolver) Autodiscover(ctx context.Context) (*APIDiscoveryData, error) {
	return graphQLCoverageFixture[*APIDiscoveryData](), nil
}

func (coverageQueryResolver) Health(ctx context.Context) (*PublicHealthData, error) {
	return graphQLCoverageFixture[*PublicHealthData](), nil
}

func (coverageQueryResolver) Swagger(ctx context.Context) (*OpenAPIDocument, error) {
	return graphQLCoverageFixture[*OpenAPIDocument](), nil
}

func (coverageQueryResolver) API(ctx context.Context, apiVersion string) (*APIIndexData, error) {
	return graphQLCoverageFixture[*APIIndexData](), nil
}

func (coverageQueryResolver) Blocklist(ctx context.Context, apiVersion string) (*BlocklistData, error) {
	return graphQLCoverageFixture[*BlocklistData](), nil
}

func (coverageQueryResolver) Docs(ctx context.Context, apiVersion string) (*APIDocsData, error) {
	return graphQLCoverageFixture[*APIDocsData](), nil
}

func (coverageQueryResolver) Earthquakes(ctx context.Context, apiVersion string, feed *string) (*EarthquakeCollectionData, error) {
	return graphQLCoverageFixture[*EarthquakeCollectionData](), nil
}

func (coverageQueryResolver) EarthquakesID(ctx context.Context, apiVersion string, id string) (*EarthquakeDetailData, error) {
	return graphQLCoverageFixture[*EarthquakeDetailData](), nil
}

func (coverageQueryResolver) Forecasts(ctx context.Context, apiVersion string, location *string, lat *float64, lon *float64, days *int, units *string) (*ForecastData, error) {
	return graphQLCoverageFixture[*ForecastData](), nil
}

func (coverageQueryResolver) ForecastsLocation(ctx context.Context, apiVersion string, location string, days *int, units *string) (*ForecastData, error) {
	return graphQLCoverageFixture[*ForecastData](), nil
}

func (coverageQueryResolver) History(ctx context.Context, apiVersion string, location *string, lat *float64, lon *float64, date *string, years *int) (*HistoricalData, error) {
	return graphQLCoverageFixture[*HistoricalData](), nil
}

func (coverageQueryResolver) IP(ctx context.Context, apiVersion string) (*ClientIPData, error) {
	return graphQLCoverageFixture[*ClientIPData](), nil
}

func (coverageQueryResolver) LocationsLookupCoords(ctx context.Context, apiVersion string, lat float64, lon float64) (*CoordinateLocationData, error) {
	return graphQLCoverageFixture[*CoordinateLocationData](), nil
}

func (coverageQueryResolver) LocationsLookupZipCode(ctx context.Context, apiVersion string, code string) (*CoordinateLocationData, error) {
	return graphQLCoverageFixture[*CoordinateLocationData](), nil
}

func (coverageQueryResolver) LocationsSearch(ctx context.Context, apiVersion string, q string) ([]*LocationSearchAPIData, error) {
	return graphQLCoverageFixture[[]*LocationSearchAPIData](), nil
}

func (coverageQueryResolver) Moon(ctx context.Context, apiVersion string, location *string, lat *float64, lon *float64) (*MoonAPIData, error) {
	return graphQLCoverageFixture[*MoonAPIData](), nil
}

func (coverageQueryResolver) MoonCalendar(ctx context.Context, apiVersion string, location *string, lat *float64, lon *float64, year *int, month *int) (*MoonCalendarData, error) {
	return graphQLCoverageFixture[*MoonCalendarData](), nil
}

func (coverageQueryResolver) PublicUsersUsername(ctx context.Context, apiVersion string, username string) (*PublicUserAPIProfile, error) {
	return graphQLCoverageFixture[*PublicUserAPIProfile](), nil
}

func (coverageQueryResolver) ServerAbout(ctx context.Context, apiVersion string) (*ServerAboutData, error) {
	return graphQLCoverageFixture[*ServerAboutData](), nil
}

func (coverageQueryResolver) ServerContact(ctx context.Context, apiVersion string) (*ServerContactData, error) {
	return graphQLCoverageFixture[*ServerContactData](), nil
}

func (coverageQueryResolver) ServerDpo(ctx context.Context, apiVersion string) (*ServerDPOData, error) {
	return graphQLCoverageFixture[*ServerDPOData](), nil
}

func (coverageQueryResolver) ServerHealthz(ctx context.Context, apiVersion string) (*PublicHealthData, error) {
	return graphQLCoverageFixture[*PublicHealthData](), nil
}

func (coverageQueryResolver) ServerHelp(ctx context.Context, apiVersion string) (*ServerHelpData, error) {
	return graphQLCoverageFixture[*ServerHelpData](), nil
}

func (coverageQueryResolver) ServerHelpMcp(ctx context.Context, apiVersion string) (*ServerMCPHelpData, error) {
	return graphQLCoverageFixture[*ServerMCPHelpData](), nil
}

func (coverageQueryResolver) ServerPrivacy(ctx context.Context, apiVersion string) (*ServerPrivacyData, error) {
	return graphQLCoverageFixture[*ServerPrivacyData](), nil
}

func (coverageQueryResolver) ServerSecurity(ctx context.Context, apiVersion string) (*SecurityOverviewData, error) {
	return graphQLCoverageFixture[*SecurityOverviewData](), nil
}

func (coverageQueryResolver) ServerSecurityPolicy(ctx context.Context, apiVersion string) (*SecurityPolicyData, error) {
	return graphQLCoverageFixture[*SecurityPolicyData](), nil
}

func (coverageQueryResolver) ServerSecurityThanks(ctx context.Context, apiVersion string) (*SecurityThanksData, error) {
	return graphQLCoverageFixture[*SecurityThanksData](), nil
}

func (coverageQueryResolver) ServerSwagger(ctx context.Context, apiVersion string) (*OpenAPIDocument, error) {
	return graphQLCoverageFixture[*OpenAPIDocument](), nil
}

func (coverageQueryResolver) ServerTerms(ctx context.Context, apiVersion string) (*ServerTermsData, error) {
	return graphQLCoverageFixture[*ServerTermsData](), nil
}

func (coverageQueryResolver) SevereWeather(ctx context.Context, apiVersion string, location *string) (*SevereWeatherAPIData, error) {
	return graphQLCoverageFixture[*SevereWeatherAPIData](), nil
}

func (coverageQueryResolver) SevereWeatherID(ctx context.Context, apiVersion string, id string) (*SevereWeatherDetailData, error) {
	return graphQLCoverageFixture[*SevereWeatherDetailData](), nil
}

func (coverageQueryResolver) Sun(ctx context.Context, apiVersion string, location *string, lat *float64, lon *float64, date *string) (*SunAPIData, error) {
	return graphQLCoverageFixture[*SunAPIData](), nil
}

func (coverageQueryResolver) Weather(ctx context.Context, apiVersion string, location *string, lat *float64, lon *float64, cityID *int, nearest *bool, units *string) (*WeatherAPIData, error) {
	return graphQLCoverageFixture[*WeatherAPIData](), nil
}

func (coverageQueryResolver) WeatherAlerts(ctx context.Context, apiVersion string, location *string) (*WeatherAlertsAPIData, error) {
	return graphQLCoverageFixture[*WeatherAlertsAPIData](), nil
}

func (coverageQueryResolver) WeatherForecast(ctx context.Context, apiVersion string, location *string, lat *float64, lon *float64, days *int, units *string) (*ForecastData, error) {
	return graphQLCoverageFixture[*ForecastData](), nil
}

func (coverageQueryResolver) WeatherHistory(ctx context.Context, apiVersion string, location *string, lat *float64, lon *float64, date *string, years *int) (*WeatherHistoryAPIData, error) {
	return graphQLCoverageFixture[*WeatherHistoryAPIData](), nil
}

func (coverageQueryResolver) WeatherLocations(ctx context.Context, apiVersion string) (*WeatherLocationsAPIData, error) {
	return graphQLCoverageFixture[*WeatherLocationsAPIData](), nil
}

func (coverageQueryResolver) WeatherMoon(ctx context.Context, apiVersion string, location *string, lat *float64, lon *float64) (*WeatherMoonAPIData, error) {
	return graphQLCoverageFixture[*WeatherMoonAPIData](), nil
}

func (coverageQueryResolver) WeatherLocation(ctx context.Context, apiVersion string, location string, units *string) (*WeatherLocationAPIData, error) {
	return graphQLCoverageFixture[*WeatherLocationAPIData](), nil
}
