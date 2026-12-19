package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
)

func TestShowAdminNetworkAndPrivacyPagesRenderCurrentConfig(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	current := config.DefaultAppConfig()
	current.Server.Address = "127.0.0.1"
	current.Server.Port = "8080,8443"
	current.Server.SSL.Enabled = true
	current.Server.TrustedProxies.Additional = []string{"192.0.2.1"}
	current.Server.TrustedProxies.ClientIPHeader = "X-Forwarded-For"
	config.SetGlobalConfig(current)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })

	previousRenderer := middleware.RenderHTML
	var templateName string
	var rendered map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		templateName, rendered = name, data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	request := httptest.NewRequest(http.MethodGet, "/server/administration/network", nil)
	response := httptest.NewRecorder()
	(&AdminNetworkHandler{}).ShowAdminNetworkPage(response, request)
	network, ok := rendered["Network"].(route.NetworkSettingsResponse)
	if response.Code != http.StatusOK || templateName != "admin/admin_network.tmpl" || !ok {
		t.Fatalf("network render status=%d template=%q data=%#v", response.Code, templateName, rendered)
	}
	if len(network.Listeners) != 2 || network.Listeners[0].Port != "8080" || network.Listeners[1].Port != "8443" || network.Listeners[1].Protocol != "https" {
		t.Fatalf("network listeners = %#v", network.Listeners)
	}
	if network.TrustedProxies.ClientIPHeader != "X-Forwarded-For" || len(network.TrustedProxies.Additional) != 1 || !network.TLS.Enabled {
		t.Fatalf("network settings = %#v", network)
	}

	request = httptest.NewRequest(http.MethodGet, "/server/administration/privacy", nil)
	response = httptest.NewRecorder()
	ShowAdminPrivacyPage(response, request)
	privacy, ok := rendered["Privacy"].(config.PrivacyConfig)
	rows, rowsOK := rendered["SharingFormRows"].([]privacySharingFormRow)
	if response.Code != http.StatusOK || templateName != "admin/admin_privacy.tmpl" || !ok || !rowsOK {
		t.Fatalf("privacy render status=%d template=%q data=%#v", response.Code, templateName, rendered)
	}
	if len(rows) != 20 || len(privacy.Data.Sharing) != len(current.Server.Privacy.Data.Sharing) {
		t.Fatalf("privacy render data has %d rows: %#v", len(rows), rendered)
	}
}

func TestNetworkSettingsViewUsesLiveTransportState(t *testing.T) {
	cfg := config.DefaultAppConfig()
	cfg.Server.Address = "0.0.0.0"
	cfg.Server.Port = "9000"
	cfg.Server.Tor.Enabled = true

	view := networkSettingsView(cfg, nil)
	if view.TLS.Enabled || len(view.Listeners) != 1 || view.Listeners[0].Address != "0.0.0.0" || view.Listeners[0].Port != "9000" {
		t.Fatalf("network view = %#v", view)
	}
	if view.Tor.State != "unavailable" || view.TrustedProxies.Additional == nil || view.TrustedProxies.ClientIPHeader != "auto" {
		t.Fatalf("network view defaults = %#v", view)
	}
}

func TestSaveAdminNetworkFormRejectsInvalidFields(t *testing.T) {
	setupAdminContentConfig(t)
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		w.WriteHeader(status)
		if data["form_error"] != nil {
			_, _ = w.Write([]byte(`<div class="alert-error">refused</div>`))
		}
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	for _, test := range []struct {
		name   string
		values url.Values
		status int
	}{
		{name: "unknown field", values: url.Values{"address": {"127.0.0.1"}, "port": {"8080"}, "unknown": {"value"}}, status: http.StatusBadRequest},
		{name: "invalid address", values: url.Values{"address": {"bad\naddress"}, "port": {"8080"}}, status: http.StatusUnprocessableEntity},
		{name: "invalid port", values: url.Values{"address": {"127.0.0.1"}, "port": {"0"}}, status: http.StatusUnprocessableEntity},
		{name: "invalid proxy", values: url.Values{"address": {"127.0.0.1"}, "port": {"8080"}, "proxy.trusted": {"192.0.2.9/24"}}, status: http.StatusUnprocessableEntity},
		{name: "proxy DNS name", values: url.Values{"address": {"127.0.0.1"}, "port": {"8080"}, "proxy.trusted": {"proxy.example.com"}}, status: http.StatusUnprocessableEntity},
		{name: "invalid header", values: url.Values{"address": {"127.0.0.1"}, "port": {"8080"}, "proxy.ip_header": {"Bad Header"}}, status: http.StatusUnprocessableEntity},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			request := httptestFormRequest(http.MethodPost, "/server/administration/network", test.values)
			(&AdminNetworkHandler{}).SaveAdminNetworkForm(response, request)
			if response.Code != test.status || response.Header().Get("Location") != "" {
				t.Fatalf("network form refusal status = %d location=%q", response.Code, response.Header().Get("Location"))
			}
			if !strings.Contains(response.Body.String(), "alert-error") {
				t.Fatalf("network form refusal did not render an error: %s", response.Body.String())
			}
		})
	}
}

