package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/service"
)

func TestAdminBlocklistFormsUsePostRedirectGet(t *testing.T) {
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	handler := &AdminBlocklistHandler{Manager: service.NewBlocklistManager(t.TempDir(), config.BlocklistConfig{})}
	tests := []struct {
		name string
		path string
		form url.Values
		call func(http.ResponseWriter, *http.Request)
	}{
		{name: "delete source confirmation mismatch", path: "/server/admin/network/blocklists/sources/sample/delete", form: url.Values{"confirm": {"other"}}, call: handler.DeleteSourceForm},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := strings.NewReader(test.form.Encode())
			req := httptest.NewRequest(http.MethodPost, test.path, body)
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			routeContext := chi.NewRouteContext()
			routeContext.URLParams.Add("id", "sample")
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeContext))
			response := httptest.NewRecorder()
			test.call(response, req)
			if test.name == "delete source confirmation mismatch" {
				if response.Code != http.StatusUnprocessableEntity {
					t.Fatalf("status = %d, want 422", response.Code)
				}
			} else {
				if response.Code != http.StatusSeeOther {
					t.Fatalf("status = %d, want 303", response.Code)
				}
				if got := response.Header().Get("Location"); got != "/server/admin/network/blocklists" {
					t.Errorf("redirect location = %q", got)
				}
			}
		})
	}
}

func TestRunBlocklistSourceFormActionRedirectsWithOutcome(t *testing.T) {
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	handler := &AdminBlocklistHandler{Manager: service.NewBlocklistManager(t.TempDir(), config.BlocklistConfig{})}
	for _, test := range []struct {
		name       string
		statusCode int
	}{
		{name: "success", statusCode: http.StatusNoContent},
		{name: "failure", statusCode: http.StatusInternalServerError},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/server/admin/network/blocklists", nil)
			response := httptest.NewRecorder()
			handler.runSourceFormAction(response, req, map[string]string{"enabled": "true"}, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.statusCode)
			})
			want := test.statusCode
			if test.name == "success" {
				want = http.StatusSeeOther
			}
			if response.Code != want {
				t.Fatalf("status = %d, want %d", response.Code, want)
			}
			if test.name == "success" {
				if got := response.Header().Get("Location"); got != "/server/admin/network/blocklists" {
					t.Errorf("redirect location = %q", got)
				}
			}
			if test.name == "success" {
				foundFlash := false
				for _, cookie := range response.Result().Cookies() {
					foundFlash = foundFlash || cookie.Name == FlashCookieName
				}
				if !foundFlash {
					t.Errorf("redirect did not set the %q flash cookie", FlashCookieName)
				}
			}
		})
	}
}

func TestAdminBlocklistFormsRejectMalformedAndUnknownActions(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	blocklists := config.BlocklistConfig{Enabled: true}
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{Security: config.SecurityConfig{Blocklists: blocklists}}})
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	handler := &AdminBlocklistHandler{Manager: service.NewBlocklistManager(t.TempDir(), blocklists)}
	tests := []struct {
		name   string
		call   func(http.ResponseWriter, *http.Request)
		body   string
		path   string
		status int
	}{
		{name: "settings parse error", call: handler.SaveSettingsForm, body: "%", path: "/server/admin/network/blocklists", status: http.StatusBadRequest},
		{name: "create parse error", call: handler.CreateSourceForm, body: "%", path: "/server/admin/network/blocklists/sources", status: http.StatusBadRequest},
		{name: "patch parse error", call: handler.PatchSourceForm, body: "%", path: "/server/admin/network/blocklists/sources/sample", status: http.StatusBadRequest},
		{name: "delete parse error", call: handler.DeleteSourceForm, body: "%", path: "/server/admin/network/blocklists/sources/sample/delete", status: http.StatusUnprocessableEntity},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(test.body))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response := httptest.NewRecorder()
			test.call(response, request)
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d", response.Code, test.status)
			}
		})
	}

	for _, test := range []struct {
		name string
		call func(http.ResponseWriter, *http.Request)
		path string
		body string
	}{
		{name: "create invalid identifier", call: handler.CreateSourceForm, path: "/server/admin/network/blocklists/sources", body: "id=bad+id&type=ip&url=https%3A%2F%2Fexample.test%2Flist"},
		{name: "patch unknown source", call: handler.PatchSourceForm, path: "/server/admin/network/blocklists/sources/missing", body: "type=ip"},
		{name: "update unknown source", call: handler.UpdateSourceForm, path: "/server/admin/network/blocklists/sources/missing/update", body: ""},
		{name: "delete unknown source", call: handler.DeleteSourceForm, path: "/server/admin/network/blocklists/sources/missing/delete", body: "confirm=missing"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(test.body))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			routeContext := chi.NewRouteContext()
			routeContext.URLParams.Add("id", "missing")
			request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeContext))
			response := httptest.NewRecorder()
			test.call(response, request)
			if response.Code != http.StatusNotFound && response.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want source validation failure", response.Code)
			}
		})
	}
}
