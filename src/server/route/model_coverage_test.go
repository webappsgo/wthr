package route

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/service"
)

func TestNetworkPortJSONContract(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    NetworkPort
		json    string
		config  any
		wantErr bool
	}{
		{name: "numeric", input: `8443`, want: "8443", json: `8443`, config: 8443},
		{name: "numeric string", input: `"443"`, want: "443", json: `443`, config: 443},
		{name: "dual port with whitespace", input: `"8080, 8443"`, want: "8080,8443", json: `"8080,8443"`, config: "8080,8443"},
		{name: "lower boundary", input: `1`, want: "1", json: `1`, config: 1},
		{name: "upper boundary", input: `65535`, want: "65535", json: `65535`, config: 65535},
		{name: "zero", input: `0`, wantErr: true},
		{name: "negative", input: `-1`, wantErr: true},
		{name: "too large", input: `65536`, wantErr: true},
		{name: "fraction", input: `80.5`, wantErr: true},
		{name: "three ports", input: `"80,443,8080"`, wantErr: true},
		{name: "empty", input: `""`, wantErr: true},
		{name: "null", input: `null`, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var port NetworkPort
			err := json.Unmarshal([]byte(test.input), &port)
			if (err != nil) != test.wantErr {
				t.Fatalf("UnmarshalJSON(%s) error = %v, wantErr %t", test.input, err, test.wantErr)
			}
			if test.wantErr {
				return
			}
			if port != test.want {
				t.Fatalf("port = %q, want %q", port, test.want)
			}
			encoded, err := json.Marshal(port)
			if err != nil {
				t.Fatalf("MarshalJSON: %v", err)
			}
			if string(encoded) != test.json {
				t.Fatalf("port JSON = %s, want %s", encoded, test.json)
			}
			if got := port.ConfigValue(); !reflect.DeepEqual(got, test.config) {
				t.Fatalf("ConfigValue() = %#v, want %#v", got, test.config)
			}
		})
	}
}

func TestGeoJSONCoordinateWireForms(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "number", input: `-74.5`, want: `-74.5`},
		{name: "nested coordinates", input: `[-74,40,[1,2]]`, want: `[-74,40,[1,2]]`},
		{name: "empty coordinate", input: ``, wantErr: true},
		{name: "invalid scalar", input: `"north"`, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var coordinate GeoJSONCoordinate
			err := coordinate.UnmarshalJSON([]byte(test.input))
			if (err != nil) != test.wantErr {
				t.Fatalf("UnmarshalJSON(%q) error = %v, wantErr %t", test.input, err, test.wantErr)
			}
			if test.wantErr {
				return
			}
			encoded, err := json.Marshal(coordinate)
			if err != nil {
				t.Fatalf("MarshalJSON: %v", err)
			}
			var got any
			var want any
			if err := json.Unmarshal(encoded, &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(test.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("coordinate JSON = %s, want %s", encoded, test.want)
			}
		})
	}
	coordinate := GeoJSONCoordinate{Children: []GeoJSONCoordinate{}}
	encoded, err := json.Marshal(coordinate)
	if err != nil || string(encoded) != `[]` {
		t.Fatalf("empty children marshal = %s, %v; want []", encoded, err)
	}
}