func TestAdminNetworkAndPrivacyFormsPersistSettings(t *testing.T) {
	setupAdminContentConfig(t)
	if err := config.WriteSetting("server.address", "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSetting("server.port", 8080); err != nil {
		t.Fatal(err)
	}
	h := &AdminNetworkHandler{}

	networkForm := url.Values{
		"address":         {"0.0.0.0"},
		"port":            {"8090,8443"},
		"proxy.trusted":   {"192.0.2.1\n198.51.100.0/24\n"},
		"proxy.ip_header": {"X-Forwarded-For"},
	}
	networkRequest := httptestFormRequest(http.MethodPost, "/server/administration/network", networkForm)
	networkResponse := httptestResponse()
	h.SaveAdminNetworkForm(networkResponse, networkRequest)
	if networkResponse.Code != http.StatusSeeOther {
		t.Fatalf("network form status = %d, want 303", networkResponse.Code)
	}
	got, err := config.CurrentConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got.Server.Address != "0.0.0.0" || got.Server.Port != "8090,8443" || len(got.Server.TrustedProxies.Additional) != 2 || got.Server.TrustedProxies.ClientIPHeader != "X-Forwarded-For" {
		t.Fatalf("network settings after form = %#v", got.Server)
	}

	privacyForm := url.Values{
		"privacy.data.sold":                       {"1"},
		"privacy.data.stored_on_server":           {"1"},
		"privacy.data.sharing.0.condition":        {"Service providers"},
		"privacy.data.sharing.0.when":             {"When required"},
		"privacy.data.sharing.0.data":             {"Limited data"},
		"privacy.retention.period":                {"While the account is active"},
		"privacy.retention.export_available":      {"1"},
		"privacy.retention.deletion_available":    {"1"},
		"privacy.consent.show_until_acknowledged": {"1"},
		"privacy.consent.message":                 {"Consent message"},
		"privacy.consent.message_if_sold":         {"Sale notice"},
		"privacy.consent.policy_text":             {"Privacy Policy"},
		"privacy.consent.policy_url":              {"/server/privacy"},
		"privacy.consent.policy_version":          {"2"},
		"privacy.consent.buttons_decline":         {"Decline"},
		"privacy.consent.buttons_accept":          {"Accept"},
		"privacy.consent.show_preferences":        {"1"},
		"privacy.consent.preferences_text":        {"Preferences"},
		"privacy.cookies.preferences_enabled":     {"1"},
		"privacy.cookies.analytics_enabled":       {"0"},
	}
	privacyRequest := httptestFormRequest(http.MethodPost, "/server/administration/privacy", privacyForm)
	privacyResponse := httptestResponse()
	SaveAdminPrivacyForm(privacyResponse, privacyRequest)
	if privacyResponse.Code != http.StatusSeeOther {
		t.Fatalf("privacy form status = %d, want 303", privacyResponse.Code)
	}
	got, err = config.CurrentConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !got.Server.Privacy.Data.Sold || len(got.Server.Privacy.Data.Sharing) != 1 || got.Server.Privacy.Data.Sharing[0].Condition != "Service providers" {
		t.Fatalf("privacy settings after form = %#v", got.Server.Privacy)
	}
	if len(got.Server.Privacy.ThirdParty.Services) != len(config.DefaultPrivacyConfig().ThirdParty.Services) {
		t.Fatal("privacy form changed the automatically managed third-party services")
	}
}

func TestPrivacyFormRejectsUnknownAndInvalidSharingFields(t *testing.T) {
	for _, form := range []map[string][]string{
		{"privacy.unknown": {"value"}},
		{"privacy.data.sharing.20.condition": {"outside limit"}},
		{"privacy.data.sold": {"maybe"}},
	} {
		if _, err := privacyFormPatch(form); err == nil {
			t.Errorf("privacy form %v was accepted", form)
		}
	}
}

func httptestFormRequest(method, target string, values url.Values) *http.Request {
	request, _ := http.NewRequest(method, target, strings.NewReader(values.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return request
}

func httptestResponse() *httptest.ResponseRecorder {
	return httptest.NewRecorder()
}
