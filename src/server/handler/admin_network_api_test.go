package handler

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestAdminNetworkSettingsAPIReadPatchAndValidation(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{Address: "127.0.0.1", Port: 8080}})
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	h := &AdminNetworkHandler{}

	getRequest, getResponse := newTestContext(http.MethodGet, "/api/v1/server/administration/network")
	getRequest.Header.Set("Accept", "application/json")
	h.GetNetworkSettingsAPI(getResponse, getRequest)
	if getResponse.Code != http.StatusOK || !strings.Contains(getResponse.Body.String(), `"protocol": "http"`) || !strings.Contains(getResponse.Body.String(), `"client_ip_header": "auto"`) {
		t.Fatalf("network settings status=%d body=%s", getResponse.Code, getResponse.Body.String())
	}
	var getEnvelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(getResponse.Body.Bytes(), &getEnvelope); err != nil {
		t.Fatalf("decode network response: %v", err)
	}
	if len(getEnvelope.Data) != 5 {
		t.Fatalf("network response data keys = %v, want listeners, tls, trusted_proxies, tor and i2p", getEnvelope.Data)
	}

	invalid := []string{
		"{",
		`{"unknown":true}`,
		`{"address":""}`,
		`{"address":"127.0.0.1\nX-Forged: true"}`,
		`{"port":0}`,
		`{"port":65536}`,
		`{"port":1.2}`,
		`{"port":"80,443,8080"}`,
		`{"trusted_proxies":{"additional":["192.0.2.7/24"]}}`,
		`{"trusted_proxies":{"additional":["proxy.example.com"]}}`,
		`{"trusted_proxies":{"client_ip_header":"X-Bad\nHeader"}}`,
		`{} {}`,
	}
	for _, body := range invalid {
		request, response := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/network", body)
		request.Header.Set("Accept", "application/json")
		h.PatchNetworkSettingsAPI(response, request)
		if response.Code < http.StatusBadRequest || response.Code >= http.StatusInternalServerError {
			t.Errorf("invalid patch %q status=%d body=%s", body, response.Code, response.Body.String())
		}
	}
	largeRequest, largeResponse := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/network", strings.Repeat(" ", (1<<20)+1))
	largeRequest.Header.Set("Accept", "application/json")
	h.PatchNetworkSettingsAPI(largeResponse, largeRequest)
	if largeResponse.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized network patch status=%d body=%s", largeResponse.Code, largeResponse.Body.String())
	}

	patchRequest, patchResponse := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/network", map[string]interface{}{
		"address": "0.0.0.0",
		"port":    "8090,8443",
		"trusted_proxies": map[string]interface{}{
			"additional":       []string{"192.0.2.7", "198.51.100.0/24"},
			"client_ip_header": "X-Forwarded-For",
		},
	})
	patchRequest.Header.Set("Accept", "application/json")
	h.PatchNetworkSettingsAPI(patchResponse, patchRequest)
	if patchResponse.Code != http.StatusOK || !strings.Contains(patchResponse.Body.String(), `"restart_required": true`) {
		t.Fatalf("network settings patch status=%d body=%s", patchResponse.Code, patchResponse.Body.String())
	}
	var patchEnvelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(patchResponse.Body.Bytes(), &patchEnvelope); err != nil {
		t.Fatalf("decode network patch response: %v", err)
	}
	if len(patchEnvelope.Data) != 2 || patchEnvelope.Data["saved"] == nil || patchEnvelope.Data["restart_required"] == nil {
		t.Fatalf("network patch response data = %v, want only saved and restart_required", patchEnvelope.Data)
	}
	updated, err := config.CurrentConfig()
	if err != nil {
		t.Fatal(err)
	}
	if updated.Server.Address != "0.0.0.0" || updated.Server.Port != "8090,8443" || len(updated.Server.TrustedProxies.Additional) != 2 || updated.Server.TrustedProxies.Additional[1] != "198.51.100.0/24" || updated.Server.TrustedProxies.ClientIPHeader != "X-Forwarded-For" {
		t.Fatalf("updated network config = %#v", updated.Server)
	}
}