func TestPublicHealthChecksMarshalOmitsEmptyAndIncludesDatasetStatuses(t *testing.T) {
	encoded, err := json.Marshal(PublicHealthChecks{
		Database: "ok", Cache: "degraded",
		Datasets: []PublicHealthDatasetCheck{{Key: "cities", Status: "ready"}, {Key: "zip", Status: ""}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"database": "ok", "cache": "degraded", "cities": "ready"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("health checks = %#v, want %#v", got, want)
	}
	empty, err := json.Marshal(PublicHealthChecks{})
	if err != nil || string(empty) != `{}` {
		t.Fatalf("empty health checks = %s, %v; want {}", empty, err)
	}
}

func TestPrivacySettingsTracksExplicitTorPreference(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		set     bool
		value   *bool
		wantErr bool
	}{
		{name: "omitted", input: `{"visibility":"public"}`},
		{name: "explicit false", input: `{"use_tor_network":false}`, set: true, value: boolPointer(false)},
		{name: "explicit true", input: `{"use_tor_network":true}`, set: true, value: boolPointer(true)},
		{name: "wrong type", input: `{"use_tor_network":"yes"}`, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var settings PrivacySettings
			err := json.Unmarshal([]byte(test.input), &settings)
			if (err != nil) != test.wantErr {
				t.Fatalf("UnmarshalJSON error = %v, wantErr %t", err, test.wantErr)
			}
			if test.wantErr {
				return
			}
			if settings.UseTorNetworkSet != test.set || !reflect.DeepEqual(settings.UseTorNetwork, test.value) {
				t.Fatalf("Tor preference = (%v, set=%t), want (%v, set=%t)", settings.UseTorNetwork, settings.UseTorNetworkSet, test.value, test.set)
			}
		})
	}
}

func TestPageRegistryDirectChildrenSortsAndRejectsIncompleteMetadata(t *testing.T) {
	registry := NewPageRegistry()
	add := func(path string, metadata PageMetadata) {
		t.Helper()
		if err := registry.Add(Route{Method: http.MethodGet, Kind: KindPage, Path: path, Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})}, metadata); err != nil {
			t.Fatalf("Add(%s): %v", path, err)
		}
	}
	add("/admin/security", PageMetadata{TitleKey: "security.title", DescKey: "security.desc", Order: 2})
	add("/admin/accounts", PageMetadata{TitleKey: "accounts.title", DescKey: "accounts.desc", Order: 1})
	add("/admin/accounts/detail", PageMetadata{TitleKey: "detail.title", DescKey: "detail.desc", Order: 3})
	children, err := registry.DirectChildren("/admin")
	if err != nil {
		t.Fatal(err)
	}
	if len(children) != 2 || children[0].Path != "/admin/accounts" || children[1].Path != "/admin/security" {
		t.Fatalf("DirectChildren = %#v, want ordered immediate children", children)
	}
	if children, err := registry.DirectChildren("/missing"); err != nil || len(children) != 0 {
		t.Fatalf("DirectChildren for absent hub = %#v, %v; want empty", children, err)
	}
	add("/admin/logs", PageMetadata{TitleKey: "logs.title", Order: 3})
	if _, err := registry.DirectChildren("/admin"); err == nil {
		t.Fatal("DirectChildren accepted missing description metadata")
	}
}

