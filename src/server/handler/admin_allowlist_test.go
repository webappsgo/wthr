package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

func TestAddAllowlistPersistsAndActivatesEntry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	cfg := &config.AppConfig{}
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/security/allowlist", strings.NewReader(`{"cidr":"203.0.113.7","description":"build runner"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response := httptest.NewRecorder()
	AddAllowlist(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d, body=%s", response.Code, response.Body.String())
	}
	if len(config.GetGlobalConfig().Server.Security.Allowlist) != 1 || !config.IsIPAllowlisted("203.0.113.7") {
		t.Fatal("new allowlist entry was not active")
	}
}

func TestValidateAllowlistEntryRejectsMalformedValues(t *testing.T) {
	for _, input := range []struct{ cidr, description string }{
		{"203.0.113.0/24", ""},
		{"203.0.113.8/24", "host bits"},
		{"not-an-ip", "invalid"},
	} {
		if err := validateAllowlistEntry(input.cidr, input.description); err == nil {
			t.Errorf("validateAllowlistEntry(%q, %q) accepted invalid input", input.cidr, input.description)
		}
	}
}

func TestListAndRemoveAllowlist(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	cfg := &config.AppConfig{}
	cfg.Server.Security.Allowlist = []config.IPAllowlistEntry{{CIDR: "203.0.113.0/24", Description: "office"}}
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	listResponse := httptest.NewRecorder()
	ListAllowlist(listResponse, httptest.NewRequest(http.MethodGet, "/allowlist", nil))
	if listResponse.Code != http.StatusOK || !strings.Contains(listResponse.Body.String(), "203.0.113.0/24") {
		t.Fatalf("list status=%d body=%s", listResponse.Code, listResponse.Body.String())
	}

	request := httptest.NewRequest(http.MethodDelete, "/allowlist/entry", nil)
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("id", allowlistID("203.0.113.0/24"))
	request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeContext))
	removeResponse := httptest.NewRecorder()
	RemoveAllowlist(removeResponse, request)
	if removeResponse.Code != http.StatusOK {
		t.Fatalf("remove status=%d body=%s", removeResponse.Code, removeResponse.Body.String())
	}
	if len(config.GetGlobalConfig().Server.Security.Allowlist) != 0 {
		t.Fatal("allowlist entry remained after removal")
	}
}

func TestCheckAllowlistValidatesAndMatchesAddress(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Server.Security.Allowlist = []config.IPAllowlistEntry{{CIDR: "203.0.113.0/24", Description: "office"}}
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	request := httptest.NewRequest(http.MethodGet, "/allowlist/check/203.0.113.42", nil)
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("ip", "203.0.113.42")
	request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeContext))
	response := httptest.NewRecorder()
	CheckAllowlist(response, request)
	var result struct {
		Allowlisted bool `json:"allowlisted"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode check response: %v", err)
	}
	if response.Code != http.StatusOK || !result.Allowlisted {
		t.Fatalf("check status=%d body=%s", response.Code, response.Body.String())
	}

	invalidContext := chi.NewRouteContext()
	invalidContext.URLParams.Add("ip", "bad-ip")
	invalidRequest := httptest.NewRequest(http.MethodGet, "/allowlist/check/bad-ip", nil)
	invalidRequest = invalidRequest.WithContext(context.WithValue(invalidRequest.Context(), chi.RouteCtxKey, invalidContext))
	invalidResponse := httptest.NewRecorder()
	CheckAllowlist(invalidResponse, invalidRequest)
	if invalidResponse.Code != http.StatusBadRequest {
		t.Fatalf("invalid IP status=%d body=%s", invalidResponse.Code, invalidResponse.Body.String())
	}
}

func TestShowFirewallRendersAllowlistAndBlocks(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{Security: config.SecurityConfig{
		Allowlist: []config.IPAllowlistEntry{{CIDR: "203.0.113.0/24", Description: "office"}},
	}}})
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, template string, data map[string]interface{}) {
		w.WriteHeader(status)
		entries, _ := data["Entries"].([]allowlistView)
		if template != "admin/admin_firewall.tmpl" || len(entries) != 1 || entries[0].CIDR != "203.0.113.0/24" {
			t.Errorf("firewall render template=%q data=%#v", template, data)
		}
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	response := httptest.NewRecorder()
	ShowFirewall(response, httptest.NewRequest(http.MethodGet, "/server/administration/security/firewall", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestCreateIPBlockStoresTemporaryExpiryAndAdmin(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	request, response := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/security/blocked-ips", map[string]string{
		"ip": "203.0.113.17", "type": "temporary", "reason": "repeated login failures",
	})
	request = request.WithContext(reqctx.SetValue(request.Context(), "admin_username", "operator"))
	request.Header.Set("Accept", "application/json")
	CreateIPBlock(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d, body=%s", response.Code, response.Body.String())
	}
	var expiry interface{}
	var blockedBy string
	if err := db.QueryRow(`SELECT expires_at, blocked_by FROM server_blocklists WHERE value = ?`, "203.0.113.17").Scan(&expiry, &blockedBy); err != nil {
		t.Fatal(err)
	}
	parsedExpiry, ok := dbtime.ParseStoredTimestamp(expiry)
	if !ok || time.Until(parsedExpiry) < 50*time.Minute || time.Until(parsedExpiry) > 70*time.Minute {
		t.Fatalf("temporary expiry = %v, valid=%t; want about one hour from now", parsedExpiry, ok)
	}
	if blockedBy != "operator" {
		t.Errorf("blocked_by = %q, want operator", blockedBy)
	}
}
