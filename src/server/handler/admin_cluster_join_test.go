package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func TestShowClusterAddPageClearsJoinCredentials(t *testing.T) {
	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		w.WriteHeader(status)
		renderedTemplate = name
		renderedData = data
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	request := httptest.NewRequest(http.MethodGet, "/admin/nodes/add?joined=1", nil)
	request.AddCookie(&http.Cookie{Name: "cluster_join_token", Value: "one-time-token"})
	request.AddCookie(&http.Cookie{Name: "cluster_join_token_expires", Value: "2030-01-01T00:00:00Z"})
	recorder := httptest.NewRecorder()
	ShowClusterAddPage(recorder, request)
	if recorder.Code != http.StatusOK || renderedTemplate != "admin/admin_cluster_add.tmpl" {
		t.Fatalf("response status/template = %d/%q", recorder.Code, renderedTemplate)
	}
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", recorder.Header().Get("Cache-Control"))
	}
	if strings.Count(recorder.Header().Get("Set-Cookie"), "cluster_join_token") == 0 {
		t.Errorf("join-token cookies were not cleared: %q", recorder.Header().Get("Set-Cookie"))
	}
	if renderedData["join_complete"] != true || renderedData["restart_required"] != true || renderedData["join_token"] != "one-time-token" {
		t.Errorf("rendered join state = %#v", renderedData)
	}
}

func TestJoinExistingClusterFormRejectsInvalidAdminPathBeforeNetwork(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	config.SetGlobalConfig(&config.AppConfig{})

	previousRenderer := middleware.RenderHTML
	var renderStatus int
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		renderStatus = status
		renderedData = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("primary_url=https%3A%2F%2Fprimary.example.test&primary_admin_path=bad%2Fpath"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()
	JoinExistingClusterForm(recorder, request)
	if recorder.Code != http.StatusUnprocessableEntity || renderStatus != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d (render %d), want %d", recorder.Code, renderStatus, http.StatusUnprocessableEntity)
	}
	if !strings.Contains(renderedData["error"].(string), "valid primary admin path") {
		t.Errorf("error = %#v", renderedData["error"])
	}
}

func TestSetClusterAPIKeyAPIRejectsInvalidKeysWithoutPersistence(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{"key":`},
		{name: "too short", body: `{"key":"short"}`},
		{name: "non printable", body: `{"key":"` + strings.Repeat("a", 63) + "\n" + strings.Repeat("b", 1) + `"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(tt.body))
			SetClusterAPIKeyAPI(recorder, request)
			if recorder.Code != http.StatusBadRequest && recorder.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want invalid-request or validation error", recorder.Code)
			}
		})
	}
}

func TestClusterAddErrorRendersRequestedStatus(t *testing.T) {
	previous := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	config.SetGlobalConfig(&config.AppConfig{})
	previousRenderer := middleware.RenderHTML
	var templateName string
	var gotStatus int
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, _ map[string]interface{}) {
		gotStatus = status
		templateName = name
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	recorder := httptest.NewRecorder()
	renderClusterAddError(recorder, httptest.NewRequest(http.MethodPost, "/", nil), http.StatusBadRequest, "invalid")
	if recorder.Code != http.StatusBadRequest || gotStatus != http.StatusBadRequest || templateName != "admin/admin_cluster_add.tmpl" {
		t.Fatalf("rendered status/template = %d/%d/%q", recorder.Code, gotStatus, templateName)
	}
}

func TestClusterJoinAdminRoutesHandleInvalidAndUnavailableStates(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	config.SetGlobalConfig(&config.AppConfig{})
	setGlobalTestDualDB(t, nil, nil)

	previousRenderer := middleware.RenderHTML
	var renderStatus int
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		renderStatus = status
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	for _, key := range []string{"DATA_DIR", "CONFIG_DIR", "CACHE_DIR", "LOG_DIR"} {
		t.Setenv(key, t.TempDir())
	}
	tests := []struct {
		name    string
		method  string
		body    string
		handler http.HandlerFunc
		status  int
	}{
		{name: "remove page", method: http.MethodGet, handler: ShowClusterRemovePage, status: http.StatusOK},
		{name: "enable rejects invalid hostname", method: http.MethodPost, body: "hostname=bad%2Fhost", handler: EnableClusterMode, status: http.StatusUnprocessableEntity},
		{name: "enable requires remote database", method: http.MethodPost, body: "hostname=node.example.test", handler: EnableClusterMode, status: http.StatusBadRequest},
		{name: "join form rejects malformed primary URL", method: http.MethodPost, body: "primary_url=https%3A%2F%2Fprimary.example.test%2F%3Fsecret%3D1&primary_admin_path=admin", handler: JoinExistingClusterForm, status: http.StatusUnprocessableEntity},
		{name: "join token form rejects invalid hostname", method: http.MethodPost, body: "hostname=bad%2Fhost", handler: GenerateClusterJoinTokenForm, status: http.StatusUnprocessableEntity},
		{name: "join token form reports unavailable cluster", method: http.MethodPost, body: "hostname=node.example.test", handler: GenerateClusterJoinTokenForm, status: http.StatusServiceUnavailable},
		{name: "leave form reports unavailable cluster", method: http.MethodPost, handler: LeaveClusterForm, status: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(tt.method, "/admin/nodes", strings.NewReader(tt.body))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response := httptest.NewRecorder()
			renderStatus = 0
			tt.handler(response, request)
			if response.Code != tt.status {
				t.Fatalf("response status = %d, want %d; body=%s", response.Code, tt.status, response.Body.String())
			}
			if renderStatus != tt.status {
				t.Fatalf("render status = %d, want %d", renderStatus, tt.status)
			}
		})
	}

	apiTests := []struct {
		name    string
		body    string
		handler http.HandlerFunc
		status  int
	}{
		{name: "join token malformed body", body: `{"hostname":`, handler: GenerateClusterJoinTokenAPI, status: http.StatusBadRequest},
		{name: "join token invalid hostname", body: `{"hostname":"bad/host"}`, handler: GenerateClusterJoinTokenAPI, status: http.StatusUnprocessableEntity},
		{name: "join token unavailable cluster", body: `{"hostname":"node.example.test"}`, handler: GenerateClusterJoinTokenAPI, status: http.StatusServiceUnavailable},
		{name: "set key persistence unavailable", body: `{"key":"` + strings.Repeat("k", 64) + `"}`, handler: SetClusterAPIKeyAPI, status: http.StatusInternalServerError},
	}
	for _, tt := range apiTests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(tt.body))
			response := httptest.NewRecorder()
			tt.handler(response, request)
			if response.Code != tt.status {
				t.Fatalf("response status = %d, want %d; body=%s", response.Code, tt.status, response.Body.String())
			}
		})
	}

	removeKeyResponse := httptest.NewRecorder()
	RemoveClusterAPIKeyAPI(removeKeyResponse, httptest.NewRequest(http.MethodDelete, "/api", nil))
	if removeKeyResponse.Code != http.StatusInternalServerError {
		t.Fatalf("remove cluster key status = %d, want %d", removeKeyResponse.Code, http.StatusInternalServerError)
	}
	leaveAPIResponse := httptest.NewRecorder()
	LeaveClusterAPI(leaveAPIResponse, httptest.NewRequest(http.MethodPost, "/api", nil))
	if leaveAPIResponse.Code != http.StatusConflict {
		t.Fatalf("leave cluster API status = %d, want %d", leaveAPIResponse.Code, http.StatusConflict)
	}
}