func TestRegistryFiltersRoutesAndProvidesRequestContext(t *testing.T) {
	router := chi.NewRouter()
	registry := NewRegistry(router, Conditions{"optional": false})
	newHandler := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if route, ok := FromContext(r.Context()); !ok || route.ResponseStatus != status {
				t.Errorf("FromContext() = (%+v, %t), want response status %d", route, ok, status)
			}
			w.WriteHeader(status)
		}
	}
	definitions := []Route{
		{Method: http.MethodGet, Kind: KindAPI, Path: "/api/v1/public", OperationID: "public", Summary: "Public", Auth: "none", Listed: true, ResponseStatus: http.StatusOK, Handler: newHandler(http.StatusOK)},
		{Method: http.MethodGet, Kind: KindAPI, Path: "/api/v1/owner", OperationID: "owner", Summary: "Owner", Auth: "owner", Listed: true, Handler: newHandler(http.StatusNoContent)},
		{Method: http.MethodGet, Kind: KindAPI, Path: "/api/v1/operator", OperationID: "operator", Summary: "Operator", Auth: "operator", Handler: newHandler(http.StatusNoContent)},
		{Method: http.MethodGet, Kind: KindAPI, Path: "/api/v1/token", OperationID: "token", Summary: "Token", Auth: "token", Listed: true, Handler: newHandler(http.StatusNoContent)},
		{Method: http.MethodGet, Kind: KindAPI, Path: "/api/v1/service", OperationID: "service", Summary: "Service", Auth: "service", Handler: newHandler(http.StatusNoContent)},
		{Method: http.MethodGet, Kind: KindAPI, Path: "/api/v1/optional", OperationID: "optional", Summary: "Optional", Auth: "none", Listed: true, MountedWhen: "optional", Handler: newHandler(http.StatusNoContent)},
		{Method: http.MethodGet, Kind: KindInternal, Path: "/debug/status", Auth: "none", Internal: true, Handler: newHandler(http.StatusNoContent)},
		{Method: http.MethodGet, Kind: KindAPI, Path: "/api/{api_version}/server/preferences", OperationID: "preferences", Summary: "Preferences", Auth: "owner", Listed: true, Handler: newHandler(http.StatusNoContent)},
	}
	for _, definition := range definitions {
		if err := registry.Add(definition); err != nil {
			t.Fatalf("Add(%s): %v", definition.Path, err)
		}
	}
	if got := len(registry.Routes()); got != len(definitions) {
		t.Fatalf("Routes() has %d entries, want %d", got, len(definitions))
	}
	if got := len(registry.MountedRoutes()); got != len(definitions)-1 {
		t.Fatalf("MountedRoutes() has %d entries, want disabled optional excluded", got)
	}
	if got := len(registry.OpenAPIRoutes()); got != 5 {
		t.Fatalf("OpenAPIRoutes() has %d entries, want public/owner/token/optional", got)
	}
	if got := len(registry.ServedOpenAPIRoutes()); got != 4 {
		t.Fatalf("ServedOpenAPIRoutes() has %d entries, want mounted public/owner/token", got)
	}
	if got := len(registry.LLMSRoutes()); got != 4 {
		t.Fatalf("LLMSRoutes() has %d entries, want public/owner/token", got)
	}
	if got := registry.MCPRoutes("user"); len(got) != 1 {
		t.Fatalf("MCPRoutes(user) has %d entries, want public routes only", len(got))
	}
	if got := registry.MCPRoutes("token"); len(got) != 2 {
		t.Fatalf("MCPRoutes(token) has %d entries, want public and token routes", len(got))
	}
	if got := registry.MCPRoutes("owner"); len(got) != 3 {
		t.Fatalf("MCPRoutes(owner) has %d entries, want public, owner, and token routes", len(got))
	}
	if got := registry.MCPRoutes("operator"); len(got) != 4 {
		t.Fatalf("MCPRoutes(operator) has %d entries, want public, owner, operator, token", len(got))
	}
	if route, ok := registry.Find(http.MethodGet, "/api/v1/public"); !ok || route.OperationID != "public" {
		t.Fatalf("Find(public) = (%+v, %t)", route, ok)
	}
	if _, ok := registry.Find(http.MethodPost, "/api/v1/public"); ok {
		t.Fatal("Find matched a different method")
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/public", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("mounted route status = %d, want 200", response.Code)
	}
	if _, ok := FromContext(context.Background()); ok {
		t.Fatal("FromContext found route metadata on an ordinary context")
	}
}

