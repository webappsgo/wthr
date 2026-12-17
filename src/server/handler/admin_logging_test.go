package handler

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/route"
)

func TestLoggingHandler_GetFormatsReadsConfigAndReturnsChoices(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("log:\n  access:\n    type: nginx\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", dir)

	h := NewLoggingHandler(t.TempDir())
	r, w := newTestContextJSON(t, http.MethodGet, "/api/v1/server/logging/formats", nil)
	h.GetFormats(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var response struct {
		Data route.AdminLogFormatsResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !response.Data.OK || response.Data.Current.Access != "nginx" || response.Data.Current.Audit != "json" {
		t.Fatalf("unexpected current formats: %+v", response.Data.Current)
	}
	if len(response.Data.Supported.Audit) != 1 || response.Data.Supported.Audit[0] != "json" {
		t.Fatalf("audit choices=%v, want [json]", response.Data.Supported.Audit)
	}
}

func TestLoggingHandler_UpdateFormatsPersistsConfigurableFormats(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("log:\n  audit:\n    type: json\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", dir)
	h := NewLoggingHandler(t.TempDir())
	r, w := newTestContextJSON(t, http.MethodPut, "/api/v1/server/logging/formats", route.AdminLogFormatsUpdateRequest{
		Access: "json", Server: "json", Error: "text", Security: "cef", Debug: "json",
	})
	h.UpdateFormats(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	value, exists, err := config.ReadSetting("log.access.type")
	if err != nil || !exists || value != "json" {
		t.Fatalf("persisted access format=(%v,%v,%v), want json", value, exists, err)
	}
	value, exists, err = config.ReadSetting("log.audit.type")
	if err != nil || !exists || value != "json" {
		t.Fatalf("audit format=(%v,%v,%v), want immutable json", value, exists, err)
	}
}

func TestValidateSyslogConfiguration(t *testing.T) {
	base := route.AdminSyslogConfiguration{
		Enabled: true, Address: "collector.example:6514", Transport: "tls",
		AppName: "wthr", Facility: "user", TLSVerifyPeer: true,
	}
	if err := validateSyslogConfiguration(base); err != nil {
		t.Fatalf("valid configuration rejected: %v", err)
	}
	base.TLSVerifyPeer = false
	if err := validateSyslogConfiguration(base); err != nil {
		t.Fatalf("explicitly disabled TLS peer verification rejected: %v", err)
	}
}

func TestConfigureSyslogPersistsTLSVerificationChoice(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", dir)
	h := NewLoggingHandler(t.TempDir())
	request := route.AdminSyslogConfigureRequest{
		Enabled: false, Address: "collector.example:6514", Transport: "tls",
		AppName: "wthr", Facility: "user", TLSVerifyPeer: false,
	}
	r, w := newTestContextJSON(t, http.MethodPut, "/api/v1/server/logging/syslog", request)
	h.ConfigureSyslog(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	value, exists, err := config.ReadSetting("log.syslog.tls_verify_peer")
	if err != nil || !exists || value != false {
		t.Fatalf("persisted TLS verification=(%v,%v,%v), want false", value, exists, err)
	}
}

func TestLoggingHandlerGetSyslogConfigurationUsesDefaultsAndConfiguredFields(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("log:\n  syslog:\n    enabled: true\n    address: collector.example:514\n    transport: tcp\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", dir)
	h := NewLoggingHandler(t.TempDir())
	r, w := newTestContextJSON(t, http.MethodGet, "/api/v1/server/logging/syslog", nil)
	h.GetSyslogConfig(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var response struct {
		Data route.AdminSyslogConfiguration `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !response.Data.Enabled || response.Data.Address != "collector.example:514" || response.Data.Transport != "tcp" || response.Data.AppName == "" || response.Data.Facility == "" || !response.Data.TLSVerifyPeer {
		t.Fatalf("syslog config=%+v", response.Data)
	}
}
