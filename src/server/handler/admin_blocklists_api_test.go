package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/service"
)

func TestValidBlocklistFormatBySourceType(t *testing.T) {
	for _, tc := range []struct {
		format, sourceType string
		want               bool
	}{
		{"", "ip", true}, {"hosts", "ip", true}, {"cidr", "domain", false},
		{"plain", "domain", true}, {"unknown", "ip", false},
	} {
		if got := validBlocklistFormat(tc.format, tc.sourceType); got != tc.want {
			t.Errorf("validBlocklistFormat(%q, %q) = %v, want %v", tc.format, tc.sourceType, got, tc.want)
		}
	}
	cfg := config.BlocklistConfig{ExtraSources: []config.BlocklistSourceConfig{{ID: "custom"}}}
	if source, ok := findSourceConfig(cfg, "custom"); !ok || source.ID != "custom" || sourceConfigIndex(cfg, "custom") != 0 {
		t.Fatalf("custom source lookup = (%+v, %v), index %d", source, ok, sourceConfigIndex(cfg, "custom"))
	}
}

func TestDecodeBlocklistJSONRejectsMalformedAndUnknownFields(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{"enabled":`},
		{name: "unknown field", body: `{"enabled":true,"unexpected":1}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(tt.body))
			var patch blocklistSettingsPatch
			if decodeBlocklistJSON(recorder, request, &patch) {
				t.Fatal("invalid JSON was accepted")
			}
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
			}
		})
	}
}

func TestDecodeBlocklistJSONAllowsEmptyBody(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPatch, "/", bytes.NewReader(nil))
	var patch blocklistSettingsPatch
	if !decodeBlocklistJSON(recorder, request, &patch) {
		t.Fatalf("empty body rejected: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestDecodeBlocklistJSONRejectsTrailingAndOversizedBodies(t *testing.T) {
	for name, body := range map[string]string{
		"trailing value": `{} {}`,
		"oversized":      strings.Repeat(" ", (1<<20)+1),
	} {
		t.Run(name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(body))
			var patch blocklistSettingsPatch
			if decodeBlocklistJSON(recorder, request, &patch) {
				t.Fatal("invalid body was accepted")
			}
			want := http.StatusBadRequest
			if name == "oversized" {
				want = http.StatusRequestEntityTooLarge
			}
			if recorder.Code != want {
				t.Fatalf("status = %d, want %d; body=%s", recorder.Code, want, recorder.Body.String())
			}
		})
	}
}

func TestAdminBlocklistReadEndpointsReturnConsistentSummaries(t *testing.T) {
	manager := service.NewBlocklistManager(t.TempDir(), config.BlocklistConfig{Enabled: true, AutoUpdate: true, Action: "drop"})
	handler := &AdminBlocklistHandler{Manager: manager}
	for _, endpoint := range []struct {
		name string
		h    http.HandlerFunc
	}{
		{name: "get", h: handler.Get},
		{name: "stats", h: handler.Stats},
	} {
		t.Run(endpoint.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			endpoint.h(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, body=%s", recorder.Code, recorder.Body.String())
			}
			var response map[string]interface{}
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if response["ok"] != true {
				t.Fatalf("ok = %#v, want true", response["ok"])
			}
			data, ok := response["data"].(map[string]interface{})
			if !ok {
				t.Fatalf("data = %#v, want object", response["data"])
			}
			if endpoint.name == "get" && data["action"] != "drop" {
				t.Errorf("action = %#v, want drop", data["action"])
			}
			if endpoint.name == "stats" && data["enabled"] != true {
				t.Errorf("enabled = %#v, want true", data["enabled"])
			}
		})
	}
}

func TestAdminBlocklistUpdateAllUsesDocumentedResponseShape(t *testing.T) {
	handler := &AdminBlocklistHandler{Manager: service.NewBlocklistManager(t.TempDir(), config.BlocklistConfig{})}
	request := httptest.NewRequest(http.MethodPost, "/blocklists/update", strings.NewReader(`{}`))
	response := httptest.NewRecorder()
	handler.UpdateAll(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
	}
	var envelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode blocklist update response: %v", err)
	}
	if len(envelope.Data) != 2 || string(envelope.Data["started"]) != "true" || string(envelope.Data["results"]) != "[]" {
		t.Fatalf("blocklist update data = %v, want only started:true and results:[]", envelope.Data)
	}
}

func TestAdminBlocklistCheckIPRejectsInvalidAddress(t *testing.T) {
	handler := &AdminBlocklistHandler{Manager: service.NewBlocklistManager(t.TempDir(), config.BlocklistConfig{})}
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("ip", "not-an-ip")
	request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeContext))
	recorder := httptest.NewRecorder()
	handler.CheckIP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", recorder.Code, http.StatusBadRequest, recorder.Body.String())
	}
}