func TestRegistrySetConditionValidationAndExpectedKinds(t *testing.T) {
	var nilRegistry *Registry
	if err := nilRegistry.SetCondition("x", true); err == nil {
		t.Fatal("SetCondition on nil registry succeeded")
	}
	registry := NewRegistry(chi.NewRouter(), nil)
	if err := registry.SetCondition("", true); err == nil {
		t.Fatal("SetCondition accepted an empty name")
	}
	if err := registry.SetCondition("optional", true); err != nil {
		t.Fatalf("SetCondition before routes: %v", err)
	}
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	if err := registry.Add(Route{Method: http.MethodGet, Kind: KindPage, Path: "/about", Auth: "none", Handler: handler}); err != nil {
		t.Fatalf("Add page: %v", err)
	}
	if err := registry.SetCondition("later", true); err == nil {
		t.Fatal("SetCondition after route registration succeeded")
	}
	for _, path := range []string{"/metrics", "/server/metrics", "/api/metrics", "/x/server/metrics", "/debug/status", "/x/debug/status"} {
		if got := expectedKind(path, KindPage); got != KindInternal {
			t.Errorf("expectedKind(%q) = %q, want internal", path, got)
		}
	}
	if got := expectedKind("/mcp", KindPage); got != KindAPI {
		t.Errorf("expectedKind(/mcp) = %q, want api", got)
	}
	if got := expectedKind("/server/auth/oidc/{provider}/backchannel-logout", KindPage); got != KindAPI {
		t.Errorf("expectedKind(OIDC back-channel logout) = %q, want api", got)
	}
	if got := expectedKind("/unusual", KindAPI); got != KindAPI {
		t.Errorf("expectedKind explicit API = %q, want api", got)
	}
	if got := expectedKind("/about", KindPage); got != KindPage {
		t.Errorf("expectedKind page = %q, want page", got)
	}
}

func TestCatalogBindRequiresKnownDefinitionAndHandler(t *testing.T) {
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	route, err := Bind("health.page", handler)
	if err != nil {
		t.Fatalf("Bind(health.page): %v", err)
	}
	if route.Handler == nil || route.Path == "" {
		t.Fatalf("Bind(health.page) returned incomplete definition: %+v", route)
	}
	if _, err := Bind("missing.definition", handler); err == nil {
		t.Fatal("Bind accepted an unknown route definition")
	}
	if bound := MustBind("health.page", handler); bound.Handler == nil {
		t.Fatal("MustBind returned an unbound definition")
	}
	defer func() {
		if recover() == nil {
			t.Error("MustBind did not panic for an unknown route")
		}
	}()
	MustBind("missing.definition", handler)
}

func TestSAMLProviderConfigFromRequestCopiesWritableFields(t *testing.T) {
	allowCustom := true
	request := SAMLProviderRequest{
		Name: "sso", DisplayName: "SSO", Enabled: true, IDPMetadataURL: "https://idp.example/metadata",
		IDPMetadataXML: "<metadata/>", SPEntityID: "sp", ACSURL: "https://sp.example/acs",
		WantAssertionsSigned: true, SignRequests: true, ClockSkew: "2m", AutoRegister: true,
		AttributeMapping:   service.SAMLAttributeMap{Username: "uid"},
		UsernameResolution: service.SAMLUsernameConfig{Mode: "prompt_on_first_login", AllowCustomOnFirstLogin: &allowCustom},
		AdminGroups:        []string{"admins"}, RoleMapping: map[string][]string{"admin": {"admins"}},
		NameIDFormat: "persistent", AutoGenerateCert: true, SPCertPath: "/cert", SPKeyPath: "/key",
		CertExpiryDays: 365, SLOEnabled: true, IDPSLOURL: "https://idp.example/logout", AllowIDPInitiated: true,
	}
	got := SAMLProviderConfigFromRequest(request)
	if got.Name != request.Name || got.IDPMetadataXML != request.IDPMetadataXML || got.SPCertPath != request.SPCertPath || got.SPKeyPath != request.SPKeyPath {
		t.Fatalf("SAML config lost writable values: %+v", got)
	}
	if !got.Enabled || !got.WantAssertionsSigned || !got.SignRequests || !got.SLOEnabled || !got.AllowIDPInitiated || got.CertExpiryDays != 365 {
		t.Fatalf("SAML config lost boolean or numeric values: %+v", got)
	}
}

func TestGeoJSONRejectsNonFiniteNumbers(t *testing.T) {
	value := math.Inf(1)
	if _, err := json.Marshal(GeoJSONCoordinate{Value: &value}); err == nil {
		t.Fatal("GeoJSON coordinate encoded a non-finite number")
	}
}