func TestAdminBlocklistPatchSettingsPersistsConfigAndManagerState(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	previous := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Security.Blocklists = config.BlocklistConfig{Enabled: true, Action: "drop"}
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	manager := service.NewBlocklistManager(t.TempDir(), cfg.Server.Security.Blocklists)
	handler := &AdminBlocklistHandler{Manager: manager}

	request := httptest.NewRequest(http.MethodPatch, "/blocklists", strings.NewReader(`{"enabled":false,"auto_update":true,"action":"reject","reject_message":"Blocked by policy","log_blocked":true}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.PatchSettings(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var envelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode blocklist settings response: %v", err)
	}
	if len(envelope.Data) != 5 {
		t.Fatalf("blocklist settings response keys = %v, want exactly five settings", envelope.Data)
	}
	want := config.BlocklistConfig{Enabled: false, AutoUpdate: true, Action: "reject", RejectMessage: "Blocked by policy", LogBlocked: true}
	if got := config.GetGlobalConfig().Server.Security.Blocklists; !reflect.DeepEqual(got, want) {
		t.Errorf("saved config = %+v, want %+v", got, want)
	}
	if got := manager.Config(); !reflect.DeepEqual(got, want) {
		t.Errorf("manager config = %+v, want %+v", got, want)
	}
}

func TestAdminBlocklistPatchSettingsRejectsUnsupportedAction(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Security.Blocklists = config.BlocklistConfig{Action: "drop"}
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	handler := &AdminBlocklistHandler{Manager: service.NewBlocklistManager(t.TempDir(), cfg.Server.Security.Blocklists)}
	request := httptest.NewRequest(http.MethodPatch, "/blocklists", strings.NewReader(`{"action":"redirect"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.PatchSettings(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestAdminBlocklistSourceCreatePatchAndDelete(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Security.Blocklists = config.BlocklistConfig{Enabled: true, Action: "reject"}
	config.SetGlobalConfig(cfg)
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	handler := &AdminBlocklistHandler{Manager: service.NewBlocklistManager(t.TempDir(), cfg.Server.Security.Blocklists)}

	request := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/blocklists/sources", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.CreateSource(response, req)
		return response
	}
	created := request(http.MethodPost, `{"id":"custom-list","type":"ip","url":"https://1.1.1.1/list","enabled":false}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}
	if got := config.GetGlobalConfig().Server.Security.Blocklists.ExtraSources; len(got) != 1 || got[0].ID != "custom-list" || got[0].Format != "auto" || got[0].Enabled {
		t.Fatalf("created source config = %+v", got)
	}

	patchReq := httptest.NewRequest(http.MethodPatch, "/blocklists/sources/custom-list", strings.NewReader(`{"enabled":true}`))
	patchReq.Header.Set("Content-Type", "application/json")
	patchReq = withURLParam(patchReq, "id", "custom-list")
	patchResponse := httptest.NewRecorder()
	handler.PatchSource(patchResponse, patchReq)
	if patchResponse.Code != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", patchResponse.Code, patchResponse.Body.String())
	}
	if got := config.GetGlobalConfig().Server.Security.Blocklists.ExtraSources[0].Enabled; !got {
		t.Fatal("patched source remains disabled")
	}

	deleteReq := withURLParam(httptest.NewRequest(http.MethodDelete, "/blocklists/sources/custom-list", nil), "id", "custom-list")
	deleteResponse := httptest.NewRecorder()
	handler.DeleteSource(deleteResponse, deleteReq)
	if deleteResponse.Code != http.StatusNoContent || len(config.GetGlobalConfig().Server.Security.Blocklists.ExtraSources) != 0 {
		t.Fatalf("delete status=%d config=%+v", deleteResponse.Code, config.GetGlobalConfig().Server.Security.Blocklists.ExtraSources)
	}

	builtInReq := withURLParam(httptest.NewRequest(http.MethodDelete, "/blocklists/sources/firehol_level1", nil), "id", "firehol_level1")
	builtInResponse := httptest.NewRecorder()
	handler.DeleteSource(builtInResponse, builtInReq)
	if builtInResponse.Code != http.StatusForbidden {
		t.Fatalf("built-in delete status=%d body=%s", builtInResponse.Code, builtInResponse.Body.String())
	}
}

func TestAdminBlocklistSourceCreateRejectsInvalidInput(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	config.SetGlobalConfig(cfg)
	t.Setenv("CONFIG_DIR", t.TempDir())
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	handler := &AdminBlocklistHandler{Manager: service.NewBlocklistManager(t.TempDir(), cfg.Server.Security.Blocklists)}
	for _, body := range []string{
		`{"id":"firehol_level1","type":"ip","url":"https://1.1.1.1/list"}`,
		`{"id":"bad id","type":"ip","url":"https://1.1.1.1/list"}`,
		`{"id":"custom","type":"other","url":"https://1.1.1.1/list"}`,
		`{"id":"custom","type":"domain","format":"hosts","url":"https://1.1.1.1/list"}`,
		`{"id":"custom","type":"ip","url":"http://1.1.1.1/list"}`,
	} {
		response := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/blocklists/sources", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		handler.CreateSource(response, req)
		if response.Code != http.StatusBadRequest {
			t.Errorf("create body %s status=%d body=%s", body, response.Code, response.Body.String())
		}
	}
}
